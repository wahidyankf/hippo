package support

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/bootstrap"

	"github.com/wahidyankf/hippo/internal/adapters/cli"
	"github.com/wahidyankf/hippo/internal/adapters/system"
	"github.com/wahidyankf/hippo/internal/status"
	"github.com/wahidyankf/hippo/tests/contract"
)

// usageAttempt is one invocation that must be refused as a usage mistake,
// with what it printed and the status it returned.
type usageAttempt struct {
	arguments []string
	exitCode  int
	stdout    string
	stderr    string
}

const (
	usageChildOutput      = "payload-ran"
	completionCommandName = "completion"
	unknownSubcommand     = "bogus"
	intervalFlagName      = "--interval"
	sourceFlagName        = "--source"
	leaseOwnerFlagName    = "--lease-owner"
	leasePortFlagName     = "--lease-port"
	leaseMinimumFlagName  = "--lease-min"
	leaseMaximumFlagName  = "--lease-max"
	waitForAdmissionFlag  = "--wait-for-admission"
	watchCommandName      = "watch"
	missingGuardedCommand = "/nonexistent/guarded-command"
	failureBodyMarker     = `"schemaVersion"`
	usageAttemptBound     = 30 * time.Second
	leaseOwnerName        = "svc"
	tagFlagName           = "--tag"
	sinceFlagName         = "--since"
	outputJSONValue       = "json"
	releaseCheckName      = "check"
	malformedTag          = "no-equals-sign"
	malformedSource       = "Not A Source"
	identityFileName      = "hippo.identity.json"
)

// commandGroupMistakes are invocations of a command that only groups other
// commands. Naming no subcommand, or one that does not exist, is a usage
// mistake: it must not print help to stdout and report success.
func commandGroupMistakes() [][]string {
	return [][]string{
		{releaseCommandName},
		{releaseCommandName, unknownSubcommand},
		{completionCommandName},
		{completionCommandName, unknownSubcommand},
	}
}

// invalidFlagValues are invocations whose flags parse but whose values the
// command cannot accept. Each is the caller's mistake, found before any work
// starts, so each is a usage mistake and never HIPPO's own failure.
func invalidFlagValues() [][]string {
	payload := []string{"--", shellPath, "-c", "printf " + usageChildOutput}

	invocations := [][]string{
		append([]string{runCommandName, taskClassFlag, unknownSubcommand}, payload...),
		// release is a known class, but only the release commands guard release work, so run refuses it too.
		append([]string{runCommandName, taskClassFlag, taskClassRelease}, payload...),
		append([]string{runCommandName, leasePortFlagName, "-1", leaseOwnerFlagName, leaseOwnerName}, payload...),
		append([]string{runCommandName, leasePortFlagName, "8080", leaseOwnerFlagName, leaseOwnerName}, payload...),
		append([]string{
			runCommandName, leasePortFlagName, "8080", leaseOwnerFlagName, "Bad Owner",
			leaseMinimumFlagName, "8000", leaseMaximumFlagName, "9000",
		}, payload...),
		append([]string{runCommandName, tagFlagName, malformedTag}, payload...),
		append([]string{runCommandName, resourceTierFlag, unknownSubcommand}, payload...),
		append([]string{runCommandName, sourceFlagName, malformedSource}, payload...),
		append([]string{runCommandName, waitForAdmissionFlag, "-1s"}, payload...),
		append([]string{runCommandName, leaseMinimumFlagName, "8000"}, payload...),
		append([]string{runCommandName, leaseMaximumFlagName, "9000"}, payload...),
		append([]string{runCommandName, leaseOwnerFlagName, leaseOwnerName}, payload...),
		{monitorCommandName, intervalFlagName, "0s"},
		{statusCommandName, tagFlagName, malformedTag},
		{watchCommandName, tagFlagName, malformedTag},
		{statusCommandName, sourceFlagName, malformedSource},
		{watchCommandName, sourceFlagName, malformedSource},
		{historyCommandName, sourceFlagName, malformedSource},
		{historyCommandName, taskClassFlag, unknownSubcommand},
		{historyCommandName, "--outcome", unknownSubcommand},
		{historyCommandName, "--resource-tier", unknownSubcommand},
	}
	// The global flags are accepted by every command, so every command must
	// refuse a value neither of them has. They go before the command name,
	// which is documented, because after run's -- they would be the payload's.
	// release monitor is the one exception for --output, which it defines for
	// itself as a file path.
	for _, command := range everyLeafCommand() {
		invocations = append(invocations, append([]string{"--color", unknownSubcommand}, command...))
		if !slices.Equal(command, []string{releaseCommandName, monitorCommandName}) {
			invocations = append(invocations, append([]string{outputFlag, unknownSubcommand}, command...))
		}
	}

	return invocations
}

// everyLeafCommand is each command that does work of its own, as the words a
// caller types to reach it. run carries a payload so that a refusal which
// comes too late is visible as the payload's output.
func everyLeafCommand() [][]string {
	return [][]string{
		{versionCommandName},
		{statusCommandName},
		{watchCommandName},
		{historyCommandName},
		{monitorCommandName},
		{runCommandName, "--", shellPath, "-c", "printf " + usageChildOutput},
		{releaseCommandName, releaseCheckName},
		{releaseCommandName, releaseAssessName},
		{releaseCommandName, monitorCommandName},
		{completionCommandName, "zsh"},
	}
}

func (driver *Driver) attemptUsage(arguments []string) (usageAttempt, error) {
	return driver.attemptUsageContext(context.Background(), arguments)
}

func (driver *Driver) attemptUsageContext(ctx context.Context, arguments []string) (usageAttempt, error) {
	root, err := driver.temporaryRoot()
	if err != nil {
		return usageAttempt{}, err
	}
	attempt := usageAttempt{arguments: arguments}
	environment := []string{"HIPPO_ROOT=" + root, "HOME=" + root, isolatedPath}
	// watch and monitor run until cancelled once they accept their arguments,
	// so an invocation that should have been refused and was not would hang
	// the suite. The bound turns that into an ordinary failed assertion.
	ctx, cancel := context.WithTimeout(ctx, usageAttemptBound)
	defer cancel()
	if driver.mode == contract.E2E {
		command := exec.CommandContext(ctx, driver.binary, arguments...)
		command.Env = environment
		command.Dir = root
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		command.Stdout, command.Stderr = stdout, stderr
		runError := command.Run()
		attempt.stdout, attempt.stderr = stdout.String(), stderr.String()
		exitError := &exec.ExitError{}
		switch {
		case runError == nil:
		case errors.As(runError, &exitError):
			attempt.exitCode = exitError.ExitCode()
		default:
			return usageAttempt{}, runError
		}

		return attempt, nil
	}

	// Configuration and identity are discovered from the process's working
	// directory, and this checkout tracks both. The scenario must not inherit
	// them, so the in-process run happens from the scratch root; scenarios run
	// one at a time, so the change is not observed by another.
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return usageAttempt{}, err
	}
	if err = os.Chdir(root); err != nil {
		return usageAttempt{}, err
	}
	defer func() { _ = os.Chdir(workingDirectory) }()                                //nolint:errcheck // This restores shared state on the way out; the step result is already decided.
	attempt.exitCode, _ = bootstrap.WithDefaults(system.Production, cli.Application{ //nolint:errcheck // The exit status is what this check asserts; the error carries the same outcome.
		Stdout: stdout, Stderr: stderr, Environment: environment,
	}).Run(ctx, arguments)
	attempt.stdout, attempt.stderr = stdout.String(), stderr.String()

	return attempt, nil
}

func (driver *Driver) attemptEach(invocations [][]string) error {
	driver.usageAttempts = nil
	for _, arguments := range invocations {
		attempt, err := driver.attemptUsage(arguments)
		if err != nil {
			return err
		}
		driver.usageAttempts = append(driver.usageAttempts, attempt)
	}

	return nil
}

func (driver *Driver) requestCommandGroupMistakes() error {
	return driver.attemptEach(commandGroupMistakes())
}

func (driver *Driver) requestInvalidFlagValues() error {
	return driver.attemptEach(invalidFlagValues())
}

func requireArgsInvalid(attempt usageAttempt) error {
	if attempt.exitCode != status.CallerError ||
		!strings.Contains(attempt.stderr, "hippo: ["+string(status.CodeArgsInvalid)+"]") {
		return fmt.Errorf("%q was not refused as a usage mistake: exit=%d stdout=%q stderr=%q",
			strings.Join(attempt.arguments, " "), attempt.exitCode, attempt.stdout, attempt.stderr)
	}

	return nil
}

func (driver *Driver) requireCommandGroupMistakesRefused() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no command group invocation was attempted")
	}
	for _, attempt := range driver.usageAttempts {
		if err := requireArgsInvalid(attempt); err != nil {
			return err
		}
		if attempt.stdout != "" || !strings.Contains(attempt.stderr, usageBlockMarker) {
			return fmt.Errorf("%q must print its usage on stderr and nothing on stdout: stdout=%q stderr=%q",
				strings.Join(attempt.arguments, " "), attempt.stdout, attempt.stderr)
		}
	}

	return nil
}

func (driver *Driver) requireInvalidFlagValuesRefused() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no invalid flag value was attempted")
	}
	for _, attempt := range driver.usageAttempts {
		if err := requireArgsInvalid(attempt); err != nil {
			return err
		}
		if strings.Contains(attempt.stdout, usageChildOutput) {
			return fmt.Errorf("%q started its payload before refusing it", strings.Join(attempt.arguments, " "))
		}
		// A value the command rejects after parsing has one precise complaint
		// to make; a flag list beneath it would bury that complaint.
		if strings.Contains(attempt.stderr, usageBlockMarker) {
			return fmt.Errorf("%q printed the usage block for a rejected value: %q",
				strings.Join(attempt.arguments, " "), attempt.stderr)
		}
	}

	return nil
}

// requestSchemaOneAdmissionWait asks to wait for admission where no
// configuration exists, which is schema 1 exclusive coordination: there is no
// FIFO queue for the wait to bound.
func (driver *Driver) requestSchemaOneAdmissionWait() error {
	return driver.attemptEach([][]string{{
		runCommandName, waitForAdmissionFlag, "5s", diskPathFlag, ".",
		"--", shellPath, "-c", "printf " + usageChildOutput,
	}})
}

// requestChildArgumentsThatLookLikeGlobalFlags gives a guarded command its own
// --output and --color. They are the child's arguments, and HIPPO must not
// read them as its own: the missing command makes HIPPO report a failure,
// which is where it would show.
func (driver *Driver) requestChildArgumentsThatLookLikeGlobalFlags() error {
	return driver.attemptEach([][]string{{
		runCommandName, diskPathFlag, ".", "--", missingGuardedCommand, outputFlag, outputJSONValue, "--color", "always",
	}})
}

func (driver *Driver) requireChildArgumentsIgnored() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no guarded command was attempted")
	}
	attempt := driver.usageAttempts[0]
	switch {
	case attempt.exitCode == 0:
		return fmt.Errorf("a missing guarded command exited 0: stderr=%q", attempt.stderr)
	case strings.Contains(attempt.stderr, "\x1b"):
		return fmt.Errorf("the child's --color coloured HIPPO's diagnostic: stderr=%q", attempt.stderr)
	case strings.Contains(attempt.stderr, failureBodyMarker):
		return fmt.Errorf("the child's --output added HIPPO's failure body: stderr=%q", attempt.stderr)
	case !strings.HasPrefix(attempt.stderr, "hippo: ["):
		return fmt.Errorf("HIPPO wrote no diagnostic of its own: stderr=%q", attempt.stderr)
	}

	return nil
}

// requestReleaseMonitorRawOutputJSON names json as the raw sample file. It is
// release monitor's own flag, so it asks for no body, and the missing inputs
// make the command refuse before it samples anything.
func (driver *Driver) requestReleaseMonitorRawOutputJSON() error {
	return driver.attemptEach([][]string{{releaseCommandName, monitorCommandName, outputFlag, outputJSONValue}})
}

func (driver *Driver) requireNoFailureBody() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no release monitor invocation was attempted")
	}
	for _, attempt := range driver.usageAttempts {
		if err := requireArgsInvalid(attempt); err != nil {
			return err
		}
		if strings.Contains(attempt.stderr, failureBodyMarker) {
			return fmt.Errorf("%q wrote a failure body it was never asked for: stderr=%q",
				strings.Join(attempt.arguments, " "), attempt.stderr)
		}
	}

	return nil
}

// requestHistoryMistakesWithJSON places --output json on either side of the
// command name. Both placements are documented, so both must describe the
// same failure the same way.
func (driver *Driver) requestHistoryMistakesWithJSON() error {
	return driver.attemptEach([][]string{
		{outputFlag, outputJSONValue, historyCommandName, sinceFlagName, "nope"},
		{historyCommandName, sinceFlagName, "nope", outputFlag, outputJSONValue},
		{outputFlag + "=json", historyCommandName, unexpectedArgument},
	})
}

func (driver *Driver) requireHistoryNamedInEveryBody() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no history invocation was attempted")
	}
	for _, attempt := range driver.usageAttempts {
		body, err := failureBodyIn(attempt)
		if err != nil {
			return err
		}
		if body.Command != "hippo history" {
			return fmt.Errorf("%q named %q as the command", strings.Join(attempt.arguments, " "), body.Command)
		}
	}

	return nil
}

// requestTagWithoutSource labels a run without saying whose it is. The scratch
// root holds no identity file and the environment names none.
func (driver *Driver) requestTagWithoutSource() error {
	return driver.attemptEach([][]string{{
		runCommandName, tagFlagName, "a=b", diskPathFlag, ".", "--", shellPath, "-c", "printf " + usageChildOutput,
	}})
}

func (driver *Driver) requireSourceNamed() error {
	if err := driver.requireInvalidFlagValuesRefused(); err != nil {
		return err
	}
	if attempt := driver.usageAttempts[0]; !strings.Contains(attempt.stderr, sourceFlagName) {
		return fmt.Errorf("the refusal does not name %s: stderr=%q", sourceFlagName, attempt.stderr)
	}

	return nil
}

// requestRejectedAssessment runs the assessment through the command line in
// every adapter, because the sentence and body under test are the ones the
// command writes.
func (driver *Driver) requestRejectedAssessment() error {
	return driver.attemptEach([][]string{{
		outputFlag, outputJSONValue, releaseCommandName, releaseAssessName, summaryFlag, driver.summaryPath,
	}})
}

func (driver *Driver) requireRejectionNamed() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no release assessment was attempted")
	}
	attempt := driver.usageAttempts[0]
	body, err := failureBodyIn(attempt)
	switch {
	case err != nil:
		return err
	case !strings.Contains(attempt.stdout, `"accepted":false`):
		return fmt.Errorf("the evidence was not rejected: exit=%d stdout=%q", attempt.exitCode, attempt.stdout)
	case attempt.exitCode != status.LimitShed || body.Error.Code != status.CodeLimitReleaseEnvelopeExceeded:
		return fmt.Errorf("the rejection is not 124 naming %s: exit=%d stderr=%q",
			status.CodeLimitReleaseEnvelopeExceeded, attempt.exitCode, attempt.stderr)
	case body.Error.Retryable:
		return fmt.Errorf("a rejected assessment is marked retryable: stderr=%q", attempt.stderr)
	case !strings.Contains(attempt.stderr, "release evidence rejected"):
		return fmt.Errorf("the diagnostic does not say the evidence was rejected: stderr=%q", attempt.stderr)
	case strings.Contains(attempt.stderr, "capacity deferred"):
		return fmt.Errorf("the diagnostic claims a capacity deferral: stderr=%q", attempt.stderr)
	}

	return nil
}

// failureBody is the part of the machine-readable failure these steps read.
type failureBody struct {
	Command string `json:"command"`
	Error   struct {
		Code      status.Code `json:"code"`
		Retryable bool        `json:"retryable"`
	} `json:"error"`
}

func failureBodyIn(attempt usageAttempt) (failureBody, error) {
	body := failureBody{}
	index := strings.Index(attempt.stderr, "\n{")
	if index < 0 {
		return body, fmt.Errorf("%q wrote no failure body: stderr=%q", strings.Join(attempt.arguments, " "), attempt.stderr)
	}
	if err := json.NewDecoder(strings.NewReader(attempt.stderr[index+1:])).Decode(&body); err != nil {
		return body, fmt.Errorf("%q wrote an unreadable failure body: %w", strings.Join(attempt.arguments, " "), err)
	}

	return body, nil
}

// requestInvalidIdentityFile runs from a directory whose tracked identity has a
// field the schema does not know. The file is HIPPO's input, found without
// being named on the command line.
func (driver *Driver) requestInvalidIdentityFile() error {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	document := `{"schemaVersion":1,"source":"fixture","unexpected":true}`
	if err = os.WriteFile(filepath.Join(directory, identityFileName), []byte(document), 0o600); err != nil {
		return err
	}

	return driver.attemptEach([][]string{{
		outputFlag, outputJSONValue, runCommandName, annotationCwdFlag, directory, diskPathFlag, directory,
		"--", shellPath, "-c", "printf " + usageChildOutput,
	}})
}

func (driver *Driver) requireInvalidIdentityNamed() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no run was attempted")
	}
	attempt := driver.usageAttempts[0]
	body, err := failureBodyIn(attempt)
	switch {
	case err != nil:
		return err
	case strings.Contains(attempt.stdout, usageChildOutput):
		return errors.New("the payload started before the invalid identity was refused")
	case attempt.exitCode != status.GuardFailed || body.Error.Code != status.CodeIdentityInvalid:
		return fmt.Errorf("the refusal is not 125 naming %s: exit=%d stderr=%q",
			status.CodeIdentityInvalid, attempt.exitCode, attempt.stderr)
	case !strings.Contains(attempt.stderr, identityFileName):
		return fmt.Errorf("the refusal does not name the identity file: stderr=%q", attempt.stderr)
	}

	return nil
}

// unusableSummary writes a summary path whose content is not a release
// summary, as a truncated or overwritten file would be.
func (driver *Driver) unusableSummary() error {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	driver.summaryPath = filepath.Join(directory, "summary.json")

	return os.WriteFile(driver.summaryPath, []byte("not a summary"), 0o600)
}

func (driver *Driver) requireUnusableSummaryRefused() error {
	if len(driver.usageAttempts) == 0 {
		return errors.New("no release assessment was attempted")
	}
	attempt := driver.usageAttempts[0]
	body, err := failureBodyIn(attempt)
	switch {
	case err != nil:
		return err
	case attempt.exitCode != status.GuardFailed || body.Error.Code != status.CodeEvidenceUnreadable:
		return fmt.Errorf("an unusable summary is not 125 naming %s: exit=%d stderr=%q",
			status.CodeEvidenceUnreadable, attempt.exitCode, attempt.stderr)
	case attempt.stdout != "":
		return fmt.Errorf("an unusable summary wrote a verdict to stdout: %q", attempt.stdout)
	}

	return nil
}

// requestRunWithInvalidLabel runs one guarded command carrying an invalid
// display label against the scenario's isolated root. Label validation
// precedes registration, so the child never starts and the root gains no run.
func (driver *Driver) requestRunWithInvalidLabel(value string) error {
	labels := map[string]string{
		"empty": "", "65 ASCII characters": strings.Repeat("a", 65),
		"a forward slash": "bad/name", "a backward slash": `bad\name`,
		"a control character": "bad\x1b[31m", "dot-dot": "..",
	}
	label, ok := labels[value]
	if !ok {
		return fmt.Errorf("unknown invalid label case %q", value)
	}
	if driver.leaseRoot == "" {
		return errors.New("invalid label run has no isolated root")
	}
	arguments := []string{runCommandName, taskClassFlag, taskClassEphemeral, diskPathFlag, ".", "--label", label, "--", shellPath, "-c", probeNeverConsultsHIPPO}
	root := driver.leaseRoot
	environment := []string{"HIPPO_ROOT=" + root, "HOME=" + root, isolatedPath}
	ctx, cancel := context.WithTimeout(context.Background(), usageAttemptBound)
	defer cancel()
	if driver.mode == contract.E2E {
		command := exec.CommandContext(ctx, driver.binary, arguments...)
		command.Env = environment
		command.Dir = root
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		command.Stdout, command.Stderr = stdout, stderr
		runError := command.Run()
		driver.output, driver.errorOutput = stdout.String(), stderr.String()
		exitError := &exec.ExitError{}
		switch {
		case runError == nil:
		case errors.As(runError, &exitError):
			driver.exitCode = exitError.ExitCode()
		default:
			return runError
		}

		return nil
	}

	// Configuration and identity are discovered from the process's working
	// directory, and this checkout tracks both. The scenario must not inherit
	// them, so the in-process run happens from the scratch root; scenarios run
	// one at a time, so the change is not observed by another.
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return err
	}
	if err = os.Chdir(root); err != nil {
		return err
	}
	defer func() { _ = os.Chdir(workingDirectory) }()                               //nolint:errcheck // This restores shared state on the way out; the step result is already decided.
	driver.exitCode, _ = bootstrap.WithDefaults(system.Production, cli.Application{ //nolint:errcheck // The exit status is what this check asserts; the error carries the same outcome.
		Stdout: stdout, Stderr: stderr, Environment: environment,
	}).Run(ctx, arguments)
	driver.output, driver.errorOutput = stdout.String(), stderr.String()

	return nil
}

func (driver *Driver) requireInvalidLabelRefused() error {
	if driver.exitCode != status.CallerError ||
		!strings.Contains(driver.errorOutput, "hippo: ["+string(status.CodeArgsInvalid)+"]") {
		return fmt.Errorf("invalid label was not refused as a usage mistake: exit=%d stdout=%q stderr=%q",
			driver.exitCode, driver.output, driver.errorOutput)
	}
	if !strings.Contains(driver.errorOutput, "--label") {
		return fmt.Errorf("invalid label refusal did not name its flag: stderr=%q", driver.errorOutput)
	}

	return nil
}

func (driver *Driver) requireLabelRootUnchanged() error {
	if driver.leaseRoot == "" {
		return errors.New("invalid label run has no isolated root")
	}
	var created []string
	if err := filepath.WalkDir(driver.leaseRoot, func(path string, entry os.DirEntry, walkError error) error {
		if walkError != nil {
			return walkError
		}
		if !entry.IsDir() {
			created = append(created, path)
		}

		return nil
	}); err != nil {
		return err
	}
	if len(created) > 0 {
		return fmt.Errorf("refused label run created %d files: %q", len(created), created)
	}

	return nil
}

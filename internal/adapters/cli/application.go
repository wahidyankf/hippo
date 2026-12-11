package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	releaseguard "github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

const unavailableValue = "unavailable"

// Version is replaced by release builds through ldflags.
var Version = "dev" //nolint:gochecknoglobals // Release builds set this with -ldflags -X, which needs a package variable.

// Commit is replaced by release builds through ldflags.
var Commit = "unknown" //nolint:gochecknoglobals // Release builds set this with -ldflags -X, which needs a package variable.

// testBuildVersion is the identity only the repository's own test builds
// stamp through ldflags. A release build carries its tag and a plain build
// carries "dev", so neither can take it by accident.
const testBuildVersion = "v0.0.0-test"

// linuxEvidenceRootEnvironment names a directory whose proc and sys trees a
// test build reads in place of the live host's, so a compiled end-to-end run
// samples fixed Linux evidence instead of the runner's load. Only a build
// carrying testBuildVersion honours it, and only for an absolute path.
const linuxEvidenceRootEnvironment = "HIPPO_TEST_LINUX_EVIDENCE_ROOT"

// Application supplies the command's injectable host and I/O dependencies.
type Application struct {
	// Compose refreshes derived services from the current injectable inputs before dispatch.
	Compose         func(Application) Application
	Stdin           io.Reader
	Stdout, Stderr  io.Writer
	Environment     []string
	Collector       policy.Collector
	MonitorRelease  func(context.Context, releaseguard.MonitorConfig) error
	ReleaseServices releaseguard.ReleaseServices
	RunServices     releaseguard.RunServices
	Observer        releaseguard.ObservationServices
	Configuration   releaseguard.RunConfiguration
	RunEntry        releaseguard.RunEntryServices
	Sleep           func(time.Duration)
	Now             func() time.Time
	Version         string
	Commit          string
}

type commandExecution struct {
	exitCode int
	// childStatus holds the status a started child produced, and is set only
	// then. Once a child has run, its status is the answer and hippo has
	// nothing to add: it is passed through exactly, with no diagnostic and no
	// body, because any reason hippo attached would be a guess about someone
	// else's program.
	childStatus *int
	// accepted records that Cobra parsed the invocation and handed it to the
	// command: its global flag check or its own handler was entered. It is what
	// separates a mistyped invocation from a command that ran and then
	// rejected its arguments: only the first deserves the usage block, and the
	// exit status alone cannot tell them apart.
	accepted bool
	// usage is the help block the failing command would print. It is captured
	// when the invocation is rejected so the boundary can put it after the
	// diagnostic rather than before it: a caller reading stderr should meet
	// what went wrong first, and the flag list only once it wants it.
	usage string
	// machineReadable is set when the caller asked for --output json, and is
	// what decides whether a failure carries its body. The diagnostic line is
	// never behind this flag: a caller reading stderr for the first time
	// should not have to know about a flag to find out what went wrong.
	machineReadable bool
	// colour is the rendering the invocation asked for, resolved once the
	// flags are parsed so the boundary can use it while reporting a failure.
	colour bool
}

func environmentMap(environment []string) map[string]string {
	result := map[string]string{}

	for _, entry := range environment {
		for index := range entry {
			if entry[index] == '=' {
				result[entry[:index]] = entry[index+1:]
				break
			}
		}
	}

	return result
}

func (application Application) defaults() Application {
	if application.Version == "" {
		application.Version = Version
	}
	if application.Commit == "" {
		application.Commit = Commit
	}
	if application.MonitorRelease == nil {
		application.MonitorRelease = application.ReleaseServices.RunMonitor
	}
	return application
}

func executeHandler(command *cobra.Command, execution *commandExecution, handler func() (int, error)) error {
	// Cobra diagnoses argument and flag mistakes before RunE runs, so every
	// failure from here on is a runtime outcome. Printing the usage block for
	// those reads as though the caller mistyped the command and buries the real
	// diagnostic under a flag list in consumer logs.
	command.SilenceUsage = true
	execution.accepted = true
	exitCode, err := handler()
	execution.exitCode = exitCode

	return err
}

// Run executes one hippo command and returns its process exit code.
//
// Every status hippo returns is decided here and nowhere else. The layers
// below still speak in the numbers they always used; this function is the one
// place that turns those into the closed vocabulary a caller sees, and into
// the reason that travels beside it.
//
//nolint:nonamedreturns // The deferred panic handler has to replace both results.
func (application Application) Run(ctx context.Context, arguments []string) (exitCode int, runError error) {
	if application.Compose != nil {
		application = application.Compose(application)
	}
	application = application.defaults()
	execution := &commandExecution{}
	// Cobra propagates ExecuteContext to every RunE callback through
	// command.Context; contextcheck cannot follow that framework boundary.
	command := application.rootCommand(execution) //nolint:contextcheck // Cobra carries ExecuteContext through command.Context.
	// invoked is the command the caller named, which the failure body reports
	// and whose usage a mistyped invocation prints. It starts as the root so a
	// fault before the command tree is complete still names something true.
	invoked := command

	// A fault in hippo is still hippo's answer to give. Without this the
	// runtime writes a stack trace to stderr and exits 2 on its own terms,
	// which is a status no caller can tell from a real one; with it the caller
	// gets the same shape as every other failure.
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}

		failure := status.Fail(status.CodeInternalFailure, "hippo failed internally: %v", recovered)
		report(application.Stderr, invoked.CommandPath(), failure, failure.Status(), execution)
		exitCode, runError = failure.Status(), failure
	}()

	application.prepareRootCommand(command, execution, arguments)

	// Cobra finds the command by the same rule it executes with, so the
	// command named here is the one that runs, wherever the global flags sit.
	if found, _, findError := command.Find(arguments); findError == nil {
		invoked = found
	}
	environment := environmentMap(application.Environment)
	execution.colour = wantsColour(globalFlagRequest(arguments, invoked, colourFlagName), environment)
	execution.machineReadable = globalFlagRequest(arguments, invoked, outputFlagName) == outputJSON

	executed, err := command.ExecuteContextC(ctx)
	if executed != nil {
		invoked = executed
	}

	return application.result(ctx, execution, invoked, err)
}

// prepareRootCommand binds the root command to the invocation's arguments and streams, and routes every flag error
// through the one place that reports failures.
func (application Application) prepareRootCommand(command *cobra.Command, execution *commandExecution, arguments []string) {
	// A non-nil empty slice prevents Cobra from falling back to the test
	// process's os.Args when an injected application runs without arguments.
	command.SetArgs(append([]string{}, arguments...))
	command.SetOut(application.Stdout)
	// Cobra prints the usage block to its out writer, which is stdout. A
	// mistyped flag is not a result, so sending it there would put a flag list
	// where a consumer is reading the answer. Everything hippo says about a
	// failed invocation goes to stderr, and the root silences Cobra's own
	// rendering so this function is the only thing that writes it.
	command.SetErr(application.Stderr)
	// Cobra adds its completion command only when it executes, so add it here
	// to hold it to the same rule as every other command group. It binds its
	// output writer when it is created, so this must follow SetOut.
	command.InitDefaultCompletionCmd()
	requireSubcommands(command, execution)
	command.SilenceErrors = true
	command.SetFlagErrorFunc(func(failing *cobra.Command, flagError error) error {
		// Requested help suppresses everything else on the line, as it already
		// does for a value checked after parsing: the failing command's help
		// goes to stdout and nothing runs, so the invocation succeeds.
		if helpRequested(arguments) {
			failing.HelpFunc()(failing, nil)

			return nil
		}
		execution.usage = failing.UsageString()

		return flagError
	})
}

// result turns what the executed command left behind into the exit status and error the caller sees.
func (application Application) result(ctx context.Context, execution *commandExecution, invoked *cobra.Command, err error) (int, error) {
	if execution.childStatus != nil {
		return *execution.childStatus, nil
	}
	// A signal the process entry caught ends the invocation the way a shell
	// reports any signal-ended process: 128+N, with nothing on stderr. Catching
	// it only bought the time to leave a receipt or stop a child cleanly; it is
	// not hippo failing and not a finished result. A failure hippo classified
	// while stopping, such as a receipt it could not write, is still reported.
	if interruption, interrupted := status.Interrupted(ctx); interrupted && endedByInterruption(err) {
		return interruption.Status(), nil
	}

	failure := classify(execution, err)
	if failure == nil {
		return execution.exitCode, errors.Join(err)
	}

	return application.reportFailure(execution, invoked, *failure, err)
}

// reportFailure writes a classified failure, and the usage block of a mistyped invocation, to stderr.
func (application Application) reportFailure(execution *commandExecution, invoked *cobra.Command, failure status.Failure, err error) (int, error) {
	// The usage block belongs to a mistyped invocation and nothing else. A
	// handler that rejects its arguments after Cobra accepted them has a
	// precise complaint to make, and burying it under a flag list would be the
	// same unhelpfulness this contract exists to remove.
	if execution.usage == "" && !execution.accepted {
		execution.usage = invoked.UsageString()
	}

	report(application.Stderr, invoked.CommandPath(), failure, failure.Status(), execution)
	if execution.usage != "" {
		_, _ = fmt.Fprint(application.Stderr, "\n", execution.usage) //nolint:errcheck // A diagnostic on stderr has nowhere to report its own write failure.
	}
	if policy.CarriesNoError(err) {
		// The guard stops with no error of its own when it sheds work
		// against a limit, because being shed is an outcome and not a
		// fault. Reporting it is this boundary's job; turning it into an
		// error here would tell every in-process caller that something
		// went wrong.
		return failure.Status(), nil
	}

	return failure.Status(), failure
}

// helpRequested reports whether argv asks for help before any --. Cobra reads
// its own help flag only once every flag has parsed, so a flag it cannot parse
// would otherwise hide a request for help that appears on the same line.
func helpRequested(arguments []string) bool {
	for _, argument := range arguments {
		switch argument {
		case "--":
			return false
		case "--help", "-h", "--help=true":
			return true
		}
	}

	return false
}

// globalFlagRequest reads one global flag's value straight from argv. Cobra
// cannot supply it when the failure being reported is Cobra refusing to parse
// argv at all, and a caller that asked for JSON deserves it most in exactly
// that case.
//
// It stops at --, because everything after it belongs to the guarded command:
// a child's own --output json must not add hippo's body, nor its --color
// always colour hippo's line. A command that defines the same name for itself
// — release monitor's --output is a file path — has no global flag of that
// name to read, since Cobra gives that command's own flag the value.
func globalFlagRequest(arguments []string, invoked *cobra.Command, name string) string {
	if invoked.LocalNonPersistentFlags().Lookup(name) != nil {
		return ""
	}

	flag := "--" + name
	for index, argument := range arguments {
		if argument == "--" {
			break
		}
		if value, found := strings.CutPrefix(argument, flag+"="); found {
			return value
		}
		if argument == flag && index+1 < len(arguments) {
			return arguments[index+1]
		}
	}

	return ""
}

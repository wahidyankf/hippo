package runtime

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

// The private launcher's descriptors: the parent passes the report pipe and the capability pipe first, then up to two
// identity locks, so they arrive as descriptors 3 to 6.
const (
	lifetimeReportDescriptor     = 3
	lifetimeCapabilityDescriptor = 4
	lifetimeFirstLockDescriptor  = 5
	lifetimeSecondLockDescriptor = 6
	// lifetimeLaunchArguments are the sentinel, the working directory and the executable ahead of the payload's own.
	lifetimeLaunchArguments = 3
	// lifetimeCapabilityReadLimit is one byte past the 32-character capability, so a longer one is caught.
	lifetimeCapabilityReadLimit = 33
	// forwardedSignalBuffer holds a signal that arrives while the previous one is being forwarded.
	forwardedSignalBuffer = 2
)

const (
	lifetimeLauncherArgument      = "--hippo-internal-lifetime-launcher"
	lifetimeLauncherEnvironment   = "HIPPO_INTERNAL_LIFETIME_LAUNCHER"
	lifetimeCapabilityEnvironment = "HIPPO_INTERNAL_LIFETIME_CAPABILITY"
	lifetimeHandshakeTimeout      = 5 * time.Second
	handshakeDrainGrace           = 250 * time.Millisecond
	lifetimeGroupPollInterval     = 10 * time.Millisecond
)

var errLifetimeHandshakeDeadline = errors.New("lifetime activation handshake exceeded its deadline")

type lifetimeHandshake struct {
	ProcessGroup int    `json:"processGroup,omitempty"`
	Failure      string `json:"failure,omitempty"`
}

type supervisedLifetime struct {
	command      *exec.Cmd
	processGroup int
	exited       chan error
	// usage is a pointer because Engine.Stop copies the struct by value; the
	// copy shares this record, which the wait goroutine writes exactly once.
	usage *childUsage
	// signalLauncher delivers a signal to the launcher itself. It is set only where the launcher supervises descendants.
	signalLauncher func(os.Signal) error
}

// childUsage is the rusage of the launcher the guard reaped. The launcher's
// own wait folds in every descendant the payload waited for, so this covers the
// whole tree that terminated and was reaped. The record is written before the
// exit is sent, and the mutex makes a read that races the exit well defined.
type childUsage struct {
	mutex    sync.Mutex
	cpu      time.Duration
	measured bool
}

// record stores the user and system CPU of a reaped launcher. A nil state is
// unmeasured, so the record stays empty.
func (usage *childUsage) record(state *os.ProcessState) {
	if usage == nil || state == nil {
		return
	}
	usage.mutex.Lock()
	defer usage.mutex.Unlock()
	usage.cpu, usage.measured = state.UserTime()+state.SystemTime(), true
}

// snapshot returns the recorded CPU time, and whether a reap recorded it.
func (usage *childUsage) snapshot() (time.Duration, bool) {
	if usage == nil {
		return 0, false
	}
	usage.mutex.Lock()
	defer usage.mutex.Unlock()

	return usage.cpu, usage.measured
}

// init is the process boundary for the private launcher. It deliberately runs
// before a test binary or the public CLI can interpret the launcher's payload
// arguments. The environment flag and sentinel argument must both match.
//
//nolint:gochecknoinits // A self-exec boundary must precede every possible main, including Go test binaries.
func init() {
	if !lifetimeLauncherAuthorized(os.Args, os.Environ(), descriptorIsPipe) {
		return
	}

	//nolint:forbidigo // The private launcher is a process entry point that must end before any main runs.
	os.Exit(runLifetimeLauncher(os.Args[2], os.Args[3], os.Args[4:]))
}

func descriptorIsPipe(descriptor uintptr) bool {
	var info unix.Stat_t
	err := unix.Fstat(int(descriptor), &info)

	return err == nil && info.Mode&unix.S_IFMT == unix.S_IFIFO
}

func lifetimeLauncherAuthorized(arguments, environment []string, isPipe func(descriptor uintptr) bool) bool {
	return lifetimeLauncherInputsAuthorized(
		arguments, environment, isPipe(lifetimeReportDescriptor), isPipe(lifetimeCapabilityDescriptor),
	)
}

func lifetimeLauncherInputsAuthorized(arguments, environment []string, reportPipe, capabilityPipe bool) bool {
	return environmentValue(environment, lifetimeLauncherEnvironment) == "1" &&
		sessionTokenPattern.MatchString(environmentValue(environment, lifetimeCapabilityEnvironment)) &&
		len(arguments) >= 4 && arguments[1] == lifetimeLauncherArgument &&
		reportPipe && capabilityPipe
}

func withoutEnvironment(environment []string, name string) []string {
	prefix := name + "="
	result := make([]string, 0, len(environment))
	for _, entry := range environment {
		if len(entry) < len(prefix) || entry[:len(prefix)] != prefix {
			result = append(result, entry)
		}
	}

	return result
}

func reportLifetimeHandshake(report *os.File, handshake lifetimeHandshake) error {
	if err := json.NewEncoder(report).Encode(handshake); err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}

func awaitLifetimeHandshake(ctx context.Context, report io.Reader, timeout time.Duration) (lifetimeHandshake, error) {
	type result struct {
		handshake lifetimeHandshake
		err       error
	}
	decoded := make(chan result, 1)
	go func() {
		var handshake lifetimeHandshake
		err := json.NewDecoder(report).Decode(&handshake)
		decoded <- result{handshake: handshake, err: err}
	}()
	timer := time.NewTimer(max(timeout, time.Millisecond))
	defer timer.Stop()
	// A report that has already arrived is the truth about activation even when the
	// caller cancels or the deadline expires in the same instant. Go selects
	// uniformly among ready cases, and a loaded host routinely leaves this
	// goroutine unscheduled long enough for both to become ready, so reading the
	// report only through a peer case would report a launcher that did activate its
	// payload as one that never confirmed. A caller interrupting a healthy start
	// would then see a supervision fault instead of its own cancellation.
	select {
	case outcome := <-decoded:
		return outcome.handshake, outcome.err
	case <-ctx.Done():
		// The launcher writes its report before the payload runs, so a cancellation
		// that arrives once the payload is alive usually races a report that is
		// already written and merely undecoded. Declaring non-confirmation there
		// would blame the launcher for the caller's own interrupt and abandon a
		// started payload, so give the in-flight report a bounded chance to land.
		select {
		case outcome := <-decoded:
			return outcome.handshake, outcome.err
		case <-time.After(handshakeDrainGrace):
		}

		return lifetimeHandshake{}, fmt.Errorf("%w", ctx.Err())
	case <-timer.C:
		select {
		case outcome := <-decoded:
			return outcome.handshake, outcome.err
		default:
		}

		return lifetimeHandshake{}, errLifetimeHandshakeDeadline
	}
}

func startSupervisedLifetime(
	port system.System,
	ctx context.Context, //nolint:revive // The system port leads every adapter signature; the context follows it.
	config RunConfig,
	executable string,
	environment []string,
	identityFiles ...*os.File,
) (*supervisedLifetime, error) {
	launcher, err := port.Runner.Executable()
	if err != nil {
		return nil, err
	}

	return startSupervisedLifetimeWithLauncher(
		port, ctx, config, executable, environment, launcher, lifetimeHandshakeTimeout, identityFiles...,
	)
}

func startSupervisedLifetimeWithLauncher(
	port system.System,
	ctx context.Context, //nolint:revive // The system port leads every adapter signature; the context follows it.
	config RunConfig,
	executable string,
	environment []string,
	launcher string,
	handshakeTimeout time.Duration,
	identityFiles ...*os.File,
) (*supervisedLifetime, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	reportReader, reportWriter, err := port.Files.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = reportReader.Close() }() //nolint:errcheck // The parent only reads from this pipe end, so closing it loses no data.
	capabilityReader, capability, err := launcherCapabilityPipe(port)
	if err != nil {
		_ = reportWriter.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, err
	}
	defer func() { _ = capabilityReader.Close() }() //nolint:errcheck // The parent only reads from this pipe end, so closing it loses no data.
	command := launcherCommand(config, executable, environment, launcher, capability)
	command.ExtraFiles = []*os.File{reportWriter, capabilityReader}
	for _, identity := range identityFiles {
		if identity != nil {
			command.ExtraFiles = append(command.ExtraFiles, identity)
		}
	}
	if err = port.Runner.Start(command); err != nil {
		_ = reportWriter.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, err
	}
	_ = reportWriter.Close() //nolint:errcheck // The child holds its own copy of the report descriptor; this only drops the parent copy.
	lifetime := watchSupervisedLifetime(command)
	handshake, handshakeError := awaitLifetimeHandshake(ctx, reportReader, handshakeTimeout)
	if handshakeError != nil {
		return lifetime, errLifetimeLauncherDidNotConfirm
	}
	if handshake.Failure != "" {
		return lifetime, fmt.Errorf("%w: %s", errLifetimeLauncherCouldNotActivate, handshake.Failure)
	}
	if handshake.ProcessGroup <= 0 {
		return lifetime, errLifetimeLauncherCouldNotActivate
	}
	lifetime.processGroup = handshake.ProcessGroup

	return lifetime, nil
}

// launcherCapabilityPipe makes a fresh launch capability and returns the read end of a pipe that already holds it.
// On any failure it closes both ends.
func launcherCapabilityPipe(port system.System) (*os.File, string, error) {
	capabilityReader, capabilityWriter, err := port.Files.Pipe()
	if err != nil {
		return nil, "", err
	}
	capability, err := token(port)
	if err != nil {
		_ = capabilityWriter.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = capabilityReader.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, "", err
	}
	if _, err = capabilityWriter.WriteString(capability); err != nil {
		_ = capabilityWriter.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.
		_ = capabilityReader.Close() //nolint:errcheck // Cleanup on a failure path: the error returned beside it already decides the outcome.

		return nil, "", fmt.Errorf("%w", err)
	}
	_ = capabilityWriter.Close() //nolint:errcheck // The capability is already in the pipe buffer, so closing the write end cannot lose it.

	return capabilityReader, capability, nil
}

// launcherCommand is the launcher invocation that starts the payload under its own process group.
func launcherCommand(config RunConfig, executable string, environment []string, launcher, capability string) *exec.Cmd {
	arguments := make([]string, 0, lifetimeLaunchArguments+len(config.Arguments))
	arguments = append(arguments, lifetimeLauncherArgument, config.WorkingDirectory, executable)
	arguments = append(arguments, config.Arguments...)
	command := exec.Command(launcher, arguments...) //nolint:noctx,gosec // The supervised lifetime owns the launcher: it signals the process group and reaps it, which a context kill of the leader alone would bypass.
	command.Env = withEnvironment(environment, lifetimeLauncherEnvironment, "1")
	command.Env = withEnvironment(command.Env, lifetimeCapabilityEnvironment, capability)
	command.Env = withEnvironment(command.Env, lifetimeGraceEnvironment, strconv.FormatInt(int64(config.Policy.TerminationGrace), 10))
	command.Stdin, command.Stdout, command.Stderr = config.ChildStdin, config.ChildStdout, config.ChildStderr

	return command
}

// watchSupervisedLifetime waits for the started launcher in the background, recording its usage before its exit.
func watchSupervisedLifetime(command *exec.Cmd) *supervisedLifetime {
	usage := &childUsage{}
	lifetime := &supervisedLifetime{command: command, exited: make(chan error, 1), usage: usage}
	if launcherSupervisesDescendants {
		lifetime.signalLauncher = func(signal os.Signal) error { return command.Process.Signal(signal) }
	}
	go func() {
		waitError := command.Wait()
		// The usage is recorded before the exit is sent, so the send orders it.
		usage.record(command.ProcessState)
		lifetime.exited <- waitError
	}()

	return lifetime
}

// requestStop asks the run to stop. A launcher that supervises descendants receives the request itself, so it can
// record a forced stop and retire the whole tree; any other launcher gets the signal on its payload group, as before.
func requestStop(port system.System, lifetime *supervisedLifetime, signal syscall.Signal) error {
	if lifetime.signalLauncher == nil {
		return signalGroup(port, lifetime.processGroup, signal)
	}
	if err := lifetime.signalLauncher(signal); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
		return err
	}

	return nil
}

func processGroupAlive(processGroup int) (bool, error) {
	if processGroup <= 0 {
		return false, errInvalidChildProcessGroup
	}
	err := syscall.Kill(-processGroup, 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}

	return true, fmt.Errorf("%w", err)
}

func waitForProcessGroupRetirement(processGroup int) error {
	for {
		alive, err := processGroupAlive(processGroup)
		if err != nil || !alive {
			return err
		}
		time.Sleep(lifetimeGroupPollInterval)
	}
}

func runLifetimeLauncher(workingDirectory, executable string, arguments []string) int {
	sup := productionSupervision()
	grace, err := launcherGrace(os.Environ())
	if err != nil {
		warnf(os.Stderr, "%v", err)

		return 1
	}
	sup.grace = grace

	return runLifetimeLauncherSupervised(
		sup, os.NewFile(lifetimeReportDescriptor, "hippo-lifetime-report"),
		os.NewFile(lifetimeCapabilityDescriptor, "hippo-lifetime-capability"), workingDirectory, executable, arguments,
	)
}

// launcherCapabilityMatches reports whether the capability read from its pipe is exactly the one the launcher's
// environment names, compared in constant time.
func launcherCapabilityMatches(capabilityReader io.Reader) bool {
	expectedCapability := os.Getenv(lifetimeCapabilityEnvironment)
	actualCapability, err := io.ReadAll(io.LimitReader(capabilityReader, lifetimeCapabilityReadLimit))

	return err == nil && len(actualCapability) == len(expectedCapability) &&
		subtle.ConstantTimeCompare(actualCapability, []byte(expectedCapability)) == 1
}

// payloadCommand is the payload invocation in its own process group, without the launcher's environment.
func payloadCommand(workingDirectory, executable string, arguments []string) *exec.Cmd {
	command := exec.Command(executable, arguments...) //nolint:gosec,noctx // The caller supplies an argv-safe executable and arguments; no shell interpolation occurs.
	command.Dir = workingDirectory
	command.Env = withoutEnvironment(os.Environ(), lifetimeLauncherEnvironment)
	command.Env = withoutEnvironment(command.Env, lifetimeCapabilityEnvironment)
	command.Env = withoutEnvironment(command.Env, lifetimeGraceEnvironment)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	return command
}

// abandonPayload stops and reaps a payload whose start the launcher could not report, and restores the terminal.
func abandonPayload(sup launcherSupervision, command *exec.Cmd, processGroup int, terminal *terminalForeground) {
	_ = syscall.Kill(-processGroup, syscall.SIGKILL) //nolint:errcheck // The payload failed to start; these only stop and reap whatever did start.
	if sup.tree {
		stop := &stopRecord{}
		stop.mark(sup.now())
		_, _ = superviseTree(sup, processGroup, stop, terminal.restoreProduction) //nolint:errcheck // The payload failed to start; supervision only stops and reaps what started.

		return
	}
	_ = command.Wait()                              //nolint:errcheck // The payload failed to start; these only stop and reap whatever did start.
	_ = waitForProcessGroupRetirement(processGroup) //nolint:errcheck // The payload failed to start; these only stop and reap whatever did start.
	_ = terminal.restore(system.Production)         //nolint:errcheck // Restoring the terminal is best effort while the launcher unwinds.
}

// signalForwarder routes the launcher's signals to the payload's group, and marks the stop for each signal it forwards. It
// runs on its own goroutine until it is ended. drain and end are how the supervision syncs with it.
type signalForwarder struct {
	signals  <-chan os.Signal
	group    int
	stop     *stopRecord
	drains   chan chan struct{}
	ends     chan struct{}
	finished chan struct{}
}

// forwardSignalsToGroup starts forwarding the launcher's signals to the payload's group and marks the stop for each one.
// drain waits until every signal buffered so far has been forwarded and marked. end stops the forwarder once the caller is
// done. Between the two, signals keep being forwarded, so a signal that arrives during a later retirement pass still
// reaches the group.
func forwardSignalsToGroup(signals <-chan os.Signal, group int, stop *stopRecord) (func(), func()) {
	forwarder := &signalForwarder{
		signals: signals, group: group, stop: stop,
		drains: make(chan chan struct{}), ends: make(chan struct{}), finished: make(chan struct{}),
	}
	go forwarder.run()

	return forwarder.drain, forwarder.end
}

func (forwarder *signalForwarder) run() {
	defer close(forwarder.finished)
	for {
		select {
		case received, open := <-forwarder.signals:
			if !open {
				return
			}
			forwarder.forward(received)
		case reply := <-forwarder.drains:
			forwarder.flush()
			close(reply)
		case <-forwarder.ends:
			forwarder.flush()

			return
		}
	}
}

func (forwarder *signalForwarder) forward(received os.Signal) {
	signalValue, ok := received.(syscall.Signal)
	if !ok {
		return
	}
	// The group is signalled before the stop is marked, so a supervisor that sees the stop knows the group has its signal.
	_ = syscall.Kill(-forwarder.group, signalValue) //nolint:errcheck // The group may already have exited, and a signal to a gone group changes nothing.
	forwarder.stop.mark(time.Now())
}

// flush forwards every signal already buffered, and returns without waiting for more.
func (forwarder *signalForwarder) flush() {
	for len(forwarder.signals) > 0 {
		forwarder.forward(<-forwarder.signals)
	}
}

func (forwarder *signalForwarder) drain() {
	reply := make(chan struct{})
	select {
	case forwarder.drains <- reply:
		<-reply
	case <-forwarder.finished:
	}
}

func (forwarder *signalForwarder) end() {
	close(forwarder.ends)
	<-forwarder.finished
}

// restoreProduction gives the terminal back to the launcher's session, as the supervision needs when the payload is reaped.
func (terminal *terminalForeground) restoreProduction() error {
	return terminal.restore(system.Production)
}

// superviseForwarded supervises the payload while the launcher forwards its own signals to the payload's group. Before the
// supervision's decision, the buffered signals are drained, so a stop that arrived just before the decision is not lost: a
// second pass then forces retirement of what the clean exit left running. The forwarder keeps routing signals through that
// second pass and ends only when this function returns, so the launcher stays signal-aware while it retires.
func superviseForwarded(sup launcherSupervision, command *exec.Cmd, processGroup int, terminal *terminalForeground, forwarded chan os.Signal) (int, error) {
	stop := &stopRecord{wake: sup.wake}
	drain, end := forwardSignalsToGroup(forwarded, processGroup, stop)
	defer end()
	code, err := superviseLifetime(sup, command, processGroup, stop, terminal)
	drain()
	if err != nil || !sup.tree || (!stop.requested() && len(forwarded) == 0) {
		return code, err
	}
	_, err = superviseTree(sup, processGroup, stop, terminal.restoreProduction)

	return code, err
}

// runLifetimeLauncherFiles is the launcher body behind its descriptor binding:
// file descriptors 3 and 4 only exist across the exec boundary, so the binding
// stays in runLifetimeLauncher while everything after it is directly testable.
func runLifetimeLauncherFiles(report, capabilityReader *os.File, workingDirectory, executable string) int {
	return runLifetimeLauncherSupervised(launcherSupervision{}, report, capabilityReader, workingDirectory, executable, nil)
}

// runLifetimeLauncherSupervised is the launcher body behind its descriptor binding. The supervision decides how far
// the launcher reaches beyond the payload group; the zero value is the legacy launcher.
func runLifetimeLauncherSupervised(
	sup launcherSupervision, report, capabilityReader *os.File, workingDirectory, executable string, arguments []string,
) int {
	if report == nil || capabilityReader == nil {
		return 1
	}
	defer func() { _ = report.Close() }()           //nolint:errcheck // The launcher is finished with this pipe end and exits next; a close failure changes nothing.
	defer func() { _ = capabilityReader.Close() }() //nolint:errcheck // The launcher is finished with this pipe end and exits next; a close failure changes nothing.
	if !launcherReady(sup, report, capabilityReader) {
		return 1
	}

	forwardedSignals := make(chan os.Signal, forwardedSignalBuffer)
	signal.Notify(forwardedSignals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(forwardedSignals)
	stopChildExits := notifyChildExits(sup.wake)
	defer stopChildExits()

	command := payloadCommand(workingDirectory, executable, arguments)
	terminal := prepareTerminalForeground(system.Production, os.Stdin)
	terminal.configure(command.SysProcAttr)
	if err := startPayloadShielded(sup, command.Start); err != nil {
		_ = reportLifetimeHandshake(report, lifetimeHandshake{Failure: "payload start failed"}) //nolint:errcheck // The launcher is already failing; a report it cannot deliver leaves the parent to see the exit.
		_ = terminal.restore(system.Production)                                                 //nolint:errcheck // Restoring the terminal is best effort while the launcher unwinds.

		return 1
	}
	processGroup := command.Process.Pid
	if err := reportLifetimeHandshake(report, lifetimeHandshake{ProcessGroup: processGroup}); err != nil {
		abandonPayload(sup, command, processGroup, terminal)

		return 1
	}
	_ = report.Close() //nolint:errcheck // The launcher is finished with this pipe end and exits next; a close failure changes nothing.

	code, supervisionError := superviseForwarded(sup, command, processGroup, terminal, forwardedSignals)
	if supervisionError != nil {
		return 1
	}

	return code
}

// launcherReady checks the capability, closes the descriptors the payload must not hold, and prepares the launcher
// process that the payload inherits from. It reports a failure to the parent and returns false when the launcher
// cannot proceed.
func launcherReady(sup launcherSupervision, report, capabilityReader *os.File) bool {
	if !launcherCapabilityMatches(capabilityReader) {
		_ = reportLifetimeHandshake(report, lifetimeHandshake{Failure: "launcher capability failed"}) //nolint:errcheck // The launcher is already failing; a report it cannot deliver leaves the parent to see the exit.

		return false
	}
	_ = capabilityReader.Close() //nolint:errcheck // The launcher is finished with this pipe end and exits next; a close failure changes nothing.
	// The launcher exclusively owns its report channel and advisory-lock
	// descriptions. None may cross the next exec boundary into arbitrary
	// payload code, where a forged handshake or explicit unlock could corrupt
	// supervision and kernel ownership.
	syscall.CloseOnExec(lifetimeReportDescriptor)
	syscall.CloseOnExec(lifetimeFirstLockDescriptor)
	syscall.CloseOnExec(lifetimeSecondLockDescriptor)
	// Orphans must reparent here, not to init, before the payload can create any.
	if sup.subreaper != nil {
		if err := sup.subreaper(); err != nil {
			_ = reportLifetimeHandshake(report, lifetimeHandshake{Failure: "launcher could not become a child subreaper"}) //nolint:errcheck // The launcher is already failing; a report it cannot deliver leaves the parent to see the exit.

			return false
		}
	}
	// A run that cannot signal through pidfds would risk a reused pid, so the payload never starts.
	if sup.probe != nil {
		if err := sup.probe(); err != nil {
			_ = reportLifetimeHandshake(report, lifetimeHandshake{Failure: fmt.Sprintf("launcher needs pidfd support (Linux 5.3 or later): %v", err)}) //nolint:errcheck // The launcher is already failing; a report it cannot deliver leaves the parent to see the exit.

			return false
		}
	}

	return true
}

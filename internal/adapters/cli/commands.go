package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

// defaultWatchInterval is the shortest gap between watch snapshots when --interval is not given.
const defaultWatchInterval = 5 * time.Second

type configOptions struct {
	configPath string
	// requestedProfileFlag is the text of --profile, which names no profile
	// until requestedProfile reads it as one.
	requestedProfileFlag string
}

// requestedProfile is the profile --profile names, or none when it is absent,
// which asks for the catalog's default.
func (options configOptions) requestedProfile() policy.ProfileName {
	return policy.ProfileName(options.requestedProfileFlag)
}

type versionOptions struct {
	jsonOutput bool
}

type statusOptions struct {
	configOptions

	jsonOutput bool
	diskPath   string
	source     string
	tags       []string
}

type watchOptions struct {
	statusOptions

	interval time.Duration
}

type historyOptions struct {
	jsonOutput   bool
	jsonLines    bool
	since        string
	source       string
	tags         []string
	classFlag    string
	resourceTier string
	outcomeFlag  string
}

type monitorOptions struct {
	configOptions

	jsonOutput bool
	diskPath   string
	interval   time.Duration
}

type runOptions struct {
	configOptions

	// observeChild is called with a started child's status, and only then. It
	// is what lets the boundary pass that status through untouched rather than
	// treating it as one hippo chose.
	observeChild func(int)
	command      []string
	// classFlag is the --class text. class is what it names, read once at the
	// command-line boundary before anything else runs on it.
	classFlag              string
	class                  policy.TaskClass
	workingDir             string
	diskPath               string
	leasePort              int
	leaseOwner             string
	leaseMinimum           int
	leaseMaximum           int
	reserveCPU             int
	reserveMemoryMiB       int64
	resourceTier           string
	source                 string
	label                  string
	labelSet               bool
	tags                   []string
	concurrencyEnvironment []string
	waitForAdmission       time.Duration
}

type releaseCheckOptions struct {
	configOptions

	diskPath string
}

type releaseAssessOptions struct {
	configOptions

	summaryPath string
}

type releaseMonitorOptions struct {
	configOptions

	outputPath     string
	summaryPath    string
	deploymentRoot string
	healthURL      string
	routedOrigin   string
	servicePorts   []int
	durationMs     int64
}

// exitStatusHelp publishes the closed vocabulary in --help, so the numbers a
// caller has to branch on are discoverable from the tool rather than only from
// its documentation.
const exitStatusHelp = `Exit statuses:
  0    the work ran and the answer is affirmative
  1    the work ran and the answer is negative
  2    the invocation could not be used, or hippo hit an internal fault
  124  a limit stopped the work; retry when it lifts
  125  hippo failed before, while, or after starting the work
  126  the command exists and could not be executed
  127  the command was not found
  N    a started command's own status, or 128+N when a signal ended it
       or interrupted hippo

Every failure also names a reason, as hippo: [hippo.area.reason] on
stderr and as error.code in the JSON body beneath it.`

func (application Application) rootCommand(execution *commandExecution) *cobra.Command {
	var showVersion bool
	var colour, outputFormat string

	command := &cobra.Command{
		Use:   "hippo",
		Short: "Protect local development work from resource pressure",
		Long: "HIPPO — Host Infrastructure Pressure & Process Orchestrator — admits, supervises, and sheds local " +
			"development work from host resource evidence.\n\n" + exitStatusHelp,
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		// Every command inherits the global flags, so every command checks
		// them here, after Cobra parsed them and before anything runs. A value
		// neither flag has is the caller's mistake, never something to ignore.
		PersistentPreRunE: func(command *cobra.Command, _ []string) error {
			command.SilenceUsage = true
			execution.accepted = true

			return globalFlagMistake(command, colour, outputFormat)
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			if showVersion {
				return executeHandler(command, execution, func() (int, error) {
					return application.version(versionOptions{})
				})
			}

			// Being asked to do nothing is not doing nothing successfully.
			// Exiting 0 here would tell a script that whatever it meant to run
			// had run, which is the one thing that definitely did not happen.
			execution.usage = command.UsageString()

			message := "no command given"
			if len(arguments) > 0 {
				message = fmt.Sprintf("unknown command %q", arguments[0])
			}

			return status.Fail(status.CodeArgsInvalid, "%s", message)
		},
	}
	command.Flags().BoolVar(&showVersion, "version", false, "print build version information and exit")
	command.PersistentFlags().StringVar(&colour, colourFlagName, colourAuto,
		"colour diagnostics: always, never, or auto")
	command.PersistentFlags().StringVar(&outputFormat, outputFlagName, outputText,
		"diagnostic format: text, or json to add a machine-readable failure body on stderr")

	command.AddCommand(
		application.versionCommand(execution),
		application.statusCommand(execution),
		application.watchCommand(execution),
		application.historyCommand(execution),
		application.monitorCommand(execution),
		application.runCommand(execution),
		application.releaseCommand(execution),
	)
	return command
}

const (
	colourFlagName = "color"
	colourAuto     = "auto"
	outputFlagName = "output"
	outputText     = "text"
	outputJSON     = "json"
)

// globalFlagMistake refuses a --color or --output value neither flag has. A
// command that defines --output for itself, as release monitor does, owns that
// value, so only --color is the global flag's to check there.
func globalFlagMistake(command *cobra.Command, colour, outputFormat string) error {
	switch strings.ToLower(colour) {
	case "always", "never", colourAuto:
	default:
		return status.Failure{
			Code: status.CodeArgsInvalid, Field: "--" + colourFlagName,
			Message: fmt.Sprintf("--color must be always, never, or auto, not %q", colour),
		}
	}
	if command.LocalNonPersistentFlags().Lookup(outputFlagName) != nil {
		return nil
	}
	switch outputFormat {
	case outputText, outputJSON:
		return nil
	default:
		return status.Failure{
			Code: status.CodeArgsInvalid, Field: "--" + outputFlagName,
			Message: fmt.Sprintf("--output must be text or json, not %q", outputFormat),
		}
	}
}

// requireSubcommands makes every command that only groups other commands
// refuse to run on its own. Left alone, Cobra prints such a command's help to
// stdout and exits 0 for a missing or unknown subcommand, which tells a script
// its work ran when nothing did.
func requireSubcommands(root *cobra.Command, execution *commandExecution) {
	for _, command := range root.Commands() {
		if command.HasSubCommands() && !command.Runnable() {
			group := command
			group.Args = cobra.ArbitraryArgs
			group.RunE = func(command *cobra.Command, arguments []string) error {
				execution.usage = command.UsageString()
				if len(arguments) == 0 {
					return status.Fail(status.CodeArgsInvalid, "%s requires a subcommand", command.CommandPath())
				}

				return status.Fail(status.CodeArgsInvalid, "unknown command %q for %q", arguments[0], command.CommandPath())
			}
		}
		requireSubcommands(command, execution)
	}
}

func addConfigFlags(command *cobra.Command, options *configOptions) {
	command.Flags().StringVar(&options.configPath, "config", "", "strict local JSON configuration")
	command.Flags().StringVar(&options.requestedProfileFlag, "profile", "", "requested resource profile")
}

func (application Application) versionCommand(execution *commandExecution) *cobra.Command {
	options := versionOptions{}
	command := &cobra.Command{
		Use:   "version",
		Short: "Print build version information",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.version(options)
			})
		},
	}
	command.Flags().BoolVar(&options.jsonOutput, "json", false, "emit JSON")

	return command
}

func (application Application) statusCommand(execution *commandExecution) *cobra.Command {
	options := statusOptions{}
	command := &cobra.Command{
		Use:   "status",
		Short: "Inspect current resource evidence",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.status(command.Context(), options)
			})
		},
	}
	command.Flags().BoolVar(&options.jsonOutput, "json", false, "emit JSON")
	command.Flags().StringVar(&options.diskPath, "disk-path", ".", "path whose free space is measured")
	command.Flags().StringVar(&options.source, "source", "", "filter owner and waiter rows by source")
	command.Flags().StringArrayVar(&options.tags, "tag", nil, "filter owner and waiter rows by key=value; repeatable")
	addConfigFlags(command, &options.configOptions)

	return command
}

func (application Application) watchCommand(execution *commandExecution) *cobra.Command {
	options := watchOptions{}
	command := &cobra.Command{
		Use:   "watch",
		Short: "Watch resource, admission, and queue transitions",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.watch(command.Context(), options)
			})
		},
	}
	command.Flags().DurationVar(&options.interval, "interval", defaultWatchInterval, "minimum interval between snapshots")
	command.Flags().BoolVar(&options.jsonOutput, "json", false, "emit one JSON object per changed snapshot")
	command.Flags().StringVar(&options.diskPath, "disk-path", ".", "path whose free space is measured")
	command.Flags().StringVar(&options.source, "source", "", "filter owner and waiter rows by source")
	command.Flags().StringArrayVar(&options.tags, "tag", nil, "filter owner and waiter rows by key=value; repeatable")
	addConfigFlags(command, &options.configOptions)

	return command
}

func (application Application) historyCommand(execution *commandExecution) *cobra.Command {
	options := historyOptions{}
	command := &cobra.Command{
		Use:   "history",
		Short: "Query bounded shared run summaries",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.history(options)
			})
		},
	}
	command.Flags().StringVar(&options.since, "since", "30d", "rolling duration such as 12h or 30d")
	command.Flags().StringVar(&options.source, "source", "", "filter by source")
	command.Flags().StringArrayVar(&options.tags, "tag", nil, "filter by key=value; repeatable")
	command.Flags().StringVar(&options.classFlag, "class", "", "filter by task class")
	command.Flags().StringVar(&options.resourceTier, "resource-tier", "", "filter by resource tier")
	command.Flags().StringVar(&options.outcomeFlag, "outcome", "", "filter by outcome")
	command.Flags().BoolVar(&options.jsonOutput, "json", false, "emit one JSON document")
	command.Flags().BoolVar(&options.jsonLines, "jsonl", false, "emit one JSON object per row")

	return command
}

func (application Application) monitorCommand(execution *commandExecution) *cobra.Command {
	options := monitorOptions{}
	command := &cobra.Command{
		Use:   "monitor",
		Short: "Monitor resource-state transitions",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.monitor(command.Context(), options)
			})
		},
	}
	command.Flags().StringVar(&options.diskPath, "disk-path", ".", "path whose free space is measured")
	command.Flags().DurationVar(&options.interval, "interval", time.Second, "sample interval")
	command.Flags().BoolVar(&options.jsonOutput, "json", false, "emit one JSON object per transition")
	addConfigFlags(command, &options.configOptions)

	return command
}

func requireGuardedCommand(command *cobra.Command, arguments []string) error {
	separator := command.ArgsLenAtDash()
	if separator < 0 || separator >= len(arguments) {
		return errRunRequiresFollowedByA
	}
	if separator != 0 {
		return fmt.Errorf("%w: %v", errUnknownRunArguments, arguments[:separator])
	}

	return nil
}

func (application Application) runCommand(execution *commandExecution) *cobra.Command {
	options := runOptions{}
	command := &cobra.Command{
		Use:   "run -- <command> [arguments...]",
		Short: "Run a command under resource supervision",
		Args:  requireGuardedCommand,
		RunE: func(command *cobra.Command, arguments []string) error {
			options.command = append([]string{}, arguments...)
			options.labelSet = command.Flags().Changed("label")
			options.observeChild = func(childStatus int) { execution.childStatus = &childStatus }

			return executeHandler(command, execution, func() (int, error) {
				class, mistake := runClass(options.classFlag)
				if mistake != nil {
					return 0, mistake
				}
				options.class = class
				if mistake = runArgumentMistake(options); mistake != nil {
					return 0, mistake
				}

				return application.run(command.Context(), options)
			})
		},
	}
	command.Flags().StringVar(&options.classFlag, "class", "ephemeral", "task class")
	command.Flags().StringVar(&options.workingDir, "cwd", "", "child working directory")
	command.Flags().StringVar(&options.diskPath, "disk-path", "", "path whose free space is measured")
	command.Flags().IntVar(&options.leasePort, "lease-port", 0, "service port to lease")
	command.Flags().StringVar(&options.leaseOwner, "lease-owner", "", "service port owner; requires --lease-port")
	command.Flags().IntVar(&options.leaseMinimum, "lease-min", 0, "minimum allowed leased port; requires --lease-port")
	command.Flags().IntVar(&options.leaseMaximum, "lease-max", 0, "maximum allowed leased port; requires --lease-port")
	command.Flags().IntVar(&options.reserveCPU, "reserve-cpu", 0, "fixed CPU reservation; zero selects an automatic fair share")
	command.Flags().Int64Var(&options.reserveMemoryMiB, "reserve-memory-mib", 0, "fixed memory reservation in MiB; zero selects an automatic fair share")
	command.Flags().StringVar(&options.resourceTier, "resource-tier", "", "resource tier: light, standard, heavy, or very-heavy (very-heavy only where the configuration declares it; a last resort)")
	command.Flags().StringVar(&options.source, "source", "", "privacy-safe source label overriding hippo.identity.json")
	command.Flags().StringVar(&options.label, "label", "", "privacy-safe display label; defaults to executable basename")
	command.Flags().StringArrayVar(&options.tags, "tag", nil, "privacy-safe key=value label; repeatable")
	command.Flags().DurationVar(
		&options.waitForAdmission,
		"wait-for-admission",
		0,
		"schema-2 queue deadline without a resource tier; a tier sets its own",
	)
	command.Flags().StringArrayVar(
		&options.concurrencyEnvironment,
		"concurrency-env",
		nil,
		"child environment variable that receives resolved concurrency; repeatable",
	)
	addConfigFlags(command, &options.configOptions)

	return command
}

func (application Application) releaseCommand(execution *commandExecution) *cobra.Command {
	command := &cobra.Command{
		Use:   "release",
		Short: "Check and monitor release resource safety",
	}
	command.AddCommand(
		application.releaseCheckCommand(execution),
		application.releaseAssessCommand(execution),
		application.releaseMonitorCommand(execution),
	)

	return command
}

func (application Application) releaseCheckCommand(execution *commandExecution) *cobra.Command {
	options := releaseCheckOptions{}
	command := &cobra.Command{
		Use:   "check",
		Short: "Check release admission and stability",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.releaseCheck(command.Context(), options)
			})
		},
	}
	command.Flags().StringVar(&options.diskPath, "disk-path", ".", "deployment path")
	addConfigFlags(command, &options.configOptions)

	return command
}

func (application Application) releaseAssessCommand(execution *commandExecution) *cobra.Command {
	options := releaseAssessOptions{}
	command := &cobra.Command{
		Use:   "assess",
		Short: "Assess a release evidence summary",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.releaseAssess(command.Context(), options)
			})
		},
	}
	command.Flags().StringVar(&options.summaryPath, "summary", "", "summary JSON path")
	addConfigFlags(command, &options.configOptions)

	return command
}

func (application Application) releaseMonitorCommand(execution *commandExecution) *cobra.Command {
	environment := environmentMap(application.Environment)
	options := releaseMonitorOptions{
		healthURL:    environment["HIPPO_HEALTH_URL"],
		routedOrigin: environment["HIPPO_ROUTED_ORIGIN"],
	}
	command := &cobra.Command{
		Use:   "monitor",
		Short: "Capture release overlap evidence",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return executeHandler(command, execution, func() (int, error) {
				return application.releaseMonitor(command.Context(), options)
			})
		},
	}
	command.Flags().StringVar(&options.outputPath, "output", "", "sample output")
	command.Flags().StringVar(&options.summaryPath, "summary", "", "summary output")
	command.Flags().StringVar(&options.deploymentRoot, "deployment-root", "", "deployment root")
	command.Flags().Int64Var(&options.durationMs, "duration-ms", 0, "optional duration in milliseconds")
	command.Flags().StringVar(&options.healthURL, "health-url", options.healthURL, "local health URL")
	command.Flags().StringVar(&options.routedOrigin, "routed-origin", options.routedOrigin, "bare HTTPS routed origin")
	command.Flags().IntSliceVar(&options.servicePorts, "service-port", nil, "service port included in RSS accounting; repeatable")
	addConfigFlags(command, &options.configOptions)

	return command
}

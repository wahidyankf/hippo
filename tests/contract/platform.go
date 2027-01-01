package contract

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	messages "github.com/cucumber/messages/go/v34"
)

// LinuxPlatform and DarwinPlatform are the operating systems a scenario may be bound to. They are the two legs of the
// workflow that runs the end-to-end suites, so together they are the end-to-end level.
const (
	LinuxPlatform  = "linux"
	DarwinPlatform = "darwin"
)

const platformCommentPrefix = "# Platform("

// Platform reasons shared by many rows, so each is written once.
const (
	reasonLinuxCapacity  = "macOS offers a caller no input that sets physical memory, so only Linux kernel evidence presents this host"
	reasonLinuxEvidence  = "the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read"
	reasonDarwinDegraded = "degraded admission and compressor pressure need a macOS reading, and the Linux collector reports no compressor evidence"
	reasonDarwinHost     = "the scenario's host is a macOS one, which only the macOS collector reports"
)

// PlatformBinding names the one operating system whose leg runs a scenario at an adapter's boundary, and why no input
// of the other system presents the scenario's host. It is not an exemption: the scenario still runs at that level.
type PlatformBinding struct {
	Scenario string
	Platform string
	Reason   string
}

// PlatformBindings is the reviewed, exact inventory of scenarios that one system's leg runs.
var PlatformBindings = map[string][]PlatformBinding{ //nolint:gochecknoglobals // A fixed table that the tests only read.
	E2E: slices.Concat(
		boundTo(LinuxPlatform, reasonLinuxCapacity,
			"Balanced work falls back on a small runner",
			"The last-resort floor follows the minimal lineage",
		),
		boundTo(LinuxPlatform, reasonLinuxEvidence,
			"Swap headroom counts as memory while the host is within its allowance",
			"Without swap counting the same host is critical on memory",
			"Swap use beyond the allowance is reported without changing the state",
			"Critical memory pressure stays critical within the allowance",
			"Swap-out growth is left to memory PSI while counting is on",
			"A RAM-proportional warning fires below the percent threshold",
			"A RAM-proportional warning honors its floor",
			"A RAM-proportional critical fires above the fixed critical floor",
			"Swap-out pressure within the swap multiple is waived",
			"The swap multiple never waives critical memory pressure",
			"The swap multiple keeps the over-allowance advisory",
			"Swap in use above the declared value is a warning",
			"Swap in use exactly at the declared value is normal",
			"Without the key, deep swap is not a state",
			"Linux cgroup memory limits host capacity",
			"Linux reclaimable file cache stays available",
			"Linux without swap remains usable",
			"Linux PSI detects active memory contention",
			"Linux swap counts toward the allowance when counting is on",
			"The swap allowance is the smaller of memory and swap, rounded up to whole GiB",
			"A host that cannot count swap has no swap allowance",
			"Swap is not counted when the setting is off",
		),
		boundTo(DarwinPlatform, reasonDarwinDegraded,
			"Stable macOS warning admits degraded work",
			"Growing pressure defers degraded work",
			"Strict work never uses degraded admission",
			"A configured profile derived from balanced admits degraded work",
			"A configured profile outside balanced's lineage never uses degraded admission",
			"Compressor growth requires both payload and growth",
		),
		boundTo(DarwinPlatform, reasonDarwinHost, "A macOS host has no swap allowance"),
	),
}

func boundTo(platform, reason string, scenarios ...string) []PlatformBinding {
	rows := make([]PlatformBinding, 0, len(scenarios))
	for _, scenario := range scenarios {
		rows = append(rows, PlatformBinding{Scenario: scenario, Platform: platform, Reason: reason})
	}
	return rows
}

// platforms lists the systems a scenario may be bound to.
func platforms() []string { return []string{LinuxPlatform, DarwinPlatform} }

// platformTag matches any tag written in the form of a platform tag, known or not.
var platformTag = regexp.MustCompile(`^@([a-z0-9]+)-on-(.*)$`)

// knownPlatformTag splits a platform tag into its level and system, and reports false for a level that binds no
// platform and for a system that no leg runs.
func knownPlatformTag(tag string) (Adapter, string, bool) {
	for _, adapter := range Adapters() {
		if adapter.PlatformTagPrefix == "" {
			continue
		}
		system, found := strings.CutPrefix(tag, adapter.PlatformTagPrefix)
		if found && slices.Contains(platforms(), system) {
			return adapter, system, true
		}
	}
	return Adapter{}, "", false
}

// platformScenario is one Scenario or Scenario Outline as its platform rules see it: its own tags, not the inherited
// ones, and the platform comments written directly above them.
type platformScenario struct {
	name     string
	tags     []string
	comments []string
}

// platformCorpus collects the platform view of the feature files, and the defects that need no inventory to see.
type platformCorpus struct {
	scenarios []platformScenario
	errors    []error
}

// inspectPlatformFeature reads one parsed feature file.
func (corpus *platformCorpus) inspectPlatformFeature(uri string, feature *messages.Feature, comments []*messages.Comment) {
	if feature == nil {
		return
	}
	lines := map[int64]string{}
	for _, comment := range comments {
		lines[comment.Location.Line] = strings.TrimSpace(comment.Text)
	}
	corpus.refusePlatformTags(uri, "a Feature", feature.Tags)
	for _, child := range feature.Children {
		corpus.inspectPlatformScenario(uri, child.Scenario, lines)
		if child.Rule == nil {
			continue
		}
		corpus.refusePlatformTags(uri, "a Rule", child.Rule.Tags)
		for _, nested := range child.Rule.Children {
			corpus.inspectPlatformScenario(uri, nested.Scenario, lines)
		}
	}
	for line, text := range lines {
		if strings.HasPrefix(text, platformCommentPrefix) {
			corpus.errors = append(corpus.errors, fmt.Errorf("%s:%d: no scenario stands under the platform comment", uri, line))
		}
	}
}

// refusePlatformTags rejects a platform tag anywhere but on one scenario, where it would bind many at once.
func (corpus *platformCorpus) refusePlatformTags(uri, place string, tags []*messages.Tag) {
	for _, tag := range tags {
		if platformTag.MatchString(tag.Name) {
			corpus.errors = append(corpus.errors, fmt.Errorf("%s: %s is on %s; a platform tag belongs on one scenario", uri, tag.Name, place))
		}
	}
}

// inspectPlatformScenario keeps one scenario's tags and takes the platform comments above them out of lines.
func (corpus *platformCorpus) inspectPlatformScenario(uri string, scenario *messages.Scenario, lines map[int64]string) {
	if scenario == nil {
		return
	}
	for _, examples := range scenario.Examples {
		corpus.refusePlatformTags(uri, "Examples", examples.Tags)
	}
	found := platformScenario{name: scenario.Name}
	first := scenario.Location.Line
	for _, tag := range scenario.Tags {
		found.tags = append(found.tags, tag.Name)
		first = min(first, tag.Location.Line)
	}
	for line := first - 1; ; line-- {
		text, comment := lines[line]
		if !comment {
			break
		}
		if strings.HasPrefix(text, platformCommentPrefix) {
			found.comments = append(found.comments, text)
			delete(lines, line)
		}
	}
	corpus.scenarios = append(corpus.scenarios, found)
}

// boundPlatform is the level and system one scenario's own tag binds it to. It holds the scenario's tags and comment to
// each other, and returns no system for a scenario that is bound to none or breaks a rule.
func (scenario platformScenario) boundPlatform() (Adapter, string, string, []error) {
	var bound []string
	var problems []error
	fail := func(format string, values ...any) {
		problems = append(problems, fmt.Errorf("scenario %q "+format, append([]any{scenario.name}, values...)...))
	}
	for _, tag := range scenario.tags {
		if !platformTag.MatchString(tag) {
			continue
		}
		if _, _, known := knownPlatformTag(tag); !known {
			fail("has the unknown platform tag %q", tag)
			continue
		}
		bound = append(bound, tag)
	}
	switch {
	case len(bound) > 1:
		fail("has more than one platform tag")
		return Adapter{}, "", "", problems
	case len(bound) == 0:
		if len(scenario.comments) > 0 {
			fail("has a platform comment and no platform tag")
		}
		return Adapter{}, "", "", problems
	}
	adapter, system, _ := knownPlatformTag(bound[0])
	if slices.Contains(scenario.tags, adapter.ExemptionTag) {
		fail("is both exempt and bound to a platform")
	}
	reason, err := platformCommentReason(adapter, system, scenario.comments)
	if err != nil {
		fail("%w", err)
	}
	return adapter, system, reason, problems
}

// platformCommentReason reads the one comment a platform tag stands under, and returns the reason it gives.
func platformCommentReason(adapter Adapter, system string, comments []string) (string, error) {
	malformed := fmt.Errorf("needs one \"# Platform(%s): <os>; <reason>; alternative-proof: <test>\" comment above its tag", adapter.Name)
	if len(comments) != 1 {
		return "", malformed
	}
	rest, found := strings.CutPrefix(comments[0], platformCommentPrefix+adapter.Name+"): ")
	named, rest, separated := strings.Cut(rest, "; ")
	reason, proof, proven := strings.Cut(rest, "; alternative-proof: ")
	if !found || !separated || !proven || strings.TrimSpace(reason) == "" || strings.TrimSpace(proof) == "" {
		return "", malformed
	}
	if named != system {
		return "", fmt.Errorf("is tagged for %s but its comment names %s", system, named)
	}
	return strings.TrimSpace(reason), nil
}

// validatePlatforms holds every scenario's platform tag, its comment, and the adapter's inventory to one another. It
// checks both systems on every host.
func validatePlatforms(adapter Adapter, corpus platformCorpus) []error {
	inventory, problems := platformInventory(adapter)
	problems = append(problems, corpus.errors...)
	tagged := map[string]bool{}
	for _, scenario := range corpus.scenarios {
		level, system, reason, found := scenario.boundPlatform()
		problems = append(problems, found...)
		if system == "" || level.Name != adapter.Name {
			continue
		}
		tagged[scenario.name] = true
		if err := requireListed(inventory, PlatformBinding{Scenario: scenario.name, Platform: system, Reason: reason}); err != nil {
			problems = append(problems, err)
		}
	}
	for name := range inventory {
		if !tagged[name] {
			problems = append(problems, fmt.Errorf("platform binding %q: no scenario carries its tag", name))
		}
	}
	return problems
}

// platformInventory indexes one adapter's reviewed rows by scenario, and names the defects of the inventory itself.
func platformInventory(adapter Adapter) (map[string]PlatformBinding, []error) {
	var problems []error
	rows := PlatformBindings[adapter.Name]
	if adapter.PlatformTagPrefix == "" && len(rows) > 0 {
		problems = append(problems, fmt.Errorf("%s adapter does not permit platform bindings", adapter.Name))
	}
	inventory := make(map[string]PlatformBinding, len(rows))
	for _, row := range rows {
		if _, duplicate := inventory[row.Scenario]; duplicate {
			problems = append(problems, fmt.Errorf("platform binding %q is duplicated", row.Scenario))
		}
		inventory[row.Scenario] = row
	}

	return inventory, problems
}

// requireListed holds what the corpus says of one bound scenario to its inventory row.
func requireListed(inventory map[string]PlatformBinding, found PlatformBinding) error {
	row, listed := inventory[found.Scenario]
	switch {
	case !listed:
		return fmt.Errorf("scenario %q is not in the platform inventory", found.Scenario)
	case row.Platform != found.Platform:
		return fmt.Errorf("scenario %q is tagged for %s but the inventory names %s", found.Scenario, found.Platform, row.Platform)
	case row.Reason != found.Reason:
		return fmt.Errorf("scenario %q platform reason differs between its comment and the inventory", found.Scenario)
	}

	return nil
}

var errUnknownSystem = errors.New("no end-to-end leg runs this system")

// elsewhereTags are the platform tags that name a system other than goos. An adapter that binds platforms refuses a
// system that no leg runs, so an unknown one fails instead of running nothing.
func elsewhereTags(adapter Adapter, goos string) ([]string, error) {
	if adapter.PlatformTagPrefix == "" {
		return nil, nil
	}
	if !slices.Contains(platforms(), goos) {
		return nil, fmt.Errorf("%w: %s adapter on %q", errUnknownSystem, adapter.Name, goos)
	}
	var tags []string
	for _, system := range platforms() {
		if system != goos {
			tags = append(tags, adapter.PlatformTagPrefix+system)
		}
	}
	return tags, nil
}

// selectScenarios splits the scenarios an adapter does not exempt into those the host system runs and those bound to
// another system.
func selectScenarios(adapter Adapter, goos string, scenarios []Scenario) ([]Scenario, []Scenario, error) {
	other, err := elsewhereTags(adapter, goos)
	if err != nil {
		return nil, nil, err
	}
	var run, elsewhere []Scenario
	for _, scenario := range scenarios {
		switch {
		case slices.Contains(scenario.Tags, adapter.ExemptionTag):
		case slices.ContainsFunc(scenario.Tags, func(tag string) bool { return slices.Contains(other, tag) }):
			elsewhere = append(elsewhere, scenario)
		default:
			run = append(run, scenario)
		}
	}
	return run, elsewhere, nil
}

// requireExecuted holds a run to its selection: every selected scenario ran, each outline row counted, and nothing else.
func requireExecuted(expected, executed []Scenario) error {
	balance := map[string]int{}
	for _, scenario := range expected {
		balance[scenario.URI+": "+scenario.Name]++
	}
	for _, scenario := range executed {
		balance[scenario.URI+": "+scenario.Name]--
	}
	var problems []error
	for name, missing := range balance {
		if missing != 0 {
			problems = append(problems, fmt.Errorf("scenario %q: selected runs minus executed runs is %d", name, missing))
		}
	}
	return combineErrors(problems)
}

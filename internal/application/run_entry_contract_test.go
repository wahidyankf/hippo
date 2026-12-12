package application_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/domain/coordination"
	"github.com/wahidyankf/hippo/internal/domain/evidence"
	"github.com/wahidyankf/hippo/internal/identity"
	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/internal/status"
)

type runEntryContractFixture struct {
	*runContractFixture

	configuration                                                             application.Configuration
	absoluteError, loadError, identityError, historyError, entrySnapshotError error
	root                                                                      string
	present                                                                   bool
	legacy                                                                    int
	environment                                                               map[string]string
	identityCalls                                                             int
}

func newRunEntryContractFixture() *runEntryContractFixture {
	return &runEntryContractFixture{runContractFixture: newRunContractFixture(), root: "evidence", configuration: application.Configuration{Catalog: policy.BuiltinCatalog(), Coordination: coordination.Configuration{SchemaVersion: 1, Mode: "exclusive", MaxCPU: 8, MaxMemoryBytes: 16 * policy.GiB, BaseActiveOwners: 1, MaxActiveOwners: 2}, Hash: "hash"}}
}

func (fixture *runEntryContractFixture) AbsolutePath(path string) (string, error) {
	fixture.record("absolute")
	return "/absolute/" + path, fixture.absoluteError
}

func (fixture *runEntryContractFixture) StateRoot(environment map[string]string) string {
	fixture.record("root")
	fixture.environment = environment
	return fixture.root
}

func (fixture *runEntryContractFixture) Load(string, map[string]string) (application.Configuration, error) {
	fixture.record("load")
	return fixture.configuration, fixture.loadError
}

func (fixture *runEntryContractFixture) IdentityPresent(map[string]string, string) bool {
	fixture.record("identity-present")
	return fixture.present
}

func (fixture *runEntryContractFixture) Identity(_ map[string]string, _, source string, _ []string) (identity.Value, string, error) {
	fixture.record("resolve-identity")
	fixture.identityCalls++
	return identity.Value{SchemaVersion: identity.SchemaVersion, Source: source, Tags: map[string]string{"role": "test"}}, "private/identity.json", fixture.identityError
}

func (fixture *runEntryContractFixture) DisplayPath(string, string) string {
	return "safe-identity.json"
}

func (fixture *runEntryContractFixture) History(string, evidence.Query) ([]evidence.Summary, error) {
	fixture.record("history")
	return nil, fixture.historyError
}

func (fixture *runEntryContractFixture) Snapshot(context.Context, string, string) (coordination.ReservationTotals, error) {
	fixture.record("entry-snapshot")
	return coordination.ReservationTotals{LegacyEntries: fixture.legacy}, fixture.entrySnapshotError
}

func (fixture *runEntryContractFixture) entry() application.RunEntryServices {
	return application.RunEntryServices{Configuration: fixture, Observation: application.ObservationServices{Runtime: fixture, Evidence: fixture}, Run: fixture.services(), Collector: fixture, Environment: []string{"ROOT=first", "MALFORMED", "ROOT=last", "JOBS=1"}, Now: fixture.Now, Stderr: &fixture.stderr, PortLeaseRoot: "ports"}
}

func runEntryContractRequest() application.RunRequest {
	return application.RunRequest{Command: []string{"payload", "arg"}, Class: policy.TaskEphemeral, Source: "hippo", ConcurrencyEnvironment: []string{"JOBS"}}
}

func TestRunEntryContractPreparesExactlyOneWorkload(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"exclusive-unlabeled", "exclusive-identity-present", "exclusive-tags", "schema2-explicit", "schema2-tier", "schema3-tier"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			fixture := newRunEntryContractFixture()
			request := runEntryContractRequest()
			request.WorkingDir = "work"
			setupRunEntryContractSuccess(fixture, &request, mode)
			code, err := fixture.entry().Execute(context.Background(), request)
			assertRunEntryContractSuccess(t, fixture, request, mode, code, err)
		})
	}
}

func setupRunEntryContractSuccess(fixture *runEntryContractFixture, request *application.RunRequest, mode string) {
	switch mode {
	case "exclusive-unlabeled":
		request.Source = ""
	case "exclusive-identity-present":
		request.Source = ""
		fixture.present = true
	case "exclusive-tags":
		request.Source = ""
		request.Tags = []string{"role=test"}
	case "schema2-explicit":
		fixture.configuration.Coordination.SchemaVersion = 2
		fixture.configuration.Coordination.Mode = "reservation"
		request.ReserveCPU = 2
		request.ReserveMemoryMiB = 512
		request.WaitForAdmission = 3 * time.Second
	case "schema2-tier":
		fixture.configuration.Coordination.SchemaVersion = 2
		fixture.configuration.Coordination.Mode = "reservation"
		request.ResourceTier = "standard"
	case "schema3-tier":
		fixture.configuration.Coordination.SchemaVersion = 3
		fixture.configuration.Coordination.Mode = "reservation"
		request.ResourceTier = "standard"
	}
}

func assertRunEntryContractSuccess(t *testing.T, fixture *runEntryContractFixture, request application.RunRequest, mode string, code int, err error) {
	t.Helper()
	if assertRunEntryContractSuccessMismatch1(fixture, code, err) || assertRunEntryContractSuccessMismatch2(fixture) {
		t.Fatalf("result=%d %v config=%+v trace=%v env=%v", code, err, fixture.config, fixture.trace, fixture.environment)
	}
	assertRunEntryContractSuccessStep1(t, fixture, mode)
	assertRunEntryContractSuccessChecks(t, request, fixture, mode)
}

// assertRunEntryContractSuccessMismatch1 reports whether one part of a assertRunEntryContractSuccess check fails.
func assertRunEntryContractSuccessMismatch1(fixture *runEntryContractFixture, code int, err error) bool {
	return code != 0 ||
		err != nil ||
		fixture.starts != 1 ||
		fixture.finalizations != 1 ||
		fixture.config.Command != "payload" ||
		!reflect.DeepEqual(fixture.config.Arguments, []string{"arg"})
}

// assertRunEntryContractSuccessMismatch2 reports whether one part of a assertRunEntryContractSuccess check fails.
func assertRunEntryContractSuccessMismatch2(fixture *runEntryContractFixture) bool {
	return fixture.config.WorkingDirectory != "/absolute/work" ||
		fixture.config.PortLeaseRoot != "ports" ||
		fixture.config.ConfigHash != "hash" ||
		fixture.environment["ROOT"] != "last" ||
		len(fixture.environment) != 2
}

// assertRunEntryContractSuccessChecks is the checks assertRunEntryContractSuccess makes.
func assertRunEntryContractSuccessChecks(t *testing.T, request application.RunRequest, fixture *runEntryContractFixture, mode string) {
	t.Helper()

	if request.WaitForAdmission > 0 && fixture.config.Policy.LeaseWait != request.WaitForAdmission {
		t.Fatalf("wait=%s want=%s", fixture.config.Policy.LeaseWait, request.WaitForAdmission)
	}
	if strings.HasPrefix(mode, "schema") && (!fixture.config.ReservationPolicy.Enabled || len(fixture.config.ReservationPolicy.Tiers) == 0 || fixture.config.ReservationPlan.Requested.CPU == 0) {
		t.Fatalf("reservation configuration=%+v plan=%+v", fixture.config.ReservationPolicy, fixture.config.ReservationPlan)
	}
}

// assertRunEntryContractSuccessStep1 is one step of assertRunEntryContractSuccess.
func assertRunEntryContractSuccessStep1(t *testing.T, fixture *runEntryContractFixture, mode string) {
	t.Helper()

	assertRunTraceOrder(t, fixture.trace, "absolute", "root", "load", "identity-present", "collect", "validate", "normalize", "begin-admission", "start", "finalize", "release")
	if mode == "exclusive-unlabeled" {
		if fixture.config.ReservationMetadata.Source != "unlabeled" || fixture.identityCalls != 0 {
			t.Fatalf("unlabeled identity=%+v", fixture.config.ReservationMetadata)
		}
	} else if fixture.identityCalls != 1 {
		t.Fatalf("identity calls=%d", fixture.identityCalls)
	}
}

func TestRunEntryContractRefusesBeforeLaunch(t *testing.T) {
	t.Parallel()

	for _, stage := range []string{"absolute", "root", "load", "schema1-wait", "schema3-wait", "tier-wait", "identity-source", "identity-file", "probe", "profile", "cleanup", "replan", "promotion", "schema3-contention", "schema3-protocol", "schema3-legacy", "negative-cpu", "negative-memory", "exclusive-cpu", "exclusive-memory", "memory-overflow", "schema3-tier-required", "unknown-tier", "oversized-reservation"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()

			fixture := newRunEntryContractFixture()
			request := runEntryContractRequest()
			wantCode, wantFailure, wantReason := setupRunEntryContractRefusal(fixture, &request, stage)
			code, err := fixture.entry().Execute(context.Background(), request)
			if code != wantCode || err == nil || fixture.starts != 0 || fixture.finalizations != 0 {
				t.Fatalf("result=%d %v trace=%v", code, err, fixture.trace)
			}
			runEntryContractRefusesBeforeLaunchStep1(t, wantFailure, err, wantReason, stage, fixture)
		})
	}
}

// runEntryContractRefusesBeforeLaunchStep1 is one step of TestRunEntryContractRefusesBeforeLaunch.
func runEntryContractRefusesBeforeLaunchStep1(t *testing.T, wantFailure status.Code, err error, wantReason policy.Reason, stage string, fixture *runEntryContractFixture) {
	t.Helper()

	if wantFailure != "" {
		assertRunContractFailure(t, err, wantFailure)
	}
	if wantReason != policy.ReasonNone {
		stop, ok := errors.AsType[*policy.Stop](err)
		if !ok || stop.Reason != wantReason {
			t.Fatalf("reason=%v want=%s", err, wantReason)
		}
	}
	if stage == "identity-file" && (strings.Contains(err.Error(), "private/identity") || !strings.Contains(err.Error(), "safe-identity.json")) {
		t.Fatalf("identity path disclosure=%v", err)
	}
	if strings.HasSuffix(stage, "wait") && fixture.identityCalls != 0 {
		t.Fatalf("wait conflict read identity: %v", fixture.trace)
	}
}

func setupRunEntryContractRefusal(fixture *runEntryContractFixture, request *application.RunRequest, stage string) (int, status.Code, policy.Reason) {
	switch stage {
	case "absolute", "root", "load", "identity-source", "identity-file":
		return setupRunEntryContractInputRefusal(fixture, request, stage)
	case "schema1-wait", "schema3-wait", "tier-wait":
		setupRunEntryContractWaitRefusal(fixture, request, stage)
		return 0, status.CodeArgsInvalid, policy.ReasonNone
	case "promotion", "schema3-contention", "schema3-protocol", "schema3-legacy":
		return setupRunEntryContractSchemaThreeRefusal(fixture, stage)
	case "probe", "profile", "cleanup", "replan":
		return setupRunEntryContractHostRefusal(fixture, request, stage)
	default:
		return setupRunEntryContractReservationRefusal(fixture, request, stage)
	}
}

// setupRunEntryContractInputRefusal makes the request, the root, the configuration, or the identity unusable.
func setupRunEntryContractInputRefusal(fixture *runEntryContractFixture, request *application.RunRequest, stage string) (int, status.Code, policy.Reason) {
	switch stage {
	case "absolute":
		request.WorkingDir = "work"
		fixture.absoluteError = errRunContract
		return 1, "", policy.ReasonNone
	case "root":
		fixture.root = ""
		return 1, "", policy.ReasonNone
	case "load":
		fixture.loadError = errRunContract
		return 0, status.CodeConfigUnreadable, policy.ReasonNone
	case "identity-source":
		fixture.identityError = identity.ErrSourceRequired
		return 0, status.CodeArgsInvalid, policy.ReasonNone
	default: // identity-file
		fixture.identityError = errRunContract
		return 0, status.CodeIdentityInvalid, policy.ReasonNone
	}
}

// setupRunEntryContractWaitRefusal asks for an admission wait the configured schema does not allow.
func setupRunEntryContractWaitRefusal(fixture *runEntryContractFixture, request *application.RunRequest, stage string) {
	request.WaitForAdmission = time.Second
	switch stage {
	case "schema3-wait":
		fixture.configuration.Coordination.SchemaVersion = 3
	case "tier-wait":
		fixture.configuration.Coordination.SchemaVersion = 2
		request.ResourceTier = "standard"
	}
}

// setupRunEntryContractSchemaThreeRefusal makes schema-three coordination refuse the run before launch.
func setupRunEntryContractSchemaThreeRefusal(fixture *runEntryContractFixture, stage string) (int, status.Code, policy.Reason) {
	fixture.configuration.Coordination.SchemaVersion = 3
	switch stage {
	case "promotion":
		fixture.historyError = errRunContract
		return 1, "", policy.ReasonNone
	case "schema3-contention":
		fixture.entrySnapshotError = coordination.ErrCoordinationDeferred
		return 1, "", policy.ReasonNone
	case "schema3-protocol":
		fixture.entrySnapshotError = coordination.ErrCoordinationProtocolMismatch
		return 0, "", policy.ReasonProtocolMismatch
	default: // schema3-legacy
		fixture.legacy = 1
		return 0, "", policy.ReasonProtocolMismatch
	}
}

// setupRunEntryContractHostRefusal makes the host probe or the profile resolution refuse the run.
func setupRunEntryContractHostRefusal(fixture *runEntryContractFixture, request *application.RunRequest, stage string) (int, status.Code, policy.Reason) {
	switch stage {
	case "probe":
		fixture.collectErrorAt = 1
		fixture.collectError = errRunContract
		return 1, "", policy.ReasonNone
	case "profile":
		request.RequestedProfile = "unknown"
		return 0, "", policy.ReasonReplanRequired
	case "cleanup":
		fixture.collectHook = func(_ int, _ context.Context, reading *policy.Reading) { reading.Sample.DiskFreeBytes = new(int64(1)) }
		return 0, "", policy.ReasonStorageBlocked
	default: // replan
		request.Class = policy.TaskTransactional
		fixture.collectHook = func(_ int, _ context.Context, reading *policy.Reading) {
			reading.Sample.AvailableMemoryBytes = new(int64(1))
		}
		return 0, "", policy.ReasonReplanRequired
	}
}

func setupRunEntryContractReservationRefusal(fixture *runEntryContractFixture, request *application.RunRequest, stage string) (int, status.Code, policy.Reason) {
	switch stage {
	case "negative-cpu":
		request.ReserveCPU = -1
	case "negative-memory":
		request.ReserveMemoryMiB = -1
	case "exclusive-cpu":
		request.ReserveCPU = 1
	case "exclusive-memory":
		request.ReserveMemoryMiB = 1
	case "memory-overflow":
		fixture.configuration.Coordination.Mode = "reservation"
		request.ReserveMemoryMiB = math.MaxInt64
	case "schema3-tier-required":
		fixture.configuration.Coordination.Mode = "reservation"
		fixture.configuration.Coordination.SchemaVersion = 3
	case "unknown-tier":
		fixture.configuration.Coordination.Mode = "reservation"
		request.ResourceTier = "unknown"
		return 0, "", policy.ReasonReplanRequired
	case "oversized-reservation":
		fixture.configuration.Coordination.Mode = "reservation"
		request.ReserveCPU = 100
		return 0, "", policy.ReasonReplanRequired
	}
	return 0, status.CodeArgsInvalid, policy.ReasonNone
}

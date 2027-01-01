package support

import (
	"errors"
	"fmt"

	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/tests/contract"
)

// darwinPlatform is the platform whose host probes a caller replaces
// through PATH.
const darwinPlatform = "darwin"

// linuxPlatform is the platform whose kernel evidence a test build of HIPPO
// reads from a fixed root.
const linuxPlatform = "linux"

// linuxEvidenceRootEnvironment is the variable a test build of HIPPO, and
// only a test build, reads its Linux kernel evidence root from.
const linuxEvidenceRootEnvironment = "HIPPO_TEST_LINUX_EVIDENCE_ROOT"

// The quiet Linux host's memory: ample for every profile, with no pressure.
const (
	quietLinuxTotalBytes     = 16 * policy.GiB
	quietLinuxAvailableBytes = 12 * policy.GiB
)

// quietLinuxEvidence answers the Linux collector's static reads, relative to
// the evidence root, as an idle host with ample memory, idle swap, and no
// memory pressure. /proc/stat is served by serveIdleCPU instead, because an
// idle CPU is a delta between two reads.
var quietLinuxEvidence = map[string]string{ //nolint:gochecknoglobals // A fixed table that the steps only read.
	"proc/meminfo": fmt.Sprintf("MemTotal: %d kB\nMemAvailable: %d kB\nSwapTotal: 1048576 kB\nSwapFree: 1048576 kB\n",
		quietLinuxTotalBytes/1024, quietLinuxAvailableBytes/1024),
	"proc/self/cgroup":     "0::/\n",
	"proc/pressure/memory": "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
	"proc/vmstat":          "pswpin 0\npswpout 0\n",
}

// quietHostProbes answer HIPPO's macOS host probes as an idle host with ample
// memory and no swap or compressor activity. The darwin collector runs each of
// them by name through PATH, so a caller that places these first on PATH
// decides the host evidence a compiled run samples. Any query the collector
// does not make passes through to the real tool.
var quietHostProbes = quietProbes() //nolint:gochecknoglobals // A fixed table that the steps only read.

// quietHostEnvironment returns environment with quiet host probes first on
// PATH, for a compiled run whose subject is not host admission. HIPPO defers
// a run until consecutive samples look safe, so a scenario that samples the
// runner's live load can fail for the runner's reasons: a busy macOS runner
// deferred both the terminal and the schema-five summary scenarios. With the
// evidence fixed, admission is decided by the scenario's own inputs.
//
// On Linux the collector reads kernel files, which a caller cannot shadow
// through PATH, so a test build instead reads them beneath the evidence root
// this publishes. Other platforms keep the environment unchanged.
func (driver *Driver) quietHostEnvironment(environment []string) ([]string, error) {
	return driver.describedEnvironment(describedHost{}, environment)
}

// QuietHostEnvironment returns environment with fixed idle host evidence for a
// compiled run of a build stamped by StampedBuildLinkerFlags, and the release
// that removes what it published. A test whose subject must be admitted or
// deferred by its own inputs uses it, so the runner's CPU load, which parallel
// test packages raise on a small runner, cannot decide admission.
func QuietHostEnvironment(environment []string) ([]string, func(), error) {
	var driver Driver
	prepared, err := driver.quietHostEnvironment(environment)
	if err != nil {
		driver.Close()

		return nil, func() {}, err
	}

	return prepared, driver.Close, nil
}

// PrepareNativeAnnotationEnvironment reuses this native driver's owned quiet host fixture.
// Annotation subjects retain actual CLI/runtime ownership and process behavior.
func (driver *Driver) PrepareNativeAnnotationEnvironment(environment []string) ([]string, error) {
	if driver.mode == contract.Unit {
		return nil, errors.New("native annotation environment cannot replace Unit")
	}
	return driver.quietHostEnvironment(environment)
}

// serveIdleCPU publishes path as a FIFO that answers each read with CPU
// counters in which only idle time has advanced, so every sample after the
// first reports an idle CPU: the counters advance once per read, however slowly
// the host schedules either side, so no rewrite interval can leave two samples
// reading the same counters.
func serveIdleCPU(path string) (func(), error) {
	idle := uint64(900)

	return serveFIFO(path, func() string {
		idle += 100

		return fmt.Sprintf("cpu  0 0 0 %d 0 0 0 0 0 0\n", idle)
	})
}

package support

import (
	"fmt"
	"strconv"
	"time"

	"github.com/wahidyankf/hippo/internal/policy"
	"github.com/wahidyankf/hippo/tests/contract"
)

// coordinationKeyScenario is the scenario's optional schema-3 swap warning key: the
// swap in use, in MiB, above which the host is a warning. Zero is the absent setting.
type coordinationKeyScenario struct {
	swapUsedWarningMiB int64
}

// coordinationKeyBindings are the steps for the swap-in-use warning key: the
// setting, the swap a guarded child meets, and the lasting warning it observes.
func (driver *Driver) coordinationKeyBindings() []contract.StepBinding {
	return []contract.StepBinding{
		step(`^coordination\.swapUsedWarningMiB is (\d+|absent)$`, driver.setSwapUsedWarningMiB),
		step(`^swap in use is (\d+ MiB)$`, driver.swapInUse),
		step(`^an admitted ephemeral child encounters lasting memory-swap warning$`, driver.lastingSwapWarningChild),
	}
}

// setSwapUsedWarningMiB records coordination.swapUsedWarningMiB, or its absence.
func (driver *Driver) setSwapUsedWarningMiB(value string) error {
	if value == "absent" {
		driver.keys.swapUsedWarningMiB = 0

		return nil
	}
	mib, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return err
	}
	if mib < 1 {
		return fmt.Errorf("swapUsedWarningMiB %d must be positive", mib)
	}
	driver.keys.swapUsedWarningMiB = mib

	return nil
}

// swapInUse puts the named amount of swap in use on the current sample, with
// the free swap it already holds, so the total is the used and free amounts together.
func (driver *Driver) swapInUse(text string) error {
	sample, err := driver.currentSwapSample()
	if err != nil {
		return err
	}
	used, err := parseSwapBytes(text)
	if err != nil {
		return err
	}
	var free int64
	if sample.SwapFreeBytes != nil {
		free = *sample.SwapFreeBytes
	}
	sample.SwapUsedBytes = new(used)
	sample.SwapTotalBytes = new(used + free)
	sample.SwapState = "active"

	return nil
}

// lastingSwapWarningChild admits an ephemeral child on healthy evidence. The last
// reading is the one the following swap step puts swap in use on, and the
// sequence collector repeats it, so the swap level holds past the grace.
func (driver *Driver) lastingSwapWarningChild() error {
	base := time.Now()

	return driver.prepareGuardedExecution([]policy.Sample{
		healthySample(base),
		healthySample(base.Add(time.Millisecond)),
		healthySample(base.Add(2 * time.Millisecond)),
		healthySample(base.Add(3 * time.Millisecond)),
	})
}

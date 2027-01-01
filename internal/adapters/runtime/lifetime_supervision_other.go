//go:build !linux

package runtime

import (
	"os"
	"time"
)

// launcherSupervisesDescendants is false: only Linux offers the subreaper and proc tree descendant supervision needs.
const launcherSupervisesDescendants = false

// productionSupervision keeps the launcher's behaviour on other platforms: only the payload group is supervised.
func productionSupervision() launcherSupervision {
	return launcherSupervision{now: time.Now, sleep: time.Sleep, warn: os.Stderr}
}

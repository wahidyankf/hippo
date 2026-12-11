package hostprobe_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/tests/support/hostprobe"
)

// This exact entry emits only collector output. Ordinary unmarked tests do
// nothing; marked success exits naturally without testing progress on stdout.
//
//nolint:paralleltest // The test is a child-process entry point that ends its own process.
func TestBDDPublicTUIHostProbeHelper(_ *testing.T) {
	if os.Getenv(hostprobe.HelperEnvironment) != "1" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := hostprobe.Run(ctx)
	cancel()
	if err != nil {
		diagnostic := err.Error()
		if len(diagnostic) > 4096 {
			diagnostic = diagnostic[:4096]
		}
		fmt.Fprintln(os.Stderr, diagnostic) //nolint:errcheck // A helper writes to its own stdio; a lost write shows up as missing output in the parent test.
		os.Exit(1)
	}
	os.Exit(0)
}

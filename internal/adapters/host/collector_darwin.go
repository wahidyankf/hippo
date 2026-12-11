//go:build darwin

package host

import (
	"context"
	"fmt"
	"os/exec"

	"golang.org/x/sys/unix"
)

func command(ctx context.Context, name string, arguments ...string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, name, arguments...).Output() //nolint:gosec // Callers pass fixed system tool names; argv goes directly to the tool, with no shell.
	if err != nil {
		return output, fmt.Errorf("%w", err)
	}

	return output, nil
}

// collect gathers one macOS reading from the operating system's sysctl and the supervised probes.
func (collector SystemCollector) collect(ctx context.Context, previous CPUState, diskPath string) (Reading, error) {
	return collector.collectDarwin(ctx, previous, diskPath, darwinCalls{Physical: unix.SysctlUint64, Command: command})
}

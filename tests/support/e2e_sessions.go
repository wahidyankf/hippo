package support

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wahidyankf/hippo/internal/status"
)

const taskClassService = "service"

// Session scenarios hold real exclusive-mode guards and act as their peers and their descendants.

// holdExclusive holds one schema-one guard of class and remembers it under name. Its child publishes the session
// token it was given.
func (driver *Driver) holdExclusive(name, class, script string, environment []string) (string, error) {
	directory, err := driver.temporaryRoot()
	if err != nil {
		return "", err
	}
	tokenPath := filepath.Join(directory, "session")
	run, err := driver.holdCompiled(heldRequest{
		root: driver.leaseRoot, config: boundarySchemaOne, options: []string{taskClassFlag, class},
		script:      `printf '%s' "$HIPPO_SESSION" > "$SESSION_TOKEN"; ` + script,
		environment: append(environment, "SESSION_TOKEN="+tokenPath),
	})
	if err != nil {
		return "", err
	}
	driver.keepRun(name, run)
	data, err := os.ReadFile(tokenPath)

	return string(data), err
}

// holdCompiledLease holds a session of class in a fresh root.
func (driver *Driver) holdCompiledLease(class string) error {
	if err := driver.emptyCoordinationRoot(); err != nil {
		return err
	}
	_, err := driver.holdExclusive(class, class, "", nil)

	return err
}

func (driver *Driver) requestCompiledHeavy() error {
	outcome, err := driver.admitCompiled(driver.leaseRoot, boundarySchemaOne)
	driver.compiled.outcome = outcome

	return err
}

func (driver *Driver) requireCompiledHeavyAcquired() error {
	if driver.compiled.outcome.exitCode != 0 || !driver.compiled.outcome.childStarted {
		return fmt.Errorf("heavy work was not admitted: exit=%d stderr=%q", driver.compiled.outcome.exitCode, driver.compiled.outcome.stderr)
	}

	return driver.compiled.runs[taskClassService].release()
}

// nestedSessionScript runs a guard inside the guard and publishes the session the nested child was given.
const nestedSessionScript = `"$HIPPO_BIN" run --disk-path . -- /bin/sh -c 'printf "%s" "$HIPPO_SESSION"' > "$NESTED_SESSION"; `

// holdCompiledServices holds two services whose children each run a nested guard.
func (driver *Driver) holdCompiledServices() error {
	if err := driver.emptyCoordinationRoot(); err != nil {
		return err
	}
	driver.inheritedSessions = true
	for index := range 2 {
		port, err := freePort()
		if err != nil {
			return err
		}
		number := strconv.Itoa(port)
		directory, err := driver.temporaryRoot()
		if err != nil {
			return err
		}
		nested := filepath.Join(directory, "nested")
		tokenPath := filepath.Join(directory, "session")
		_, err = driver.holdCompiled(heldRequest{
			root: driver.leaseRoot, config: boundarySchemaOne,
			options: []string{
				taskClassFlag, taskClassService, leasePortFlagName, number, leaseMinimumFlagName, number,
				leaseMaximumFlagName, number, leaseOwnerFlagName, fixtureOwner + strconv.Itoa(index),
			},
			script:      `printf '%s' "$HIPPO_SESSION" > "$SESSION_TOKEN"; ` + nestedSessionScript,
			environment: []string{"TMPDIR=" + directory, "SESSION_TOKEN=" + tokenPath, "NESTED_SESSION=" + nested},
		})
		if err != nil {
			return err
		}
		token, err := os.ReadFile(tokenPath)
		if err != nil || len(token) == 0 {
			return fmt.Errorf("service session token: %q: %w", token, err)
		}
		inherited, err := os.ReadFile(nested)
		if err != nil {
			return err
		}
		driver.inheritedSessions = driver.inheritedSessions && bytes.Equal(token, inherited)
	}

	return nil
}

func (driver *Driver) requireCompiledServicesInherited() error {
	if !driver.inheritedSessions {
		return errors.New("concurrent service sessions were not independently inheritable")
	}

	return nil
}

// holdCompiledInheritable holds the exclusive lane whose token a later guard inherits.
func (driver *Driver) holdCompiledInheritable() error {
	if err := driver.emptyCoordinationRoot(); err != nil {
		return err
	}
	token, err := driver.holdExclusive(taskClassEphemeral, taskClassEphemeral, "", nil)
	driver.output = token

	return err
}

// runCompiledInherited runs a child under the held token.
func (driver *Driver) runCompiledInherited() error {
	token := driver.output
	directory, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	seen := filepath.Join(directory, "session")
	arguments, err := driver.runArguments(boundarySchemaOne, `printf '%s' "$HIPPO_SESSION" > "$SESSION_TOKEN"`)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), compiledRunWait)
	defer cancel()
	command, err := driver.compiledCommand(
		ctx, driver.leaseRoot, []string{"SESSION_TOKEN=" + seen, "HIPPO_SESSION=" + token}, arguments...,
	)
	if err != nil {
		return err
	}
	if output, runError := command.CombinedOutput(); runError != nil {
		driver.errorOutput = string(output)
	}
	given, err := os.ReadFile(seen)
	driver.exitCode, driver.inheritedSessions = command.ProcessState.ExitCode(), string(given) == token

	return err
}

// requireCompiledPreserved requires the inherited run to have passed, and the owner still to hold the lane.
func (driver *Driver) requireCompiledPreserved() error {
	if driver.exitCode != 0 || !driver.inheritedSessions {
		return fmt.Errorf("exit=%d inherited-session=%t", driver.exitCode, driver.inheritedSessions)
	}
	held, err := os.ReadFile(filepath.Join(driver.leaseRoot, "heavy.lock", "owner.json"))
	if err != nil || !bytes.Contains(held, []byte(driver.output)) {
		return fmt.Errorf("the inherited session is no longer owned: %q: %w", held, err)
	}

	return driver.compiled.runs[taskClassEphemeral].release()
}

// compiledHeldPort holds a leased service port and asks for it again.
func (driver *Driver) compiledHeldPort(root string) error {
	port, err := freePort()
	if err != nil {
		return err
	}
	leases, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	number := strconv.Itoa(port)
	options := append([]string{taskClassFlag, taskClassService}, leaseOptions(number, fixtureOwner)...)
	owner, err := driver.holdCompiled(heldRequest{root: root, environment: []string{"TMPDIR=" + leases}, options: options})
	if err != nil {
		return err
	}
	arguments, err := driver.runArguments("", "exit 0", options...)
	if err != nil {
		return err
	}
	result, err := driver.runCompiled(root, []string{"TMPDIR=" + leases}, arguments...)
	if err != nil {
		return err
	}
	if result.exitCode != status.LimitShed || !strings.Contains(result.stderr, string(status.CodeLimitCapacityDeferred)) {
		return fmt.Errorf("contender exit=%d stderr=%q", result.exitCode, result.stderr)
	}

	return owner.release()
}

// compiledBusyStatus asks for status while a peer holds the coordination lock for a bounded window.
func (driver *Driver) compiledBusyStatus(root string) error {
	lock, err := holdCoordinationMutation(root)
	if err != nil {
		return err
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		released <- releaseHeldCoordination(lock)
	}()
	totals, err := driver.compiledTotals(root)
	if err = errors.Join(err, <-released); err != nil {
		return err
	}
	if totals.SchemaVersion != 5 {
		return fmt.Errorf("status reported no coordination totals: %+v", totals)
	}

	return nil
}

// resolveCompiledStateRoot runs a guard with HIPPO_ROOT unset and a home of its own, and looks for where it wrote.
func (driver *Driver) resolveCompiledStateRoot() error {
	home, err := driver.temporaryRoot()
	if err != nil {
		return err
	}
	_, named := driver.addCLI.stateEnvironment[stateHomeVariable]
	state := filepath.Join(home, "state")
	arguments, err := driver.runArguments("", "exit 0")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), compiledRunWait)
	defer cancel()
	command, err := driver.compiledCommand(ctx, "", []string{"HOME=" + home}, arguments...)
	if err != nil {
		return err
	}
	command.Env = withoutNames(command.Env, []string{hippoRootEnvironment, stateHomeVariable})
	if named {
		command.Env = append(command.Env, stateHomeVariable+"="+state)
	}
	if output, runError := command.CombinedOutput(); runError != nil {
		return fmt.Errorf("guard with the default root: %w: %s", runError, output)
	}
	want := filepath.Join(home, ".local", "state", "hippo")
	switch {
	case runtime.GOOS == darwinPlatform:
		want = filepath.Join(home, "Library", "Application Support", "hippo")
	case named:
		want = filepath.Join(state, "hippo")
	}
	summaries, err := runSummaries(want)
	driver.addCLI.stateRoot, driver.exitCode = want, len(summaries)

	return err
}

func (driver *Driver) requireCompiledStateRoot() error {
	if driver.exitCode != 1 {
		return fmt.Errorf("the run wrote %d lifetime summaries under %q, want 1", driver.exitCode, driver.addCLI.stateRoot)
	}

	return nil
}

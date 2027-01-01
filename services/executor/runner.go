package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
)

// The runner seam. Launcher is the only place in this service that starts
// anything; SystemdLauncher is its production form — a transient systemd-run
// invocation carrying the full confinement set. If the invocation cannot be
// made, the action does not run: fail closed, always.

// Launcher turns one LaunchSpec into a confined run.
type Launcher interface {
	Launch(spec LaunchSpec) (output string, exit int, err error)
}

// Resolver turns an approved domain or host into the addresses the sandbox
// may talk to. The production resolver asks the system's local resolver
// (Ubuntu's stub at 127.0.0.53 — loopback, the only network the executor's
// own unit permits); the tests inject a fake so nothing dials.
type Resolver func(name string) []string

// ExecutorService holds the executor's seams.
type ExecutorService struct {
	launcher Launcher
	resolver Resolver
	marks    *MarkRegistry

	launches int         // test visibility: how many confinements happened
	lastSpec *LaunchSpec // test visibility: the last spec that launched
}

// newExecutorService wires the production seams.
func newExecutorService() *ExecutorService {
	return &ExecutorService{
		launcher: SystemdLauncher{},
		resolver: systemResolver,
		marks:    NewMarkRegistry(),
	}
}

// Execute runs one approved action through the confinement. It returns the
// result; it never runs anything the action service did not approve.
func (s *ExecutorService) Execute(request ExecutorRequest) ExecutorResult {
	spec, result := buildLaunchSpec(request, s.resolveAddresses(request))
	if result != nil {
		return *result
	}

	// Programs the AI writes are marked, so a later run — by the user, at
	// the desktop's request — goes back through this confinement.
	s.marks.Note(request)

	s.launches++
	s.lastSpec = spec
	output, exit, err := s.launcher.Launch(*spec)
	if err != nil {
		// Fail closed: the scope could not be created, so nothing ran.
		return ExecutorResult{
			Schema: SchemaVersion, Request: request.Request, Status: StatusFailed,
			Code: "scope_unavailable", Exit: -1,
			Message: "the action does not run when the scope cannot be created",
		}
	}
	return ExecutorResult{
		Schema: SchemaVersion, Request: request.Request, Status: StatusDone,
		Exit: exit, Output: output, Undo: request.Undo,
	}
}

// resolveAddresses widens the sandbox network only for network-approved
// actions; the resolution happens here, before the sandbox exists, over the
// loopback resolver the executor's own unit permits.
func (s *ExecutorService) resolveAddresses(request ExecutorRequest) []string {
	switch request.Permission {
	case "website":
		if request.Domain != "" {
			return s.resolver(request.Domain)
		}
	case "remote":
		if request.Host != "" {
			return s.resolver(request.Host)
		}
	}
	return nil
}

// systemResolver resolves through the system's configured resolver.
func systemResolver(name string) []string {
	addresses, err := net.LookupHost(name)
	if err != nil {
		return nil
	}
	return addresses
}

// systemdRunArgs maps a LaunchSpec to the systemd-run invocation. The
// property set rides as --property= lines so the transient unit carries the
// whole confinement, whatever systemd's defaults are this release.
func systemdRunArgs(spec LaunchSpec) []string {
	args := []string{"systemd-run", "--collect", "--unit=" + spec.UnitName, "--uid=" + itoa(spec.UID)}
	for _, property := range spec.Properties {
		args = append(args, "--property="+property)
	}
	switch {
	case spec.Timer:
		args = append(args, "--on-active="+spec.TimerArg)
	case spec.NoWait:
		args = append(args, "--no-block")
	default:
		args = append(args, "--pipe", "--wait")
	}
	return append(args, spec.Command...)
}

// outputCap bounds what a run's output may carry back.
const outputCap = 64 * 1024

// SystemdLauncher runs the launch through systemd-run and reports what
// happened inside the scope.
type SystemdLauncher struct{}

// Launch executes one confined run. A nonzero exit is a completed run (the
// command ran and failed); only an invocation that never became a scope is
// an error — and that fails the action closed.
func (SystemdLauncher) Launch(spec LaunchSpec) (string, int, error) {
	args := systemdRunArgs(spec)
	command := exec.Command(args[0], args[1:]...)
	command.Env = append(os.Environ(), spec.Env...)
	output, err := command.CombinedOutput()
	if err != nil {
		var exitError *exec.ExitError
		if asExit(err, &exitError) {
			return string(truncateOutput(output)), exitError.ExitCode(), nil
		}
		return "", -1, fmt.Errorf("cannot create the confined scope: %w", err)
	}
	return string(truncateOutput(output)), 0, nil
}

// asExit reports whether err is an *exec.ExitError.
func asExit(err error, target **exec.ExitError) bool {
	exitError, ok := err.(*exec.ExitError)
	if ok {
		*target = exitError
	}
	return ok
}

// truncateOutput caps the carried-back output.
func truncateOutput(output []byte) []byte {
	if len(output) <= outputCap {
		return output
	}
	return output[:outputCap]
}

// itoa formats a small integer.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

package main

import (
	"strings"
	"testing"
)

// The runner seam: how a LaunchSpec becomes the systemd-run invocation, and
// how the service layer fail-closes when the scope cannot be created.

func TestSystemdRunArgsCarryTheWholeSandbox(t *testing.T) {
	request := approved("free")
	request.Args = map[string]string{"command": "df -h"}
	spec, _ := buildLaunchSpec(request, nil)
	args := systemdRunArgs(*spec)

	if args[0] != "systemd-run" {
		t.Fatalf("argv[0] = %q", args[0])
	}
	joined := strings.Join(args, "\n")
	for _, property := range spec.Properties {
		if !strings.Contains(joined, "--property="+property) {
			t.Errorf("the invocation lost %q", property)
		}
	}
	for _, required := range []string{
		"--pipe", "--wait", "--collect",
		"--unit=" + spec.UnitName,
		"--uid=" + itoa(spec.UID),
	} {
		if !strings.Contains(joined, required) {
			t.Errorf("the invocation lost %q", required)
		}
	}
	// The command is the tail, unmodified.
	if len(args) < 3 || args[len(args)-3] != "bash" || args[len(args)-2] != "-c" || args[len(args)-1] != "df -h" {
		t.Errorf("command tail: %v", args[len(args)-3:])
	}
}

func TestTimerAndServiceForms(t *testing.T) {
	// A scheduled job is created as a transient timer: no --pipe/--wait
	// (it runs later, confined by the same set).
	request := approved("free")
	request.Action = "schedule.create"
	request.Args = map[string]string{"command": "backup", "in": "1h"}
	spec, _ := buildLaunchSpec(request, nil)
	joined := strings.Join(systemdRunArgs(*spec), "\n")
	if !strings.Contains(joined, "--on-active=1h") {
		t.Errorf("timer invocation: %s", joined)
	}
	if strings.Contains(joined, "--pipe") || strings.Contains(joined, "--wait") {
		t.Error("a timer must not wait — the job runs later")
	}

	// A service is created and left running.
	request.Action = "service.create"
	request.Args = map[string]string{"command": "loop"}
	spec, _ = buildLaunchSpec(request, nil)
	joined = strings.Join(systemdRunArgs(*spec), "\n")
	if strings.Contains(joined, "--pipe") || strings.Contains(joined, "--wait") {
		t.Error("a service creation must not wait")
	}
	if !strings.Contains(joined, "--no-block") {
		t.Error("a service creation should not block")
	}
}

// Fail-closed: when the scope cannot be created, the action does not run —
// and the launcher is the only thing that ever ran.
func TestFailClosedWhenTheScopeCannotBeCreated(t *testing.T) {
	service := newExecutorService()
	service.launcher = failingLauncher{}
	result := service.Execute(approved("free"))
	if result.Status != StatusFailed {
		t.Fatalf("%+v", result)
	}
	if result.Code != "scope_unavailable" {
		t.Errorf("code %q", result.Code)
	}
	if service.launches != 1 {
		t.Errorf("the launcher ran %d times", service.launches)
	}
	if result.Exit != -1 {
		t.Errorf("exit %d", result.Exit)
	}
}

// An approved command "runs": the spec reaches the launcher with the full
// set, the output and exit come back, and the result is done.
func TestAnApprovedCommandRunsAndReturnsItsOutput(t *testing.T) {
	service := newExecutorService()
	service.launcher = recordingLauncher{output: "Filesystem Size\n", exit: 0}
	result := service.Execute(approved("free"))
	if result.Status != StatusDone || result.Exit != 0 || result.Output != "Filesystem Size\n" {
		t.Fatalf("%+v", result)
	}
	if service.launches != 1 {
		t.Errorf("launched %d times", service.launches)
	}
	spec := service.lastSpec
	if spec == nil || spec.Command[2] != "df -h" {
		t.Fatal("the spec never reached the launcher")
	}
	for _, property := range confinementDocProperties {
		if !containsString(spec.Properties, property) {
			t.Errorf("the launched spec lost %q", property)
		}
	}
	// A failed command is still done — it ran; the exit code says the rest.
	service.launcher = recordingLauncher{output: "boom", exit: 3}
	result = service.Execute(approved("free"))
	if result.Status != StatusDone || result.Exit != 3 {
		t.Errorf("a failed command is still done: %+v", result)
	}
}

// Bypass test: commands typed into a terminal arrive as command.run and
// route through exactly this path — no direct execution bypass exists in
// the service.
func TestCommandRunIsTheOnlyExecutionPath(t *testing.T) {
	service := newExecutorService()
	service.launcher = recordingLauncher{}
	if result := service.Execute(approved("free")); result.Status != StatusDone {
		t.Fatalf("%+v", result)
	}
	// A desktop-shaped action never reaches the launcher.
	request := approved("free")
	request.Action = "ui.click"
	request.Args = nil
	if result := service.Execute(request); result.Status != StatusRecorded {
		t.Fatalf("%+v", result)
	}
	if service.launches != 1 {
		t.Errorf("the launcher ran %d times for a recorded action", service.launches)
	}
}

// The website approval resolves to addresses at launch time; the resolver
// is a seam so the tests never dial.
func TestWebsiteResolutionReachesTheLauncher(t *testing.T) {
	service := newExecutorService()
	service.launcher = recordingLauncher{}
	service.resolver = func(domain string) []string { return []string{"93.184.216.34"} }
	request := approved("website")
	request.Domain = "example.com"
	request.Action = "net.download"
	request.Args = map[string]string{"url": "https://example.com/f.iso", "path": "/home/alex/Downloads/f.iso"}
	result := service.Execute(request)
	if result.Status != StatusDone {
		t.Fatalf("%+v", result)
	}
	if !containsString(service.lastSpec.Properties, "IPAddressAllow=localhost 93.184.216.34") {
		t.Errorf("the resolved addresses did not reach the sandbox: %v", service.lastSpec.Properties)
	}
	// A resolver that finds nothing grants nothing — fail toward less
	// network, never more.
	service.resolver = func(string) []string { return nil }
	result = service.Execute(request)
	if !containsString(service.lastSpec.Properties, "IPAddressAllow=localhost") {
		t.Error("an empty resolution widened the allow list")
	}
}

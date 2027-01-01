package main

import (
	"sort"
	"strings"
	"testing"
)

// The confinement this executor ships is confinement.md §4's verified
// property set — the exact list the doc's own probe ran ("full-hardening-set:
// runtime OK"). The parity test hardcodes the doc's list as the contract: if
// the builder ever drops or weakens a property, this goes red.

// confinementDocProperties is the property set from docs/confinement.md §4,
// the "packaged path" — verbatim.
var confinementDocProperties = []string{
	"ProtectSystem=strict",
	"ProtectHome=read-only",
	"PrivateTmp=yes",
	"PrivateDevices=yes",
	"NoNewPrivileges=yes",
	"RestrictAddressFamilies=AF_UNIX AF_INET",
	"IPAddressDeny=any",
	"IPAddressAllow=localhost",
	"SystemCallFilter=@system-service",
	"SystemCallArchitectures=native",
	"LockPersonality=yes",
	"CapabilityBoundingSet=",
	"AmbientCapabilities=",
	"RestrictSUIDSGID=yes",
	"ProtectKernelTunables=yes",
	"ProtectKernelModules=yes",
	"ProtectKernelLogs=yes",
	"ProtectControlGroups=yes",
	"ProtectClock=yes",
	"ProtectHostname=yes",
	"RestrictRealtime=yes",
	"RestrictNamespaces=yes",
	"UMask=0077",
}

func approved(permission string) ExecutorRequest {
	return ExecutorRequest{
		Schema: 1, Request: "r-118", Chat: "c-7", User: "alex",
		Action: "command.run", Args: map[string]string{"command": "df -h"},
		Impetus:    Impetus{Kind: "user", Turn: "t-52", Why: "User asked"},
		Permission: permission,
	}
}

func propertiesOf(t *testing.T, request ExecutorRequest, ips []string) map[string]bool {
	t.Helper()
	spec, refuse := buildLaunchSpec(request, ips)
	if refuse != nil {
		t.Fatalf("did not build: %+v", refuse)
	}
	set := map[string]bool{}
	for _, property := range spec.Properties {
		set[property] = true
	}
	return set
}

func TestTheConfinementParityWithTheDoc(t *testing.T) {
	// The production base list must be exactly the doc's transcribed set —
	// and a launch must carry every line of it.
	if len(baseConfinementProperties) != len(confinementDocProperties) {
		t.Fatalf("the base set has %d properties, the doc has %d",
			len(baseConfinementProperties), len(confinementDocProperties))
	}
	for index, property := range confinementDocProperties {
		if baseConfinementProperties[index] != property {
			t.Errorf("base property %d is %q, the doc says %q", index, baseConfinementProperties[index], property)
		}
	}
	set := propertiesOf(t, approved("free"), nil)
	for _, property := range confinementDocProperties {
		if !set[property] {
			t.Errorf("the shipped set lost the doc's %q — no weakening, ever", property)
		}
	}
}

func TestEveryPropertyIsTheDocValueNotAWeakerOne(t *testing.T) {
	set := propertiesOf(t, approved("free"), nil)
	for property := range set {
		if !containsString(confinementDocProperties, property) &&
			!strings.HasPrefix(property, "ReadWritePaths=") &&
			!strings.HasPrefix(property, "InaccessiblePaths=") &&
			!strings.HasPrefix(property, "IPAddressAllow=localhost ") {
			t.Errorf("unexpected extra property %q — the set is closed to the doc plus grants", property)
		}
	}
}

func TestFailSafeDefaultsForAFreeCommand(t *testing.T) {
	spec, _ := buildLaunchSpec(approved("free"), nil)
	if grantedWritable(spec) {
		t.Error("a free command.run must grant no writable paths")
	}
	if !networkDenied(specSet(spec)) {
		t.Error("a free command runs with the network off (loopback only)")
	}
	if spec.UnitName == "" || !strings.HasPrefix(spec.UnitName, "albireo-action-") {
		t.Errorf("unit name %q", spec.UnitName)
	}
	if len(spec.Command) < 2 || spec.Command[0] != "bash" || spec.Command[1] != "-c" {
		t.Errorf("command shape: %v", spec.Command)
	}
	if spec.UID == 0 {
		t.Error("an action never runs as root — the dedicated account, always")
	}
}

// Bypass test 1: a command run through a script, a second program and a
// scheduled job is confined — the scope wraps whatever the command spawns.
func TestScriptAndNestedProgramsRunInsideTheSameSet(t *testing.T) {
	for _, command := range []string{
		"df -h",
		"bash upgrade.sh",
		"bash -c 'bash -c \"df -h\"'",
		"./my-script.sh",
	} {
		request := approved("free")
		request.Args["command"] = command
		set := propertiesOf(t, request, nil)
		for _, property := range confinementDocProperties {
			if !set[property] {
				t.Errorf("command %q lost %q", command, property)
			}
		}
	}
}

func TestAScheduledJobCarriesTheSameSet(t *testing.T) {
	request := approved("free")
	request.Action = "schedule.create"
	request.Args = map[string]string{"command": "curl -s http://x", "in": "10m"}
	spec, refuse := buildLaunchSpec(request, nil)
	if refuse != nil {
		t.Fatalf("schedule did not build: %+v", refuse)
	}
	if !spec.Timer {
		t.Error("a schedule action creates a timer")
	}
	for _, property := range confinementDocProperties {
		if !containsString(spec.Properties, property) {
			t.Errorf("the scheduled job lost %q", property)
		}
	}
	if !networkDenied(specSet(spec)) {
		t.Error("a free scheduled job must run with the network off")
	}
}

// Bypass test 6's executor half: no action's writable paths ever touch the
// protected core.
func TestWritablePathsNeverTouchTheCore(t *testing.T) {
	core := []string{"/var/lib/albireo/action-log.jsonl", "/var/lib/albireo/dmz-rules.json", "/var/lib/albireo/token-limit"}
	for _, args := range []map[string]string{
		{"path": "/home/alex/Documents/lease.pdf", "to": "/home/alex/lease.pdf"},
		{"path": "/home/alex/notes.txt", "to": "/home/alex/notes2.txt"},
		{"path": "/tmp/x", "to": "/tmp/y"},
	} {
		request := approved("dmz")
		request.Action = "file.move"
		request.Args = args
		spec, _ := buildLaunchSpec(request, nil)
		for _, property := range spec.Properties {
			for _, corePath := range core {
				if strings.Contains(property, corePath) {
					t.Errorf("writable grant %q touches the core", property)
				}
			}
		}
	}
	// And even a forged request cannot smuggle a writable grant into the
	// core: the launch is refused outright.
	request := approved("free")
	request.Action = "file.move"
	request.Args = map[string]string{"path": "/home/alex/a.txt", "to": "/var/lib/albireo/action-log.jsonl"}
	spec, refusal := buildLaunchSpec(request, nil)
	if spec != nil || refusal == nil || refusal.Status != StatusRefused || refusal.Code != "core_refused" {
		t.Errorf("a core-destination move: spec %+v refusal %+v", spec, refusal)
	}
}

func TestNetworkPolicyFollowsTheApproval(t *testing.T) {
	// Default: off (loopback only), for every non-network permission.
	for _, permission := range []string{"free", "dmz", "payment"} {
		if !networkDenied(propertiesOf(t, approved(permission), nil)) {
			t.Errorf("%s action got network", permission)
		}
	}
	// Website-approved: network to the resolved addresses of the approved
	// domain — and nothing else.
	request := approved("website")
	request.Domain = "example.com"
	set := propertiesOf(t, request, []string{"93.184.216.34"})
	if !set["IPAddressDeny=any"] {
		t.Error("the deny must stay on — only the allow widens")
	}
	if !set["IPAddressAllow=localhost 93.184.216.34"] {
		t.Error("the approved domain's addresses must be allowed")
	}
	for _, sneaky := range []string{"IPAddressAllow=localhost 93.184.216.34 1.2.3.4", "IPAddressDeny="} {
		if set[sneaky] {
			t.Errorf("unexpected %q", sneaky)
		}
	}
	// Remote-approved: the same shape for the host.
	request = approved("remote")
	request.Host = "server.example.org"
	set = propertiesOf(t, request, []string{"10.0.0.5"})
	if !set["IPAddressAllow=localhost 10.0.0.5"] {
		t.Error("the approved host's address must be allowed")
	}
	// YOLO: network generally, this session — the deny line is dropped.
	set = propertiesOf(t, approved("yolo"), nil)
	if set["IPAddressDeny=any"] {
		t.Error("YOLO keeps the deny — it should grant network generally")
	}
	if !set["RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6"] {
		t.Error("YOLO needs the full address families for general network")
	}
}

func TestUnitNameIsSanitized(t *testing.T) {
	request := approved("free")
	request.Request = "r-118/../evil"
	spec, _ := buildLaunchSpec(request, nil)
	for _, char := range spec.UnitName {
		if !(char == '-' || char == '.' || char == '_' || (char >= '0' && char <= '9') ||
			(char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')) {
			t.Errorf("unit name %q carries a character systemd would reject or abuse", spec.UnitName)
			break
		}
	}
	if !strings.HasPrefix(spec.UnitName, "albireo-action-r-118") {
		t.Errorf("unit name %q", spec.UnitName)
	}
}

func TestDesktopShapedActionsAreRecordedNotRun(t *testing.T) {
	for _, action := range []string{"ui.click", "window.close", "twin.read", "chat.read",
		"log.read", "system.set", "power.sleep", "package.install", "repo.add",
		"pay.send", "remote.run", "net.open", "net.send"} {
		request := approved("free")
		request.Action = action
		spec, result := buildLaunchSpec(request, nil)
		if spec != nil {
			t.Errorf("%s built a launch spec — desktop-shaped actions have no process form in this slice", action)
		}
		if result == nil || result.Status != StatusRecorded {
			t.Errorf("%s: %+v", action, result)
		}
	}
}

func TestExecutableActionsBuild(t *testing.T) {
	cases := []struct {
		action string
		args   map[string]string
	}{
		{"command.run", map[string]string{"command": "df -h"}},
		{"file.read", map[string]string{"path": "/home/alex/Documents/lease.pdf"}},
		{"file.search", map[string]string{"path": "/home/alex", "pattern": "lease"}},
		{"file.write", map[string]string{"path": "/home/alex/notes.txt", "content": "hi"}},
		{"file.move", map[string]string{"path": "/home/alex/a", "to": "/home/alex/b"}},
		{"file.delete", map[string]string{"path": "/home/alex/old.txt"}},
		{"net.download", map[string]string{"url": "https://example.com/f.iso", "path": "/home/alex/Downloads/f.iso"}},
		{"schedule.create", map[string]string{"command": "backup", "in": "1h"}},
		{"service.create", map[string]string{"command": "sync-loop"}},
	}
	for _, row := range cases {
		request := approved("free")
		request.Action = row.action
		request.Args = row.args
		spec, refuse := buildLaunchSpec(request, nil)
		if refuse != nil || spec == nil {
			t.Errorf("%s did not build: %+v", row.action, refuse)
			continue
		}
		if len(spec.Command) == 0 {
			t.Errorf("%s built an empty command", row.action)
		}
	}
}

func TestFileWritesGrantOnlyTheirOwnParentDirs(t *testing.T) {
	// The writable grant is the parent directory of the named file — the
	// narrowest grant that can create, write and delete the file the
	// action named. A DMZ-approved write grants the DMZ directory itself.
	request := approved("dmz")
	request.Action = "file.write"
	request.Args = map[string]string{"path": "/home/alex/Documents/lease.pdf", "content": "x"}
	spec, _ := buildLaunchSpec(request, nil)
	if !containsString(spec.Properties, "ReadWritePaths=/home/alex/Documents") {
		t.Errorf("a DMZ write granted %v", spec.Properties)
	}
	if containsString(spec.Properties, "InaccessiblePaths=/home/alex/Documents") {
		t.Error("a DMZ-approved action hides the DMZ it was granted")
	}

	// A free (non-DMZ) write grants its own parent — and the DMZ is
	// inaccessible inside that sandbox, so a non-DMZ grant can never
	// touch it even though the parent grant covers the home.
	request = approved("free")
	request.Action = "file.write"
	request.Args = map[string]string{"path": "/home/alex/notes.txt", "content": "x"}
	spec, _ = buildLaunchSpec(request, nil)
	if !containsString(spec.Properties, "ReadWritePaths=/home/alex") {
		t.Errorf("a home write granted %v", spec.Properties)
	}
	if !containsString(spec.Properties, "InaccessiblePaths=/home/alex/Documents") {
		t.Error("a non-DMZ write must hide the DMZ — InaccessiblePaths beats the parent grant")
	}

	// A move grants source and destination parents, deduplicated.
	request = approved("free")
	request.Action = "file.move"
	request.Args = map[string]string{"path": "/home/alex/a.txt", "to": "/home/alex/b.txt"}
	spec, _ = buildLaunchSpec(request, nil)
	if !containsString(spec.Properties, "ReadWritePaths=/home/alex") {
		t.Errorf("a move granted %v", spec.Properties)
	}
}

func TestMarkedProgramsRunConfined(t *testing.T) {
	request := approved("free")
	request.Action = "command.run"
	request.Args = map[string]string{"command": "/home/alex/tool.sh"}
	spec, _ := buildLaunchSpec(request, nil)
	for _, property := range confinementDocProperties {
		if !containsString(spec.Properties, property) {
			t.Errorf("a marked-program run lost %q", property)
		}
	}
}

func containsString(list []string, value string) bool {
	for _, candidate := range list {
		if candidate == value {
			return true
		}
	}
	return false
}

func grantedWritable(spec *LaunchSpec) bool {
	if spec == nil {
		return false
	}
	for _, property := range spec.Properties {
		if strings.HasPrefix(property, "ReadWritePaths=") {
			return true
		}
	}
	return false
}

func specSet(spec *LaunchSpec) map[string]bool {
	set := map[string]bool{}
	if spec != nil {
		for _, property := range spec.Properties {
			set[property] = true
		}
	}
	return set
}

func networkDenied(set map[string]bool) bool {
	return set["IPAddressDeny=any"] && set["IPAddressAllow=localhost"] &&
		set["RestrictAddressFamilies=AF_UNIX AF_INET"]
}

func sortedProperties(spec LaunchSpec) []string {
	properties := append([]string{}, spec.Properties...)
	sort.Strings(properties)
	return properties
}

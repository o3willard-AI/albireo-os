package main

import (
	"os"
	"strings"
	"testing"
)

// The shipped unit template is the executor's own confinement. The test
// holds the doc's required directives: if a line is ever weakened or
// dropped from the template, this goes red.

func TestTheExecutorsOwnUnitCarriesTheFullSet(t *testing.T) {
	raw, err := os.ReadFile("albireo-executor.service")
	if err != nil {
		t.Fatalf("read the template: %v", err)
	}
	unit := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if key, value, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			unit[key] = value
		}
	}

	required := map[string]string{
		// Read-only world.
		"ProtectSystem":  "strict",
		"ProtectHome":    "yes", // the executor itself never reaches the user's home
		"PrivateTmp":     "yes",
		"PrivateDevices": "yes",
		"UMask":          "0077",
		// No privilege paths.
		"NoNewPrivileges":       "yes",
		"CapabilityBoundingSet": "",
		"AmbientCapabilities":   "",
		"RestrictSUIDSGID":      "yes",
		// Kernel surfaces.
		"ProtectKernelTunables": "yes",
		"ProtectKernelModules":  "yes",
		"ProtectKernelLogs":     "yes",
		"ProtectControlGroups":  "yes",
		"ProtectClock":          "yes",
		"ProtectHostname":       "yes",
		"RestrictRealtime":      "yes",
		"RestrictNamespaces":    "yes",
		// Network: loopback only — the local DNS stub and nothing else.
		"RestrictAddressFamilies": "AF_UNIX AF_INET",
		"IPAddressDeny":           "any",
		"IPAddressAllow":          "localhost",
		// Syscall surface.
		"SystemCallFilter":        "@system-service",
		"SystemCallArchitectures": "native",
		"LockPersonality":         "yes",
	}
	for key, want := range required {
		if got, ok := unit[key]; !ok {
			t.Errorf("the executor's unit lost %s=", key)
		} else if got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	// The only writable places are its own state and socket dirs.
	if unit["ReadWritePaths"] != "/var/lib/albireo/executor /run/albireo" {
		t.Errorf("ReadWritePaths = %q — the executor's world must be its state and socket only", unit["ReadWritePaths"])
	}
	if unit["User"] != "root" {
		t.Errorf("User = %q — creating system scopes is the one thing that needs root", unit["User"])
	}
}

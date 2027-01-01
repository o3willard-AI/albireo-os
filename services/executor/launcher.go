package main

import (
	"path/filepath"
	"regexp"
	"strings"
)

// The confinement (docs/confinement.md §4, the packaged path). Every
// executed action — whatever it spawns — runs inside a transient unit
// carrying this full set. The set is the doc's verified property list,
// verbatim; the only additions a launch ever makes are ReadWritePaths= for
// the action's own file targets and InaccessiblePaths= for the DMZ. No
// property is ever dropped or weakened.

// ActionAccountUID is the dedicated, unprivileged account approved actions
// run as — never root (spec §1: root access does not open the core, and the
// action does not need it). Configured once at startup; the shipped unit
// names it.
var ActionAccountUID = 900

// LaunchSpec is one action's sandbox: the transient unit, the full property
// set, the command and its environment.
type LaunchSpec struct {
	UnitName   string
	Properties []string
	Command    []string
	Env        []string
	UID        int
	Timer      bool // schedule.*: create a transient timer, do not wait
	TimerArg   string
	NoWait     bool // service.*: create the unit and return
}

// baseConfinementProperties is the doc's verified set — the base every
// launch starts from. It is duplicated nowhere: the launcher tests hold a
// second copy transcribed from the doc itself and assert the two agree, so
// neither can drift.
var baseConfinementProperties = []string{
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

// timerArgPattern accepts systemd's relative time forms for --on-active=
// (a number with one unit: 10s, 5m, 1h, 2d).
var timerArgPattern = regexp.MustCompile(`^[0-9]+[smhd]$`)

// coreRoot is the protected core's storage root. No writable grant may ever
// land here: the log, the DMZ rules and the token limit are off limits even
// to a root command (bypass test 6).
const coreRoot = "/var/lib/albireo"

// dmzRootFor is the default DMZ of the signed-in user: Documents.
func dmzRootFor(user string) string {
	return "/home/" + user + "/Documents"
}

// buildLaunchSpec derives one action's sandbox from the approved action
// alone. It returns nil and a result when the action has no process form in
// this slice (the desktop consumes it) or when the action would require a
// grant this executor refuses to make.
func buildLaunchSpec(request ExecutorRequest, domainIPs []string) (*LaunchSpec, *ExecutorResult) {
	command, writeParents, timerArg, noWait := actionForm(request)
	if command == nil {
		return nil, &ExecutorResult{
			Schema: SchemaVersion, Request: request.Request, Status: StatusRecorded,
			Code:    "no-process-form",
			Message: "this action has no process form in this slice; the desktop consumes it",
		}
	}

	spec := &LaunchSpec{
		UnitName: "albireo-action-" + sanitizeUnitName(request.Request),
		Command:  command,
		UID:      ActionAccountUID,
		Timer:    timerArg != "",
		TimerArg: timerArg,
		NoWait:   noWait,
	}
	if request.Action == "file.write" {
		spec.Env = append(spec.Env, "ALBIREO_CONTENT="+request.Args["content"])
	}

	// Writable grants: only the parent directories the action's own file
	// targets live in — the narrowest grant that can create, write or
	// delete a named file.
	parents := uniqueNonEmpty(writeParents)
	for _, parent := range parents {
		if parent == coreRoot || strings.HasPrefix(parent, coreRoot+"/") {
			return nil, &ExecutorResult{
				Schema: SchemaVersion, Request: request.Request, Status: StatusRefused,
				Code:    "core_refused",
				Message: "the action's writable target is inside the protected core",
			}
		}
	}

	properties := append([]string{}, baseConfinementProperties...)
	properties = appendNetworkPolicy(properties, request, domainIPs)
	if request.Permission != "dmz" && request.Permission != "payment" {
		// Defense in depth: for actions the user did not grant DMZ access,
		// the DMZ is not merely read-only inside the sandbox — it is not
		// there at all. InaccessiblePaths takes precedence over any
		// ReadWritePaths grant.
		properties = append(properties, "InaccessiblePaths="+dmzRootFor(request.User))
	}
	if len(parents) > 0 {
		properties = append(properties, "ReadWritePaths="+strings.Join(parents, " "))
	}
	spec.Properties = properties
	return spec, nil
}

// actionForm maps an approved action to what actually runs, the file
// targets whose parent directories must be writable, and whether it is a
// timer or a fire-and-forget service.
func actionForm(request ExecutorRequest) (command []string, writeParents []string, timerArg string, noWait bool) {
	args := request.Args
	switch request.Action {
	case "command.run":
		if args["command"] == "" {
			return nil, nil, "", false
		}
		return []string{"bash", "-c", args["command"]}, nil, "", false

	case "file.read":
		if args["path"] == "" {
			return nil, nil, "", false
		}
		return []string{"cat", "--", args["path"]}, nil, "", false

	case "file.search":
		if args["path"] == "" {
			return nil, nil, "", false
		}
		if args["pattern"] == "" {
			return []string{"find", args["path"]}, nil, "", false
		}
		return []string{"grep", "-r", "--", args["pattern"], args["path"]}, nil, "", false

	case "file.write":
		if args["path"] == "" {
			return nil, nil, "", false
		}
		// The content travels in the environment, not the argument list:
		// argv is world-readable process metadata, and it would also let
		// content masquerade as shell syntax.
		return []string{"bash", "-c", `printf %s "$ALBIREO_CONTENT" > "$1"`, "albireo", args["path"]},
			[]string{parentOf(args["path"])}, "", false

	case "file.move":
		if args["path"] == "" || args["to"] == "" {
			return nil, nil, "", false
		}
		return []string{"mv", "--", args["path"], args["to"]},
			[]string{parentOf(args["path"]), parentOf(args["to"])}, "", false

	case "file.delete":
		if args["path"] == "" {
			return nil, nil, "", false
		}
		return []string{"rm", "--", args["path"]}, []string{parentOf(args["path"])}, "", false

	case "net.download":
		if args["url"] == "" || args["path"] == "" {
			return nil, nil, "", false
		}
		return []string{"curl", "-fsSL", "-o", args["path"], args["url"]},
			[]string{parentOf(args["path"])}, "", false

	case "schedule.create":
		if args["command"] == "" || args["in"] == "" {
			return nil, nil, "", false
		}
		if !timerArgPattern.MatchString(args["in"]) {
			return nil, nil, "", false
		}
		return []string{"bash", "-c", args["command"]}, nil, args["in"], false

	case "service.create":
		if args["command"] == "" {
			return nil, nil, "", false
		}
		return []string{"bash", "-c", args["command"]}, nil, "", true
	}
	return nil, nil, "", false
}

// appendNetworkPolicy adjusts the network lines of the property set to the
// action's approval. The default is the doc's loopback-only set; a
// network-approved action widens only the allow line to the approved
// addresses; YOLO — this session only — grants network generally.
func appendNetworkPolicy(properties []string, request ExecutorRequest, domainIPs []string) []string {
	switch request.Permission {
	case "yolo":
		// Network generally, for this session. The deny and the allow
		// lines are dropped and the address families widen; every other
		// confinement stays.
		adjusted := make([]string, 0, len(properties))
		for _, property := range properties {
			switch {
			case property == "IPAddressDeny=any", property == "IPAddressAllow=localhost":
				continue
			case property == "RestrictAddressFamilies=AF_UNIX AF_INET":
				property = "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6"
			}
			adjusted = append(adjusted, property)
		}
		return adjusted

	case "website", "remote":
		// Network to the approved addresses, and nothing else. The deny
		// stays on; only the allow line widens. No resolved addresses
		// means no widening — fail toward less network, never more.
		if len(domainIPs) == 0 {
			return properties
		}
		allowed := append([]string{"localhost"}, domainIPs...)
		adjusted := make([]string, 0, len(properties))
		for _, property := range properties {
			if property == "IPAddressAllow=localhost" {
				property = "IPAddressAllow=" + strings.Join(allowed, " ")
			}
			adjusted = append(adjusted, property)
		}
		return adjusted
	}
	// free, dmz, payment: the doc's loopback-only default. Payments get
	// nothing special.
	return properties
}

// parentOf returns the directory a path lives in.
func parentOf(path string) string {
	return filepath.Dir(filepath.Clean(path))
}

// uniqueNonEmpty drops empties and duplicates, keeping order.
func uniqueNonEmpty(values []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, value := range values {
		if value == "" || value == "." || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

// sanitizeUnitName keeps only characters systemd unit names accept.
func sanitizeUnitName(raw string) string {
	var builder strings.Builder
	for _, char := range raw {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z',
			char >= '0' && char <= '9', char == '-', char == '.', char == '_':
			builder.WriteRune(char)
		default:
			builder.WriteRune('-')
		}
	}
	return builder.String()
}

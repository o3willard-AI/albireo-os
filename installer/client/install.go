package main

// The install stage: the subiquity steps, in the order the installer requires
// them, plus the storage config this product installs.
//
// The product wants Btrfs with separate `system` and `home` subvolumes (docs/
// product-specification.md section "Installation and hardware"). This client
// deliberately does NOT try to create those subvolumes through the API: the
// installer snap shipped in ubuntu-26.04.1 predates curtin's `type: subvolume`
// action, and subiquity's storage model *drops* storage actions it does not
// understand (docs/installer-findings.md section 4, and the header of
// installer/autoinstall.yaml). Asking for them here would silently produce a
// top-level Btrfs install while claiming otherwise. So the client posts exactly
// the config the committed autoinstall posts - GPT, 1 GiB EFI partition, Btrfs
// on the remainder, mounted at / and /boot/efi - and the system/home pivot stays
// the post-install step the autoinstall performs in late-commands. The divergence
// is recorded in docs/installer-client.md.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// installStep is one step of the install stage.
type installStep struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Help     string   `json:"help"`
	Requires []string `json:"requires"`
	// Endpoint is the subiquity controller this step answers, which is also the
	// name this client marks configured before confirming.
	Endpoint string `json:"endpoint"`
}

// installSteps is the install stage, in subiquity's required order. Source and
// mirror are here because the installer refuses to confirm until the source has
// been chosen and the mirror check has run; they are not extra product steps.
const (
	storageProbeTimeout = 5 * time.Minute
	// mirrorElectTimeout bounds the installer's own mirror election. subiquity
	// elects by testing each candidate, and it first waits for the network and
	// proxy controllers to be configured - so a client that never answers the
	// proxy step leaves this request outstanding forever. Bounding it turns that
	// into an error the operator can read.
	mirrorElectTimeout = 2 * time.Minute
	// The root partition's size has to be an explicit byte count, not the
	// "rest of the disk" convention. subiquity resolves a negative size into the
	// largest gap, but only on the autoinstall path (models/storage.py,
	// apply_autoinstall_config); a config POSTed to /storage keeps the negative
	// size, and curtin hands it straight to sgdisk, which fails with exit code 4
	// ("--new 2:2099200:2099199") and takes the whole install with it. That is
	// what the first full run through this client did. curtin starts the second
	// partition one mebibyte after the end of the first, so the root size is the
	// disk minus the EFI partition, minus that alignment, minus a tail guard.
	efiSizeBytes            = 1 << 30
	oneMiB                  = 1 << 20
	mirrorCheckTimeout      = 5 * time.Minute
	mirrorCheckPollInterval = 500 * time.Millisecond
)

// declinedEndpoints are the installer screens this client answers by not showing
// them: no Ubuntu Pro subscription, no third-party drivers, no extra snaps. They
// still have to be marked configured, or the install never reaches DONE.
var declinedEndpoints = []string{"drivers", "snaplist", "ubuntu_pro"}

var installSteps = []installStep{
	{ID: "locale", Title: "Language", Help: "The installer's language.", Endpoint: "locale"},
	{ID: "keyboard", Title: "Keyboard", Help: "Layout and variant.", Endpoint: "keyboard"},
	{ID: "network", Title: "Network", Help: "DHCP on the install NIC.", Endpoint: "network"},
	{ID: "proxy", Title: "Network proxy", Help: "Leave empty for no proxy.", Endpoint: "proxy"},
	{ID: "source", Title: "Install source", Help: "Which packages to install.", Endpoint: "source"},
	{ID: "mirror", Title: "Mirror check", Help: "The installer tests the mirror before writing.", Endpoint: "mirror"},
	{ID: "storage", Title: "Disk", Help: "Which disk to erase and how to lay it out.", Endpoint: "storage"},
	{ID: "identity", Title: "Account", Help: "Name, username, hostname, password.", Endpoint: "identity"},
	{ID: "ssh", Title: "SSH", Help: "Optional: install an SSH server.", Endpoint: "ssh"},
	{ID: "confirm", Title: "Confirm", Help: "Start the install.", Endpoint: ""},
	{ID: "done", Title: "Install", Help: "Watch the install finish.", Endpoint: ""},
}

// Installer holds what the client has been told so far. It is the only state the
// client keeps: the installer remains the source of truth, and every step
// re-reads the installer's own view before answering.
type Installer struct {
	subiquity  *Subiquity
	configured map[string]bool
	diskID     string
	layout     string
	log        *EventLog
	// probeTimeout bounds how long the storage step waits for the installer's
	// disk probe. A field so tests can ask the same question without waiting
	// five minutes for the answer.
	probeTimeout time.Duration
}

func NewInstaller(sub *Subiquity, log *EventLog) *Installer {
	return &Installer{subiquity: sub, configured: map[string]bool{}, log: log, probeTimeout: storageProbeTimeout}
}

// StorageConfig is the layout this client installs, as curtin storage actions.
// It mirrors installer/autoinstall.yaml, with one difference that matters:
//
// The disk action carries the id the installer's own probe reported (the one
// /storage/v2 returns), not a name of the client's choosing. A config that names
// the disk something new renames it inside the installer's model, and every later
// lookup by the original id then fails with "no such disk" - which is what the
// first run against a live installer did. Referencing the existing id updates
// that disk in place instead, and it carries the root partition's size as an
// explicit byte count rather than the -1 the autoinstall uses, because curtin
// does the "rest of the disk" arithmetic only on the autoinstall path (see the
// constants above).
func StorageConfig(diskID, diskPath string, rootSizeBytes int64) []map[string]any {
	return []map[string]any{
		{"id": diskID, "type": "disk", "path": diskPath, "ptable": "gpt",
			"wipe": "superblock-recursive", "preserve": false, "grub_device": true},
		{"id": diskID + "-efi", "type": "partition", "device": diskID, "size": "1G",
			"flag": "boot", "grub_device": true},
		{"id": diskID + "-efi-fs", "type": "format", "fstype": "fat32",
			"volume": diskID + "-efi", "label": "EFI"},
		{"id": diskID + "-root", "type": "partition", "device": diskID, "size": rootSizeBytes},
		{"id": diskID + "-root-fs", "type": "format", "fstype": "btrfs",
			"volume": diskID + "-root", "label": "albireo-root"},
		{"id": diskID + "-efi-mount", "type": "mount", "device": diskID + "-efi-fs", "path": "/boot/efi"},
		{"id": diskID + "-root-mount", "type": "mount", "device": diskID + "-root-fs", "path": "/",
			"options": "defaults"},
	}
}

// StepView is what the UI needs to render one install step. The choices are
// flattened into named fields rather than nested in a map, so the page's JSON
// stays a shape the client controls rather than whatever the installer returned.
type StepView struct {
	ID        string           `json:"id"`
	Title     string           `json:"title"`
	Help      string           `json:"help"`
	Endpoint  string           `json:"endpoint"`
	Done      bool             `json:"done"`
	Available bool             `json:"available"`
	Backend   string           `json:"backend"`
	Current   map[string]any   `json:"current"`
	Disks     []map[string]any `json:"disks,omitempty"`
	Devices   []map[string]any `json:"devices,omitempty"`
	Locales   []string         `json:"locales,omitempty"`
	Keyboards []string         `json:"layouts,omitempty"`
	Sources   []string         `json:"sources,omitempty"`
	Blocked   string           `json:"blocked,omitempty"`
	Progress  string           `json:"progress,omitempty"`
}

// View returns the state of every install step as the installer currently
// reports it. It fails when the installer cannot be reached at all: on the live
// installer that is the fact the page most needs to show.
func (in *Installer) View(ctx context.Context) ([]StepView, error) {
	status, err := in.subiquity.Status(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]StepView, 0, len(installSteps))
	for _, step := range installSteps {
		views = append(views, StepView{
			ID: step.ID, Title: step.Title, Help: step.Help, Endpoint: step.Endpoint,
			Done: in.configured[step.ID], Available: true, Backend: "subiquity",
			Current: map[string]any{},
		})
	}
	in.fillCurrent(ctx, status, views)
	return views, nil
}

func (in *Installer) fillCurrent(ctx context.Context, status Status, views []StepView) {
	for i := range views {
		view := &views[i]
		switch view.ID {
		case "locale":
			view.Current = map[string]any{"locale": "en_US.UTF-8"}
			view.Locales = []string{"en_US.UTF-8", "en_GB.UTF-8", "de_DE.UTF-8", "fr_FR.UTF-8", "C.UTF-8"}
			if locale, err := in.subiquity.Locale(ctx); err == nil && locale != "" {
				view.Current = map[string]any{"locale": locale}
			}
		case "keyboard":
			view.Current = map[string]any{"layout": "us", "variant": ""}
			view.Keyboards = []string{"us", "gb", "de", "fr", "es"}
			if setup, err := in.subiquity.Keyboard(ctx); err == nil {
				view.Current = map[string]any{"layout": setup.Setting.Layout, "variant": setup.Setting.Variant}
			}
		case "network":
			if net, err := in.subiquity.Network(ctx); err == nil {
				devices := []map[string]any{}
				for _, device := range net.Devices {
					devices = append(devices, map[string]any{
						"name": device.Name, "type": device.Type,
						"connected": device.IsConnected, "addresses": device.Addresses,
					})
				}
				view.Devices = devices
				view.Current = map[string]any{"devices": devices}
			}
		case "proxy":
			if proxy, err := in.subiquity.Proxy(ctx); err == nil {
				view.Current = map[string]any{"proxy": proxy}
			}
		case "source":
			if source, err := in.subiquity.Source(ctx); err == nil {
				ids := []string{}
				for _, candidate := range source.Sources {
					ids = append(ids, candidate.ID)
				}
				view.Sources = ids
				view.Current = map[string]any{"source_id": source.CurrentID}
			}
		case "storage":
			view.Current = map[string]any{"disk_id": in.diskID, "layout": in.layout}
			// The page must render while the installer is still probing: waiting
			// here is what made an earlier version of this client sit on
			// "checking the installer..." until the probe finished, and the probe
			// cannot finish before the source step is answered.
			if response, err := in.subiquity.StorageProbe(ctx); err == nil {
				disks := []map[string]any{}
				for _, disk := range response.Disks {
					disks = append(disks, map[string]any{
						"id": disk.ID, "label": disk.Label, "path": disk.Path,
						"size": disk.Size, "model": strings.TrimSpace(disk.Model),
						"can_boot": disk.CanBoot, "partitions": disk.Partitions,
					})
				}
				view.Disks = disks
				view.Progress = response.Status
			}
		case "identity":
			if identity, err := in.subiquity.Identity(ctx); err == nil {
				view.Current = map[string]any{
					"realname": identity.RealName, "username": identity.UserName,
					"hostname": identity.HostName,
				}
			}
		case "ssh":
			view.Current = map[string]any{"install_server": false, "allow_pw": false}
		case "mirror":
			if progress, err := in.subiquity.MirrorCheckProgress(ctx); err == nil && progress != nil {
				view.Progress = progress.Status
				view.Current = map[string]any{"status": progress.Status, "url": progress.URL, "message": progress.Message}
			}
		case "confirm", "done":
			view.Progress = status.State
			view.Current = map[string]any{"state": status.State, "confirming_tty": status.ConfirmingTTY}
		}
	}
}

// Apply performs one install step from the UI's payload.
func (in *Installer) Apply(ctx context.Context, stepID string, fields map[string]any) error {
	field := func(name string) string {
		if value, ok := fields[name].(string); ok {
			return strings.TrimSpace(value)
		}
		return ""
	}
	flag := func(name string) bool {
		value, _ := fields[name].(bool)
		return value
	}

	switch stepID {
	case "locale":
		locale := field("locale")
		if locale == "" {
			return fmt.Errorf("locale is required")
		}
		if err := in.subiquity.SetLocale(ctx, locale); err != nil {
			return err
		}
	case "keyboard":
		layout := field("layout")
		if layout == "" {
			return fmt.Errorf("layout is required")
		}
		variant := field("variant")
		needsToggle, err := in.subiquity.KeyboardNeedsToggle(ctx, layout, variant)
		if err != nil {
			return err
		}
		if needsToggle {
			return fmt.Errorf("layout %q needs a toggle key, which this client does not collect yet", layout)
		}
		if err := in.subiquity.SetKeyboard(ctx, KeyboardSetting{Layout: layout, Variant: variant}); err != nil {
			return err
		}
	case "network":
		if err := in.subiquity.ApplyNetwork(ctx); err != nil {
			return err
		}
	case "proxy":
		// Not optional: the mirror step inside the installer waits for this
		// controller to be configured (subiquity mirror.py,
		// find_and_elect_candidate_mirror). An empty value is the installer's own
		// way of saying "no proxy".
		if err := in.subiquity.SetProxy(ctx, field("proxy")); err != nil {
			return err
		}
	case "source":
		sourceID := field("source_id")
		if sourceID == "" {
			sourceID = "ubuntu-server"
		}
		if err := in.subiquity.SetSource(ctx, sourceID, false); err != nil {
			return err
		}
	case "storage":
		diskID := field("disk_id")
		disks, err := in.waitForStorageProbe(ctx)
		if err != nil {
			return err
		}
		if diskID == "" && len(disks.Disks) > 0 {
			diskID = disks.Disks[0].ID
		}
		var chosen *Disk
		for i := range disks.Disks {
			if disks.Disks[i].ID == diskID {
				chosen = &disks.Disks[i]
			}
		}
		if chosen == nil {
			return fmt.Errorf("no such disk: %q", diskID)
		}
		if !chosen.CanBoot {
			return fmt.Errorf("disk %s cannot be a boot device", chosen.Label)
		}
		if rootPartitionSize(chosen.Size) <= 0 {
			return fmt.Errorf("disk %s is too small: %d bytes leaves no room for the root partition", chosen.Label, chosen.Size)
		}
		// Submitting the same step twice is a normal thing for an operator to do,
		// and the client may have been restarted in between, so an
		// already-correct layout is success rather than a second wipe. Note the
		// fall-through at the end of the switch: returning early here skipped the
		// bookkeeping that marks the step answered, and the step then looked
		// unanswered while holding a correct layout.
		if !layoutMatches(disks, diskID) {
			// Start from what the installer probed, so the config below is the
			// only change to the disk.
			if _, err := in.subiquity.ResetStorage(ctx); err != nil {
				return err
			}
			if err := in.subiquity.SetStorageConfig(ctx, StorageConfig(chosen.ID, chosen.Path, rootPartitionSize(chosen.Size))); err != nil {
				return err
			}
			// Read the layout back: the API answers "ok" for a config it accepted,
			// and the probe result is the evidence of what it actually holds.
			after, err := in.subiquity.StorageV2(ctx)
			if err != nil {
				return err
			}
			if !layoutMatches(after, diskID) {
				return fmt.Errorf("the installer did not keep the layout: %s", describeLayout(after))
			}
		}
		in.diskID, in.layout = diskID, "btrfs"
	case "identity":
		username := field("username")
		if username == "" {
			return fmt.Errorf("username is required")
		}
		realName := field("realname")
		if realName == "" {
			realName = username
		}
		hostname := field("hostname")
		if hostname == "" {
			hostname = "albireo"
		}
		password := field("password")
		if password == "" {
			return fmt.Errorf("password is required")
		}
		if err := validateUserName(ctx, in.subiquity, username); err != nil {
			return err
		}
		crypted, err := sha512Crypt(password, "")
		if err != nil {
			return err
		}
		if err := in.subiquity.SetIdentity(ctx, IdentityData{
			RealName: realName, UserName: username, HostName: hostname, CryptedPassword: crypted,
		}); err != nil {
			return err
		}
	case "ssh":
		ssh := SSHData{InstallServer: flag("install_server"), AllowPW: flag("allow_pw")}
		// An authorized key is optional, but if the page collected one it has to
		// reach the installer: an SSH server nobody can log into is not a working
		// machine, and the field is right there in the form.
		if key := field("authorized_key"); key != "" {
			ssh.AuthorizedKeys = []string{key}
		}
		if err := in.subiquity.SetSSH(ctx, ssh); err != nil {
			return err
		}
	case "mirror":
		// Stage a mirror first: the installer elects and stages one when it is
		// asked with a null payload, and its check cannot run against an
		// unstaged primary.
		electCtx, cancel := context.WithTimeout(ctx, mirrorElectTimeout)
		_, err := in.subiquity.ElectMirror(electCtx)
		cancel()
		if err != nil {
			return err
		}
		if err := in.subiquity.StartMirrorCheck(ctx); err != nil {
			return err
		}
		// The installer writes the whole /etc/apt/sources.list from this mirror,
		// so a check still running is not "answered". Wait for it: a client that
		// marked the mirror configured mid-check would let the operator confirm an
		// install against a mirror nobody had tested.
		status, err := in.waitForMirrorCheck(ctx)
		if err != nil {
			return err
		}
		// MirrorCheckStatus is OK/RUNNING/FAILED (subiquity/common/types), not the
		// DONE the probe statuses use.
		if status != "OK" {
			return fmt.Errorf("the mirror check finished as %q", status)
		}
	case "confirm":
		if blocked := in.blockedOn(); blocked != "" {
			return fmt.Errorf("not ready to confirm: %s has not been answered", blocked)
		}
		endpoints := []string{}
		for _, step := range installSteps {
			if step.Endpoint != "" && in.configured[step.ID] {
				endpoints = append(endpoints, step.Endpoint)
			}
		}
		// The screens this client decides for the operator, by not offering them
		// at all. subiquity waits for every *postinstall*-stage controller to be
		// configured before it will run its postinstall steps (models/subiquity.py,
		// wait_postinstall), so an installer that is only told about the screens
		// the client shows finishes curtin and then sits in WAITING forever -
		// never DONE, and so never rebootable.
		endpoints = append(endpoints, declinedEndpoints...)
		if err := in.subiquity.MarkConfigured(ctx, endpoints); err != nil {
			return err
		}
		if err := in.subiquity.ClientVariant(ctx, "server"); err != nil {
			return err
		}
		if err := in.subiquity.Confirm(ctx, ""); err != nil {
			return err
		}
	case "done":
		if action, ok := fields["action"].(string); ok && action == "reboot" {
			// Only reboot a finished install: an installer that is still writing
			// would be interrupted, and the machine would not come up.
			status, err := in.subiquity.Status(ctx)
			if err != nil {
				return err
			}
			if status.State != "DONE" {
				return fmt.Errorf("the install is %s, not DONE: not rebooting yet", status.State)
			}
			if err := in.subiquity.Shutdown(ctx, "REBOOT", false); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown install step %q", stepID)
	}

	if stepID != "confirm" && stepID != "done" {
		in.configured[stepID] = true
	}
	in.log.Add("install."+stepID, summarize(fields))
	return nil
}

// blockedOn names the first unanswered step before confirm, so the client can
// refuse to start a destructive install it has not been given answers for.
func (in *Installer) blockedOn() string {
	for _, step := range installSteps {
		if step.ID == "confirm" || step.ID == "done" {
			break
		}
		if !in.configured[step.ID] {
			return step.ID
		}
	}
	return ""
}

// waitForStorageProbe waits for the installer's disk probe to finish, then
// returns what it found. The installer reports PROBING until the source is
// known, so this is also where a client that asked for storage too early finds
// out - with a message that says so instead of a hang.
func (in *Installer) waitForStorageProbe(ctx context.Context) (StorageResponseV2, error) {
	timeout := in.probeTimeout
	if timeout <= 0 {
		timeout = storageProbeTimeout
	}
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		response, err := in.subiquity.StorageProbe(ctx)
		if err != nil {
			return response, err
		}
		last = strings.ToUpper(response.Status)
		switch last {
		case "DONE":
			return response, nil
		case "FAILED":
			return response, fmt.Errorf("the installer's disk probe failed: %s", response.Status)
		}
		if time.Now().After(deadline) {
			return response, fmt.Errorf("the installer's disk probe is still %s after %s; it needs the source step answered first", last, timeout)
		}
		select {
		case <-ctx.Done():
			return response, ctx.Err()
		case <-time.After(mirrorCheckPollInterval):
		}
	}
}

// waitForMirrorCheck polls the installer's mirror probe until it leaves RUNNING,
// or the deadline passes.
func (in *Installer) waitForMirrorCheck(ctx context.Context) (string, error) {
	deadline := time.Now().Add(mirrorCheckTimeout)
	last := ""
	for {
		progress, err := in.subiquity.MirrorCheckProgress(ctx)
		if err != nil {
			return "", err
		}
		if progress != nil {
			last = progress.Status
			if last != "RUNNING" {
				return last, nil
			}
		}
		if time.Now().After(deadline) {
			return last, fmt.Errorf("the mirror check was still %s after %s", last, mirrorCheckTimeout)
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(mirrorCheckPollInterval):
		}
	}
}

func validateUserName(ctx context.Context, sub *Subiquity, username string) error {
	verdict, err := sub.ValidateUsername(ctx, username)
	if err != nil {
		return err
	}
	if verdict != "OK" {
		return fmt.Errorf("the installer rejects the username %q: %s", username, verdict)
	}
	return nil
}

// rootPartitionSize is the byte count curtin should give the root partition:
// everything on the disk that the EFI partition and curtin's own alignment do
// not already take, rounded down to a mebibyte boundary.
func rootPartitionSize(diskSizeBytes int64) int64 {
	size := diskSizeBytes - efiSizeBytes - oneMiB - oneMiB
	if size < 0 {
		return 0
	}
	return size - size%oneMiB
}

// layoutMatches reports whether the probe now shows the disk carrying our EFI
// partition and a root mount - the two facts the client promised.
func layoutMatches(response StorageResponseV2, diskID string) bool {
	for _, disk := range response.Disks {
		if disk.ID != diskID {
			continue
		}
		hasEFI, hasRoot := false, false
		for _, partition := range disk.Partitions {
			switch partition.Mount {
			case "/boot/efi":
				hasEFI = true
			case "/":
				hasRoot = true
			}
		}
		return hasEFI && hasRoot
	}
	return false
}

func describeLayout(response StorageResponseV2) string {
	parts := []string{}
	for _, disk := range response.Disks {
		for _, partition := range disk.Partitions {
			parts = append(parts, fmt.Sprintf("%s%s", disk.Label, partition.Mount))
		}
	}
	if len(parts) == 0 {
		return "no partitions are configured"
	}
	return strings.Join(parts, ", ")
}

// summarize turns a step's fields into a log line that never contains a password.
func summarize(fields map[string]any) string {
	keys := []string{}
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, key := range keys {
		if key == "password" {
			parts = append(parts, "password=<hashed, not logged>")
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%v", key, fields[key]))
	}
	return strings.Join(parts, " ")
}

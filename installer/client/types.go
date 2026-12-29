package main

// The subiquity payloads this client reads and writes, transcribed from
// subiquity/common/types/__init__.py and subiquity/common/types/storage.py. Only
// the fields the client uses are listed; unknown fields in a response are
// ignored by encoding/json, which keeps the client working when the installer
// grows fields it does not care about.

// KeyboardSetting is a subset of the XKB options (layout + variant + toggle).
type KeyboardSetting struct {
	Layout  string `json:"layout"`
	Variant string `json:"variant"`
	Toggle  string `json:"toggle,omitempty"`
}

type KeyboardLayout struct {
	Code     string            `json:"code"`
	Variant  string            `json:"variant"`
	Layout   string            `json:"layout"`
	Variants []KeyboardVariant `json:"variants"`
}

type KeyboardVariant struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type KeyboardSetup struct {
	Setting KeyboardSetting  `json:"setting"`
	Layouts []KeyboardLayout `json:"layouts"`
}

// NetDevInfo / NetworkStatus come from subiquitycore/models/network.py.
type NetDevInfo struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	IsConnected bool     `json:"is_connected"`
	Addresses   []string `json:"addresses"`
	MAC         string   `json:"mac"`
	Vendor      string   `json:"vendor"`
	Info        string   `json:"info"`
}

type NetworkStatus struct {
	Devices []NetDevInfo `json:"devices"`
}

type SourceSelection struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ID          string `json:"id"`
	Size        int64  `json:"size"`
	Variant     string `json:"variant"`
	Default     bool   `json:"default"`
}

type SourceSelectionAndSetting struct {
	Sources       []SourceSelection `json:"sources"`
	CurrentID     string            `json:"current_id"`
	SearchDrivers bool              `json:"search_drivers"`
}

type TimeZoneInfo struct {
	TimeZone  string `json:"timezone"`
	FromGeoIP bool   `json:"from_geoip"`
}

type IdentityData struct {
	RealName        string `json:"realname"`
	UserName        string `json:"username"`
	CryptedPassword string `json:"crypted_password,omitempty"`
	HostName        string `json:"hostname"`
}

type SSHData struct {
	InstallServer  bool     `json:"install_server"`
	AllowPW        bool     `json:"allow_pw"`
	AuthorizedKeys []string `json:"authorized_keys"`
}

type MirrorGet struct {
	Mirror   string `json:"mirror"`
	Elective bool   `json:"elected"`
	Fallback any    `json:"fallback"`
}

type MirrorCheckResponse struct {
	URL           string `json:"url"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	Responses     []any  `json:"responses"`
	LastIssue     any    `json:"last_issue"`
	TotalRequests int    `json:"total_requests"`
}

type Partition struct {
	ID       string `json:"id"`
	Device   string `json:"device"`
	Size     int64  `json:"size"`
	Mount    string `json:"mount"`
	Format   string `json:"format"`
	Preserve bool   `json:"preserve"`
}

type Disk struct {
	ID          string      `json:"id"`
	Label       string      `json:"label"`
	Type        string      `json:"type"`
	Size        int64       `json:"size"`
	Path        string      `json:"path"`
	Model       string      `json:"model"`
	Vendor      string      `json:"vendor"`
	Partitions  []Partition `json:"partitions"`
	OKForGuided bool        `json:"ok_for_guided"`
	CanBoot     bool        `json:"can_be_boot_device"`
	BootDevice  bool        `json:"boot_device"`
	Preserve    bool        `json:"preserve"`
}

type StorageResponseV2 struct {
	Status  string `json:"status"`
	Disks   []Disk `json:"disks"`
	Message string `json:"error_report"`
}

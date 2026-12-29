package status

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// RecordProof travels with peer records and is stored separately from MCP output.
type RecordProof struct {
	Chain      [][]byte  `json:"chain"`
	Signature  []byte    `json:"signature"`
	ValidUntil time.Time `json:"-"`
}

// MaxNodeAddresses is the peer directory limit. It does not limit the network section.
const MaxNodeAddresses = 64

type Node struct {
	Proof     *RecordProof `json:"-"`
	ID        string       `json:"node_id"`
	Hostname  string       `json:"hostname"`
	OS        string       `json:"os"`
	Addresses []string     `json:"addresses"`
	Endpoints []string     `json:"peer_endpoints,omitempty"`
	Relay     bool         `json:"relay_enabled,omitempty"`
	Revision  uint64       `json:"revision"`
}

type Host struct {
	Node
	IsLocal          bool       `json:"is_local"`
	Connection       string     `json:"connection_state"`
	LastSeenAt       *time.Time `json:"last_seen_at"`
	Route            *Route     `json:"route,omitempty" jsonschema:"Current route from this MCP server if connected. A live query may use a different route."`
	RecordValidUntil *time.Time `json:"record_valid_until,omitempty" jsonschema:"Earliest certificate expiry in the verified mTLS directory record chain. Not a live renewal or revocation check."`
}

type Target struct {
	ID       string `json:"node_id,omitempty" jsonschema:"Exact node ID from host_list. Use by itself"`
	Hostname string `json:"hostname,omitempty" jsonschema:"Hostname with an optional ip to disambiguate. Omit when supplying node_id"`
	IP       string `json:"ip,omitempty" jsonschema:"IPv4 or IPv6 address used together with hostname"`
}

type Query struct {
	Target       *Target  `json:"target,omitempty" jsonschema:"Omit to query the MCP server node. Otherwise use node_id alone or hostname with an optional ip"`
	Sections     []string `json:"sections,omitempty" jsonschema:"Select one or more distinct sections: system, cpu, memory, filesystems, swap, network, processes, storage, clock, services, history. Omit for system, cpu, memory and filesystems. Services and recent CPU/memory history are opt-in on the target."`
	ProcessSort  string   `json:"process_sort,omitempty" jsonschema:"With processes only: cpu (default) or memory (resident bytes), highest first. Memory order requires 0.0.40 or later on the target and any relay."`
	ProcessLimit *uint32  `json:"process_limit,omitempty" jsonschema:"With processes only: maximum rows from 1 to 100 (default 100). Use 5 for a short list."`
}

// Validated returns a normalized query for a local collector or peer link.
// Check the same options at ingress, at the relay and at the collecting peer.
func (q Query) Validated() (Query, error) {
	sections, err := ValidateSections(q.Sections)
	if err != nil {
		return Query{}, err
	}
	if (q.ProcessSort != "" || q.ProcessLimit != nil) && !slices.Contains(sections, "processes") {
		return Query{}, Error("INVALID_ARGUMENT", "include processes in sections when using process_sort or process_limit")
	}
	if q.ProcessSort != "" && q.ProcessSort != "cpu" && q.ProcessSort != "memory" {
		return Query{}, Error("INVALID_ARGUMENT", "process_sort must be cpu or memory")
	}
	if q.ProcessLimit != nil && (*q.ProcessLimit < 1 || *q.ProcessLimit > processLimit) {
		return Query{}, Error("INVALID_ARGUMENT", "process_limit must be 1 to 100")
	}
	q.Sections = sections
	return q, nil
}

func (q Query) ProcessOrder() string {
	if q.ProcessSort == "" {
		return "cpu"
	}
	return q.ProcessSort
}

func (q Query) MaxProcesses() int {
	if q.ProcessLimit == nil {
		return processLimit
	}
	return int(*q.ProcessLimit)
}

type Route struct {
	Kind    string `json:"kind"`
	RelayID string `json:"relay_node_id,omitempty"`
}

type System struct {
	ServerVersion string `json:"server_version,omitempty"`
	UptimeSeconds uint64 `json:"uptime_seconds"`
	ProcessArch   string `json:"process_arch"`
	OSID          string `json:"os_id,omitempty"`
	OSName        string `json:"os_name,omitempty"`
	OSVersion     string `json:"os_version,omitempty"`
	OSVersionID   string `json:"os_version_id,omitempty"`
	KernelRelease string `json:"kernel_release,omitempty"`
}

type Clock struct {
	UTCTime              time.Time `json:"utc_time"`
	LocalTime            time.Time `json:"local_time"`
	TimezoneAbbreviation string    `json:"timezone_abbreviation"`
	UTCOffsetSeconds     int       `json:"utc_offset_seconds"`
}

type CPU struct {
	UsagePercent   float64 `json:"usage_percent"`
	SampleWindowMS int64   `json:"sample_window_ms"`
	LogicalCPUs    int     `json:"logical_cpus_available"`
}

type Memory struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

type Filesystem struct {
	Path           string `json:"path"`
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

type Mount struct {
	MountID        int    `json:"mount_id,omitempty"`
	MountPoint     string `json:"mount_point"`
	Root           string `json:"root,omitempty"`
	Source         string `json:"source"`
	FilesystemType string `json:"filesystem_type"`
	ReadOnly       bool   `json:"read_only"`
	BlockDeviceID  string `json:"block_device_id,omitempty"`
}

type BlockDevice struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	VolumeName       string   `json:"volume_name,omitempty"`
	SizeBytes        *uint64  `json:"size_bytes,omitempty"`
	ReadOnly         *bool    `json:"read_only,omitempty"`
	ParentID         string   `json:"parent_id,omitempty"`
	BackingDeviceIDs []string `json:"backing_device_ids,omitempty"`
}

type Storage struct {
	Mounts       *[]Mount       `json:"mounts,omitempty"`
	BlockDevices *[]BlockDevice `json:"block_devices,omitempty"`
}

type PageFile struct {
	Name       string `json:"name"`
	TotalBytes uint64 `json:"total_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

type Swap struct {
	PageFiles  []PageFile `json:"page_files,omitempty"`
	Enabled    bool       `json:"enabled"`
	TotalBytes uint64     `json:"total_bytes"`
	UsedBytes  uint64     `json:"used_bytes"`
	FreeBytes  uint64     `json:"free_bytes"`
}

type Interface struct {
	Index     int      `json:"index"`
	Name      string   `json:"name"`
	Up        bool     `json:"up"`
	Running   bool     `json:"running"`
	Loopback  bool     `json:"loopback"`
	MTU       int      `json:"mtu"`
	Addresses []string `json:"addresses"`
}

type Process struct {
	Identity      string   `json:"process_identity,omitempty"`
	PID           int32    `json:"pid"`
	Name          string   `json:"name"`
	CPUPercent    *float64 `json:"cpu_percent"`
	ResidentBytes *uint64  `json:"resident_bytes"`
}

type ProcessList struct {
	SortedBy       string    `json:"sorted_by" jsonschema:"cpu or memory, descending with unknown values last"`
	SampleWindowMS int64     `json:"sample_window_ms"`
	Total          int       `json:"total"`
	Skipped        int       `json:"skipped"`
	Truncated      bool      `json:"truncated"`
	Items          []Process `json:"items"`
}

type Sections struct {
	History     *History     `json:"history,omitempty"`
	Services    *ServiceList `json:"services,omitempty"`
	Storage     *Storage     `json:"storage,omitempty"`
	Swap        *Swap        `json:"swap,omitempty"`
	Network     []Interface  `json:"network,omitempty"`
	Processes   *ProcessList `json:"processes,omitempty"`
	System      *System      `json:"system,omitempty"`
	Clock       *Clock       `json:"clock,omitempty"`
	CPU         *CPU         `json:"cpu,omitempty"`
	Memory      *Memory      `json:"memory,omitempty"`
	Filesystems []Filesystem `json:"filesystems,omitempty"`
}

type Result struct {
	Node       Node              `json:"node"`
	ObservedAt time.Time         `json:"observed_at"`
	Route      Route             `json:"route"`
	Sections   Sections          `json:"sections"`
	Errors     map[string]string `json:"section_errors"`
}

type Failure struct {
	Code          string            `json:"code"`
	Message       string            `json:"message"`
	Candidates    []Node            `json:"candidates,omitempty"`
	SectionErrors map[string]string `json:"section_errors,omitempty"`
}

func (e *Failure) Error() string {
	b, _ := json.Marshal(e)
	return string(b)
}

func Error(code, message string) *Failure {
	return &Failure{Code: code, Message: message}
}

var standard = []string{"system", "cpu", "memory", "filesystems"}

func SupportedSections() []string {
	return slices.Concat(standard, []string{"swap", "network", "processes", "storage", "clock", "services", "history"})
}

func ValidateSections(sections []string) ([]string, error) {
	if sections == nil {
		return slices.Clone(standard), nil
	}
	supported := SupportedSections()
	if len(sections) == 0 || len(sections) > len(supported) {
		return nil, Error("INVALID_ARGUMENT", "select one or more distinct sections")
	}
	seen := make(map[string]bool)
	for _, s := range sections {
		if !slices.Contains(supported, s) || seen[s] {
			return nil, Error("INVALID_ARGUMENT", fmt.Sprintf("invalid or repeated section %q", s))
		}
		seen[s] = true
	}
	return sections, nil
}

type Collector func(context.Context, Node, Query) (Result, error)

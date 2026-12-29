package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/service"
	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// OverviewTimeout covers 13 waves of CPU samples and some network latency.
	OverviewTimeout     = 20 * time.Second
	overviewConcurrency = 8
	overviewMaxHosts    = 100
)

type overviewRequest struct {
	ConnectedOnly bool            `json:"connected_only,omitempty" jsonschema:"Select only hosts with a route at the start. Count excluded hosts in summary.skipped. Later errors still appear."`
	Targets       []status.Target `json:"targets,omitempty" jsonschema:"Omit for all known hosts including local. Otherwise select 1 to 100 distinct hosts by hostname with optional ip or by node_id alone."`
	Sections      []string        `json:"sections,omitempty" jsonschema:"Optional subset of system, cpu, memory and filesystems. Omit for all four. Exclude cpu for a quick check without the one-second sample."`
	Top           *overviewTop    `json:"top,omitempty" jsonschema:"Rank all selected hosts, return the top rows, and also keep any partial, unreachable or failed rows. Only limits output, not collection."`
}

type overviewTop struct {
	By    string `json:"by" jsonschema:"cpu for highest usage, memory or filesystems for lowest percentage available. Include that section in sections if specifying sections."`
	Count int    `json:"count" jsonschema:"Number of ranked rows, 1 to 100."`
}

type overviewResult struct {
	Summary overviewSummary `json:"summary"`
	Hosts   []overviewHost  `json:"hosts"`
}

type overviewSummary struct {
	Skipped     int   `json:"skipped" jsonschema:"Excluded by connected_only before collection. Not part of total."`
	Total       int   `json:"total"`
	OK          int   `json:"ok"`
	Partial     int   `json:"partial"`
	Unreachable int   `json:"unreachable"`
	Failed      int   `json:"failed"`
	Omitted     int   `json:"omitted" jsonschema:"Number of successful rows hidden by top. Counts are before filtering."`
	ElapsedMS   int64 `json:"elapsed_ms"`
}

type overviewHost struct {
	ID                  string         `json:"node_id"`
	Hostname            string         `json:"hostname"`
	OS                  string         `json:"os"`
	Status              string         `json:"status" jsonschema:"ok, partial, unreachable or failed. A successful sample is not a health verdict."`
	Rank                int            `json:"rank,omitempty" jsonschema:"One-based position within top. Extra rows reporting problems have no rank."`
	Connection          string         `json:"connection_state" jsonschema:"Directory snapshot at the start of this request."`
	Route               *status.Route  `json:"route,omitempty"`
	ObservedAt          *time.Time     `json:"observed_at,omitempty"`
	LastSeenAt          *time.Time     `json:"last_seen_at,omitempty"`
	ServerVersion       string         `json:"server_version,omitempty"`
	UptimeSeconds       *uint64        `json:"uptime_seconds,omitempty"`
	CPUPercent          *float64       `json:"cpu_percent,omitempty"`
	Memory              *overviewSpace `json:"memory,omitempty"`
	LeastFreeFilesystem *overviewSpace `json:"least_free_filesystem,omitempty" jsonschema:"Configured filesystem with the lowest percentage of space available to this user."`
	FailedSections      []string       `json:"failed_sections,omitempty"`
	ErrorCode           string         `json:"error_code,omitempty"`
}

type overviewSpace struct {
	Path      string  `json:"path,omitempty"`
	Total     uint64  `json:"total_bytes"`
	Available uint64  `json:"available_bytes"`
	Percent   float64 `json:"available_percent"`
}

type overview struct {
	backend Backend
	timeout time.Duration
	running sync.Mutex
	active  map[string]<-chan struct{} // Owned by the current caller under running.
}

func addMeshOverview(server *mcp.Server, backend Backend) {
	o := &overview{backend: backend, timeout: OverviewTimeout}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mesh_overview",
		Description: "Compare live CPU, available memory, least-free configured filesystem, uptime and version across up to 100 known hosts. Start with {} or {\"top\":{\"by\":\"cpu\",\"count\":5}}. Includes offline hosts and partial failures. Use host_status with a returned node_id for details or processes. Standalone stdio sees only the local host.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, req overviewRequest) (*mcp.CallToolResult, overviewResult, error) {
		result, err := o.run(ctx, req)
		return nil, result, statusError(err)
	})
}

// Resolve the selection once. Never send a query to an arbitrary address or
// re-resolve a hostname between samples.
func overviewHosts(hosts []status.Host, targets []status.Target) ([]status.Host, error) {
	if targets == nil {
		return hosts, nil
	}
	if len(targets) == 0 || len(targets) > overviewMaxHosts {
		return nil, status.Error("INVALID_ARGUMENT", "select 1 to 100 distinct targets or omit targets")
	}
	selected := make([]status.Host, 0, len(targets))
	remaining := make(map[string]status.Host, len(hosts))
	for _, h := range hosts {
		remaining[h.ID] = h
	}
	for _, target := range targets {
		node, err := service.Resolve(status.Node{}, hosts, &target)
		if err != nil {
			return nil, err
		}
		h, ok := remaining[node.ID]
		if !ok {
			return nil, status.Error("INVALID_ARGUMENT", "repeated target: "+node.ID)
		}
		delete(remaining, node.ID)
		selected = append(selected, h)
	}
	return selected, nil
}

func (o *overview) run(ctx context.Context, req overviewRequest) (overviewResult, error) {
	start := time.Now()
	sections, err := status.ValidateSections(req.Sections)
	if err != nil {
		return overviewResult{}, err
	}
	for _, section := range sections {
		switch section {
		case "system", "cpu", "memory", "filesystems":
		default:
			return overviewResult{}, status.Error("INVALID_ARGUMENT", "mesh_overview supports system, cpu, memory and filesystems; use host_status for other sections")
		}
	}
	if top := req.Top; top != nil {
		if top.By != "cpu" && top.By != "memory" && top.By != "filesystems" || !slices.Contains(sections, top.By) || top.Count < 1 || top.Count > overviewMaxHosts {
			return overviewResult{}, status.Error("INVALID_ARGUMENT", "top.by must be a selected section (cpu, memory or filesystems) and top.count must be 1 to 100")
		}
	}
	hosts, err := overviewHosts(o.backend.List(), req.Targets)
	if err != nil {
		return overviewResult{}, err
	}
	selected := len(hosts)
	if req.ConnectedOnly {
		hosts = slices.DeleteFunc(slices.Clone(hosts), func(h status.Host) bool { return h.Connection != "connected" })
	}
	if len(hosts) > overviewMaxHosts {
		return overviewResult{}, status.Error("INVALID_ARGUMENT", "more than 100 hosts; use connected_only or select up to 100 targets from host_list")
	}
	if !o.running.TryLock() {
		return overviewResult{}, status.Error("BUSY", "another mesh_overview is running; retry later")
	}
	defer o.running.Unlock()
	batch, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	rows := o.sample(batch, hosts, sections)
	if err := ctx.Err(); err != nil {
		return overviewResult{}, err
	}
	summary := overviewSummary{Total: len(rows), Skipped: selected - len(rows), ElapsedMS: time.Since(start).Milliseconds()}
	for _, row := range rows {
		switch row.Status {
		case "ok":
			summary.OK++
		case "partial":
			summary.Partial++
		case "unreachable":
			summary.Unreachable++
		default:
			summary.Failed++
		}
	}
	if req.Top != nil {
		rows = req.Top.rank(rows)
		summary.Omitted = summary.Total - len(rows)
	}
	return overviewResult{Summary: summary, Hosts: rows}, nil
}

func (o *overview) sample(ctx context.Context, hosts []status.Host, sections []string) []overviewHost {
	// A stalled OS call can outlive its batch. Reserve just its slot and
	// node ID, so later batches can still sample the rest of the mesh.
	if o.active == nil {
		o.active = make(map[string]<-chan struct{})
	}
	for id, done := range o.active {
		select {
		case <-done:
			delete(o.active, id)
		default:
		}
	}
	rows := make([]overviewHost, len(hosts))
	var jobs []int
	for i, h := range hosts {
		switch {
		case h.Connection != "connected":
			rows[i] = failedHost(h, "UNREACHABLE")
		case o.active[h.ID] != nil || len(o.active) == overviewConcurrency:
			rows[i] = failedHost(h, "BUSY")
		default:
			rows[i] = failedHost(h, "DEADLINE_EXCEEDED")
			jobs = append(jobs, i)
		}
	}
	type result struct {
		index int
		host  overviewHost
	}
	completed := make(chan result, overviewConcurrency)
	accept := func(r result) {
		rows[r.index] = r.host
		delete(o.active, r.host.ID)
	}
	pending := 0
	for {
		for len(jobs) > 0 && len(o.active) < overviewConcurrency && ctx.Err() == nil {
			i := jobs[0]
			jobs = jobs[1:]
			h := hosts[i]
			done := make(chan struct{})
			o.active[h.ID] = done
			pending++
			go func() {
				defer close(done)
				r, err := o.backend.Get(ctx, status.Query{Target: &status.Target{ID: h.ID}, Sections: sections})
				completed <- result{i, overviewRow(h, sections, r, err)}
			}()
		}
		if pending == 0 {
			return rows
		}
		select {
		case r := <-completed:
			accept(r)
			pending--
		case <-ctx.Done():
			// Preserve all samples already in the queue at the cutoff.
			for range len(completed) {
				accept(<-completed)
			}
			return rows
		}
	}
}

func (top overviewTop) rank(rows []overviewHost) []overviewHost {
	// Smaller values sort first. Missing metrics cannot win a ranking.
	score := func(h overviewHost) float64 {
		switch top.By {
		case "cpu":
			if h.CPUPercent != nil {
				return -*h.CPUPercent
			}
		case "memory":
			if h.Memory != nil {
				return float64(h.Memory.Available) / float64(h.Memory.Total)
			}
		case "filesystems":
			if fs := h.LeastFreeFilesystem; fs != nil {
				return float64(fs.Available) / float64(fs.Total)
			}
		}
		return math.Inf(1)
	}
	slices.SortStableFunc(rows, func(a, b overviewHost) int { return cmp.Compare(score(a), score(b)) })
	out := rows[:0]
	for i, h := range rows {
		if i < top.Count && !math.IsInf(score(h), 1) {
			h.Rank = i + 1
		} else if h.Status == "ok" {
			continue
		}
		out = append(out, h)
	}
	return out
}

func failedHost(h status.Host, code string) overviewHost {
	kind := "failed"
	if code == "UNREACHABLE" {
		kind = "unreachable"
	}
	return overviewHost{ID: h.ID, Hostname: h.Hostname, OS: h.OS, Connection: h.Connection, Status: kind, ErrorCode: code, LastSeenAt: h.LastSeenAt}
}

func overviewRow(h status.Host, sections []string, r status.Result, err error) overviewHost {
	if err != nil {
		var f *status.Failure
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return failedHost(h, "DEADLINE_EXCEEDED")
		case errors.Is(err, context.Canceled):
			return failedHost(h, "CANCELED")
		case errors.As(err, &f) && f.Code != "" && len(f.Code) <= 64:
			return failedHost(h, f.Code)
		default:
			return failedHost(h, "COLLECTION_FAILED")
		}
	}
	if r.Node.ID != h.ID || r.ObservedAt.IsZero() {
		return failedHost(h, "INVALID_RESPONSE")
	}
	// Copy just the displayed fields. A pointer into r would keep the entire
	// peer response (including per-path diagnostics) alive for the batch.
	route, observed := r.Route, r.ObservedAt
	row := overviewHost{ID: h.ID, Hostname: h.Hostname, OS: h.OS, Connection: h.Connection, Status: "ok", Route: &route, ObservedAt: &observed}
	s := r.Sections
	for _, section := range sections {
		missing := false
		switch section {
		case "system":
			if s.System != nil {
				if s.System.ServerVersion != "" && len(s.System.ServerVersion) <= 128 {
					row.ServerVersion = s.System.ServerVersion
				} else {
					missing = true
				}
				uptime := s.System.UptimeSeconds
				row.UptimeSeconds = &uptime
			}
			missing = missing || row.UptimeSeconds == nil
		case "cpu":
			if s.CPU != nil && s.CPU.UsagePercent >= 0 && s.CPU.UsagePercent <= 100 {
				row.CPUPercent = &s.CPU.UsagePercent
			}
			missing = row.CPUPercent == nil
		case "memory":
			if s.Memory != nil && s.Memory.TotalBytes > 0 && s.Memory.AvailableBytes <= s.Memory.TotalBytes {
				row.Memory = space("", s.Memory.TotalBytes, s.Memory.AvailableBytes)
			}
			missing = row.Memory == nil
		case "filesystems":
			row.LeastFreeFilesystem = leastFree(s.Filesystems)
			missing = row.LeastFreeFilesystem == nil
		}
		// Errors can be per-path (filesystems:/data) or per-field (system:kernel).
		for key := range r.Errors {
			name, _, _ := strings.Cut(key, ":")
			if name == section {
				missing = true
				break
			}
		}
		if missing {
			row.Status = "partial"
			row.FailedSections = append(row.FailedSections, section)
		}
	}
	return row
}

// Compare unrounded fractions, ignoring mounts without a measurable capacity.
func leastFree(filesystems []status.Filesystem) *overviewSpace {
	var result *overviewSpace
	lowest := math.Inf(1)
	for _, fs := range filesystems {
		if fs.TotalBytes == 0 || fs.AvailableBytes > fs.TotalBytes || len(fs.Path) > 4096 {
			continue
		}
		fraction := float64(fs.AvailableBytes) / float64(fs.TotalBytes)
		if fraction < lowest {
			lowest = fraction
			result = space(fs.Path, fs.TotalBytes, fs.AvailableBytes)
		}
	}
	return result
}

func space(path string, total, available uint64) *overviewSpace {
	return &overviewSpace{Path: path, Total: total, Available: available, Percent: math.Round(10000*float64(available)/float64(total)) / 100}
}

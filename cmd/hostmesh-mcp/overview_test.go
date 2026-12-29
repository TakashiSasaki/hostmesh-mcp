package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type overviewReply struct {
	Summary struct {
		Total       int `json:"total"`
		OK          int `json:"ok"`
		Partial     int `json:"partial"`
		Unreachable int `json:"unreachable"`
		Skipped     int `json:"skipped"`
		Omitted     int `json:"omitted"`
		ElapsedMS   int `json:"elapsed_ms"`
	} `json:"summary"`
	Hosts []struct {
		ID            string             `json:"node_id"`
		Rank          int                `json:"rank"`
		ServerVersion string             `json:"server_version"`
		Route         status.Route       `json:"route"`
		Memory        *status.Memory     `json:"memory"`
		CPU           *float64           `json:"cpu_percent"`
		Filesystem    *status.Filesystem `json:"least_free_filesystem"`
		ErrorCode     string             `json:"error_code"`
	} `json:"hosts"`
}

func readOverview(t *testing.T, ctx context.Context, s *mcp.ClientSession, args any) overviewReply {
	t.Helper()
	var overview overviewReply
	if err := toolResult(ctx, s, "mesh_overview", args, &overview); err != nil {
		t.Fatal(err)
	}
	return overview
}

func TestMonitoringToolParity(t *testing.T) {
	run := startServeProcess(t, config{MCPListen: "127.0.0.1:0", Filesystems: []string{defaultFilesystemRoot()}})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var first []byte
	for _, transport := range []mcp.Transport{
		&mcp.CommandTransport{Command: appCommand(ctx, "stdio", "-state-dir", t.TempDir())},
		&mcp.StreamableClientTransport{Endpoint: run.mcp},
	} {
		client := mcp.NewClient(&mcp.Implementation{Name: "monitor-test", Version: "1"}, nil)
		session, err := client.Connect(ctx, transport, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		tools, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools.Tools {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Fatalf("%T advertised a write tool: %s", transport, tool.Name)
			}
		}
		raw, err := json.Marshal(tools.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if first != nil && !bytes.Equal(first, raw) {
			t.Fatal("different monitoring tools on HTTP and stdio")
		}
		first = raw
		overview := readOverview(t, ctx, session, map[string]any{})
		if len(overview.Hosts) != 1 {
			t.Fatalf("overview: %+v", overview)
		}
		h := overview.Hosts[0]
		if h.ID == "" || h.Route.Kind != "local" || h.CPU == nil || h.Memory == nil || h.Filesystem == nil || h.ServerVersion != strings.TrimSpace(versionFile) {
			t.Fatalf("%T missing live metrics: %+v", transport, h)
		}
		var sample status.Result
		if err := toolResult(ctx, session, "host_status", map[string]any{"sections": []string{"processes"}, "process_limit": 5}, &sample); err != nil {
			t.Fatal(err)
		}
		checkRankedProcesses(t, sample.Sections.Processes, "cpu", 5)
		for _, args := range []map[string]any{
			{"sections": []string{"memory"}, "process_limit": 1},
			{"sections": []string{"processes"}, "process_limit": 0},
			{"sections": []string{"processes"}, "process_sort": "bad"},
		} {
			bad, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "host_status", Arguments: args})
			if err != nil || !bad.IsError || !strings.Contains(bad.Content[0].(*mcp.TextContent).Text, "INVALID_ARGUMENT") {
				t.Fatalf("invalid process options: %+v %v", bad, err)
			}
		}
		invalid, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "mesh_overview", Arguments: map[string]any{"sections": []string{"processes"}}})
		if err != nil || !invalid.IsError || !strings.Contains(invalid.Content[0].(*mcp.TextContent).Text, "host_status") {
			t.Fatalf("expected host_status guidance: %+v, %v", invalid, err)
		}
	}
}

func checkRankedProcesses(t *testing.T, list *status.ProcessList, order string, limit int) {
	t.Helper()
	if list == nil || list.SortedBy != order || list.Total == 0 || len(list.Items) != min(limit, list.Total) || list.Truncated != (list.Total > limit) {
		t.Fatalf("invalid process list: %+v", list)
	}
	for i := 1; i < len(list.Items); i++ {
		prev, p := list.Items[i-1], list.Items[i]
		if order == "memory" && p.ResidentBytes != nil && (prev.ResidentBytes == nil || *prev.ResidentBytes < *p.ResidentBytes) {
			t.Fatal("processes not ordered by resident memory")
		}
		if order == "cpu" && p.CPUPercent != nil && (prev.CPUPercent == nil || *prev.CPUPercent < *p.CPUPercent) {
			t.Fatal("processes not ordered by CPU")
		}
	}
}

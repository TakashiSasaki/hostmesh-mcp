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
		OK          int `json:"ok"`
		Partial     int `json:"partial"`
		Unreachable int `json:"unreachable"`
	} `json:"summary"`
	Hosts []struct {
		ID            string             `json:"node_id"`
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
		invalid, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "mesh_overview", Arguments: map[string]any{"sections": []string{"processes"}}})
		if err != nil || !invalid.IsError || !strings.Contains(invalid.Content[0].(*mcp.TextContent).Text, "host_status") {
			t.Fatalf("expected host_status guidance: %+v, %v", invalid, err)
		}
	}
}

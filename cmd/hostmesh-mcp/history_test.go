package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func historyClient(t *testing.T, ctx context.Context, tr mcp.Transport) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "history-test", Version: "1"}, nil)
	s, err := client.Connect(ctx, tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func readHistorySamples(t *testing.T, ctx context.Context, s *mcp.ClientSession, target string, count int) status.Result {
	t.Helper()
	args := map[string]any{"sections": []string{"history"}}
	if target != "" {
		args["target"] = status.Target{ID: target}
	}
	for {
		var r status.Result
		err := toolResult(ctx, s, "host_status", args, &r)
		h := r.Sections.History
		if err == nil && h != nil && h.Samples != nil && len(h.Samples) >= count {
			if target != "" && r.Node.ID != target {
				t.Fatalf("history for wrong host: %+v", r.Node)
			}
			return r
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %d samples: %v, %+v", count, err, h)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// The relay and entry do not sample their own histories. This must not
// prevent a query reaching the one peer that explicitly enabled sampling.
func TestHistoryMonitoring(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	ca := newTestCA(t)
	cert := func() peerConfig { return ca.issue(t, uuid.NewString(), time.Now().Add(time.Hour)) }
	h := cert()
	h.Listen, h.Relay = "127.0.0.1:0", true
	hub := startServeProcess(t, config{MCPListen: "127.0.0.1:0", Peer: h})
	edge := func() peerConfig {
		p := cert()
		p.Seeds, p.TrustedRelays = []string{hub.peer}, []string{hub.id}
		return p
	}
	target := startServeProcess(t, config{History: true, Peer: edge()})
	entry := startServeProcess(t, config{MCPListen: "127.0.0.1:0", Peer: edge()})
	stdio := historyClient(t, ctx, &mcp.CommandTransport{Command: appCommand(ctx, "stdio", "-history", "-state-dir", t.TempDir())})
	web := historyClient(t, ctx, &mcp.StreamableClientTransport{Endpoint: entry.mcp})
	direct := historyClient(t, ctx, &mcp.StreamableClientTransport{Endpoint: hub.mcp})
	if !callServerConfig(t, stdio, false).History || callServerConfig(t, web, false).History {
		t.Fatal("server_config must reflect only the connected monitoring service")
	}
	if disabled := readHistorySamples(t, ctx, web, "", 0).Sections.History; disabled.Enabled || len(disabled.Samples) != 0 {
		t.Fatalf("sampling should be disabled: %+v", disabled)
	}
	var live status.Result
	if err := toolResult(ctx, stdio, "host_status", map[string]any{"sections": []string{"memory"}}, &live); err != nil || live.Sections.History != nil {
		t.Fatalf("history leaked into a live query: %v %+v", err, live)
	}
	local := readHistorySamples(t, ctx, stdio, "", 2)
	via := readHistorySamples(t, ctx, web, target.id, 2)
	fromHub := readHistorySamples(t, ctx, direct, target.id, 2)
	if via.Route.Kind != "relay" || via.Route.RelayID != hub.id || fromHub.Route.Kind != "direct" ||
		!via.Sections.History.Samples[0].ObservedAt.Equal(fromHub.Sections.History.Samples[0].ObservedAt) {
		t.Fatalf("target history differs across routes: %+v %+v", via, fromHub)
	}
	for _, result := range []status.Result{local, via, fromHub} {
		history := result.Sections.History
		first, second := history.Samples[0], history.Samples[1]
		if !history.Enabled || first.Missing["cpu"] != "warming_up" || first.CPU != nil ||
			second.CPU == nil || second.CPU.SampleWindowMS <= 0 || second.CPU.UsagePercent < 0 || second.CPU.UsagePercent > 100 ||
			second.Memory == nil || second.Memory.TotalBytes == 0 || second.Memory.AvailableBytes > second.Memory.TotalBytes ||
			!first.ObservedAt.Before(second.ObservedAt) || second.ObservedAt.After(result.ObservedAt) {
			t.Fatalf("unexpected native history: %+v", history)
		}
	}
}

// Run with HOSTMESH_MCP_PREVIOUS_BINARY pointing at v0.0.43.
func TestHistoryLegacyPath(t *testing.T) {
	old := os.Getenv("HOSTMESH_MCP_PREVIOUS_BINARY")
	if old == "" {
		t.Skip("supply the v0.0.43 executable to exercise an older relay and target")
	}
	out, err := exec.CommandContext(t.Context(), old, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "0.0.43" {
		t.Skip("history compatibility fixture is v0.0.43")
	}
	for _, legacyRelay := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		h := config{Peer: peerConfig{Listen: "127.0.0.1:0", Relay: true}}
		var hub, target readyProcess
		if legacyRelay {
			hub = startServeBinary(t, h, old, "0.0.43")
		} else {
			hub = startServeProcess(t, h)
		}
		edge := peerConfig{Seeds: []string{hub.peer}, TrustedRelays: []string{hub.id}}
		entry := startServeProcess(t, config{MCPListen: "127.0.0.1:0", Peer: edge})
		if legacyRelay {
			target = startServeProcess(t, config{History: true, Peer: edge})
		} else {
			target = startServeBinary(t, config{Peer: edge}, old, "0.0.43")
		}
		web := historyClient(t, ctx, &mcp.StreamableClientTransport{Endpoint: entry.mcp})
		args := map[string]any{"target": status.Target{ID: target.id}, "sections": []string{"memory"}}
		var live status.Result
		for toolResult(ctx, web, "host_status", args, &live) != nil && ctx.Err() == nil {
			time.Sleep(25 * time.Millisecond)
		}
		if live.Sections.Memory == nil || live.Route.Kind != "relay" {
			t.Fatal("live fallback failed")
		}
		args["sections"] = []string{"memory", "history"}
		r, err := web.CallTool(ctx, &mcp.CallToolParams{Name: "host_status", Arguments: args})
		if err != nil || !r.IsError || len(r.Content) == 0 || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "UNSUPPORTED_SECTION") {
			t.Fatalf("legacyRelay=%t: expected explicit unsupported response, got %v %v", legacyRelay, r, err)
		}
		cancel()
	}
}

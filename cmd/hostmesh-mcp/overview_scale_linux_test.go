package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Opt in separately from the in-memory mesh tests. This starts 100 independent
// processes on loopback, with one listener and 99 outbound-only peers.
func TestTCPOverview100(t *testing.T) {
	if os.Getenv("HOSTMESH_MCP_TCP_SCALE_TEST") != "1" {
		t.Skip("set HOSTMESH_MCP_TCP_SCALE_TEST=1 on a Linux host with room for 100 processes")
	}
	t.Setenv("GOMAXPROCS", "2")
	previous := os.Getenv("HOSTMESH_MCP_PREVIOUS_BINARY")
	version := strings.TrimSpace(versionFile)
	oldVersion := version
	if previous != "" {
		out, err := exec.CommandContext(t.Context(), previous, "version").Output()
		if err != nil {
			t.Fatal(err)
		}
		oldVersion = strings.TrimSpace(string(out))
	}
	for _, mode := range []string{"plaintext", "mtls"} {
		t.Run(mode, func(t *testing.T) {
			ca := newTestCA(t)
			newPeer := func() peerConfig {
				if mode == "mtls" {
					return ca.issue(t, uuid.NewString(), time.Now().Add(30*time.Minute))
				}
				return peerConfig{}
			}
			start := time.Now()
			hub := newPeer()
			hub.Listen, hub.Relay = "127.0.0.1:0", true
			relay := startServeProcess(t, config{Peer: hub, Filesystems: []string{defaultFilesystemRoot()}})
			edge := func() config {
				p := newPeer()
				p.Seeds = []string{relay.peer}
				p.TrustedRelays = []string{relay.id}
				return config{Peer: p, Filesystems: []string{defaultFilesystemRoot()}}
			}
			entry := edge()
			entry.MCPListen = "127.0.0.1:0"
			local := startServeProcess(t, entry)
			expected := map[string]string{local.id: version, relay.id: version}
			var stop []readyProcess
			for i := range 98 {
				binary, want := "", version
				if i%2 == 0 {
					binary, want = previous, oldVersion
				}
				p := startServeBinary(t, edge(), binary, want)
				expected[p.id] = want
				if i < 10 {
					stop = append(stop, p)
				}
			}
			client := mcp.NewClient(&mcp.Implementation{Name: "tcp-scale", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: local.mcp}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			waitConnected := func(want int) {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
				defer cancel()
				for {
					var list struct {
						Hosts []status.Host `json:"hosts"`
					}
					if err := toolResult(ctx, session, "host_list", map[string]any{}, &list); err != nil {
						t.Fatal(err)
					}
					connected := 0
					for _, h := range list.Hosts {
						if h.Connection == "connected" {
							connected++
						}
					}
					if len(list.Hosts) == 100 && connected == want {
						return
					}
					select {
					case <-time.After(100 * time.Millisecond):
					case <-ctx.Done():
						t.Fatalf("%d known hosts, %d connected, want %d", len(list.Hosts), connected, want)
					}
				}
			}
			waitConnected(100)
			t.Logf("all 100 processes ready in %s", time.Since(start))
			all := readOverview(t, t.Context(), session, map[string]any{})
			t.Logf("default: %+v", all.Summary)
			if len(all.Hosts) != 100 || all.Summary.OK != 100 {
				t.Fatalf("expected all live samples: %+v", all.Summary)
			}
			for _, h := range all.Hosts {
				route := status.Route{Kind: "relay", RelayID: relay.id}
				switch h.ID {
				case local.id:
					route = status.Route{Kind: "local"}
				case relay.id:
					route = status.Route{Kind: "direct"}
				}
				if h.Route != route || h.CPU == nil || h.Memory == nil || h.Filesystem == nil || h.ServerVersion == "" || h.ServerVersion != expected[h.ID] {
					t.Fatalf("unexpected sample: %+v", h)
				}
				delete(expected, h.ID)
			}
			for _, p := range stop {
				if err := p.process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			waitConnected(90)
			for _, connectedOnly := range []bool{false, true} {
				got := readOverview(t, t.Context(), session, map[string]any{
					"sections": []string{"memory"}, "top": map[string]any{"by": "memory", "count": 5}, "connected_only": connectedOnly,
				})
				t.Logf("after 10 stops, connected_only=%v: %+v", connectedOnly, got.Summary)
				offline := 10
				if connectedOnly {
					offline = 0
				}
				s := got.Summary
				if s.Total != 90+offline || s.OK != 90 || s.Skipped != 10-offline || s.Unreachable != offline || s.Omitted != 85 || len(got.Hosts) != 5+offline {
					t.Fatalf("wrong filtering: %+v", s)
				}
				for i, h := range got.Hosts {
					if i < 5 && (h.Rank != i+1 || h.Memory == nil) || i >= 5 && (h.Rank != 0 || h.ErrorCode != "UNREACHABLE") {
						t.Fatalf("wrong rank or missing offline row: %+v", h)
					}
				}
			}
		})
	}
}

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServiceConfiguration(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "peer.json")
	if err := os.WriteFile(cfg, []byte(`{"services":["*.service"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"config", "check", "-config", cfg},
		{"stdio", "-state-dir", filepath.Join(dir, "test"), "-service", "*.service"},
		{"stdio", "-state-dir", filepath.Join(dir, "test"), "-service", "test.service", "-service", "test.service"},
	} {
		b, err := appCommand(t.Context(), args...).CombinedOutput()
		if err == nil || !strings.Contains(string(b), "services[") {
			t.Fatalf("invalid allowlist: %q %v", b, err)
		}
	}
}

func visibleService(t *testing.T) string {
	t.Helper()
	switch runtime.GOOS {
	case "linux":
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			t.Skip("no systemd system manager")
		}
		return "systemd-journald.service"
	case "windows":
		return "EventLog"
	case "darwin":
		out, err := exec.CommandContext(t.Context(), "/bin/launchctl", "list").Output()
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) == 3 && strings.HasPrefix(f[2], "com.apple.") && status.ValidateServices([]string{f[2]}) == nil {
				return f[2]
			}
		}
	}
	t.Fatal("no visible service for native test")
	return ""
}

// A local allowlist is enforced at the collector, including after a relay.
func TestConfiguredServiceStatus(t *testing.T) {
	names := []string{visibleService(t), "hostmesh-absent-" + uuid.NewString() + ".service"}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ca := newTestCA(t)
	cert := func() peerConfig { return ca.issue(t, uuid.NewString(), time.Now().Add(time.Hour)) }
	h := cert()
	h.Listen, h.Relay = "127.0.0.1:0", true
	hub := startServeProcess(t, config{Peer: h})
	edge := func() peerConfig {
		c := cert()
		c.Seeds = []string{hub.peer}
		c.TrustedRelays = []string{hub.id}
		return c
	}
	b := startServeProcess(t, config{Peer: edge(), Services: names})
	a := startServeProcess(t, config{Peer: edge(), MCPListen: "127.0.0.1:0"})
	for _, tr := range []mcp.Transport{
		&mcp.CommandTransport{Command: appCommand(ctx, "stdio", "-state-dir", t.TempDir(), "-service", names[0], "-service", names[1])},
		&mcp.StreamableClientTransport{Endpoint: a.mcp},
	} {
		client := mcp.NewClient(&mcp.Implementation{Name: "service-test", Version: "1"}, nil)
		s, err := client.Connect(ctx, tr, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		local := callServerConfig(t, s, false)
		args := map[string]any{"sections": []string{"services"}}
		var got status.Result
		if _, http := tr.(*mcp.StreamableClientTransport); http {
			if len(local.Services) != 0 {
				t.Fatalf("remote configuration leaked into local settings: %v", local.Services)
			}
			if err := toolResult(ctx, s, "host_status", args, &got); err != nil || got.Sections.Services == nil || got.Sections.Services.Configured || len(got.Sections.Services.Items) != 0 {
				t.Fatalf("local service monitoring should be disabled: %+v %v", got.Sections.Services, err)
			}
			for {
				var list struct {
					Hosts []status.Host `json:"hosts"`
				}
				if err := toolResult(ctx, s, "host_list", map[string]any{}, &list); err != nil {
					t.Fatal(err)
				}
				if slices.ContainsFunc(list.Hosts, func(node status.Host) bool { return node.ID == b.id && node.Connection == "connected" }) {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("no service route")
				case <-time.After(25 * time.Millisecond):
				}
			}
			args["target"] = status.Target{ID: b.id}
		} else if !slices.Equal(local.Services, names) {
			t.Fatalf("stdio allowlist: %v", local.Services)
		}
		got = status.Result{}
		if err := toolResult(ctx, s, "host_status", args, &got); err != nil {
			t.Fatal(err)
		}
		if args["target"] != nil && (got.Node.ID != b.id || got.Route.Kind != "relay" || got.Route.RelayID != hub.id) {
			t.Fatalf("unexpected route: %+v", got.Route)
		}
		list := got.Sections.Services
		if list == nil || !list.Configured || len(list.Items) != 2 || list.Items[0].Name != names[0] || list.Items[1].Name != names[1] || list.Items[1].State != "missing" || !slices.Contains([]string{"active", "inactive", "transitioning"}, list.Items[0].State) {
			t.Fatalf("%T unexpected services: %+v %v", tr, list, got.Errors)
		}
		args["service_names"] = []string{"another.service"}
		r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "host_status", Arguments: args})
		if err == nil && !r.IsError {
			t.Fatal("service names are not MCP inputs")
		}
	}
}

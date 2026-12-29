package state

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/google/uuid"
)

func TestDirectoryAddresses(t *testing.T) {
	var addrs []net.Addr
	add := func(cidr string) {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		addrs = append(addrs, network)
	}
	for _, cidr := range []string{"127.0.0.1/8", "::1/128", "fe80::1/64", "169.254.1.1/16",
		"100.100.0.60/32", "192.0.2.60/24", "192.0.2.60/32", "fd00::60/64"} {
		add(cidr)
	}
	endpoints := []string{"192.0.2.60:7443", "100.100.0.60:7443", "[fd00::60]:7443", "203.0.113.1:7443", "vpn.example:7443"}
	local := []string{"100.100.0.60", "192.0.2.60", "fd00::60"}
	if got := directoryAddresses(addrs, endpoints); !slices.Equal(got, local) {
		t.Fatalf("local addresses = %v", got)
	}
	var other []string
	for i := 1; i <= status.MaxNodeAddresses+1; i++ {
		ip := fmt.Sprintf("10.0.0.%d", i)
		other = append(other, ip)
		add(ip + "/32")
	}
	slices.Sort(other)
	want := slices.Concat(other[:status.MaxNodeAddresses-len(local)], local)
	for range 2 {
		got := directoryAddresses(addrs, endpoints)
		if !slices.Equal(got, want) {
			t.Fatalf("bounded addresses = %v, want %v", got, want)
		}
		slices.Reverse(addrs)
	}
}

func TestStorePersistsIdentityAndRejectsOlderRecord(t *testing.T) {
	d := t.TempDir()
	local := status.Node{Hostname: "local", OS: "linux"}
	s, err := Open(d, local)
	if err != nil {
		t.Fatal(err)
	}
	self := s.Self()
	r := status.Node{ID: uuid.NewString(), Hostname: "remote", OS: "linux", Revision: 3}
	if changed, _, err := s.Merge([]status.Node{r}); !changed || err != nil {
		t.Fatalf("merge = %v, %v", changed, err)
	}
	old := r
	old.Revision, old.Hostname = 2, "old"
	if changed, _, err := s.Merge([]status.Node{old}); changed || err != nil {
		t.Fatalf("stale merge = %v, %v", changed, err)
	}
	r.Hostname = "conflicting"
	if changed, conflicts, err := s.Merge([]status.Node{r}); changed || len(conflicts) != 1 || err != nil {
		t.Fatalf("conflicting merge = %v, %v, %v", changed, conflicts, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	local.Hostname = "renamed"
	s, err = Open(d, local)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.Self(); got.ID != self.ID || got.Revision != self.Revision+1 || got.Hostname != "renamed" {
		t.Fatalf("wrong reloaded self: %+v", got)
	}
	for _, n := range s.Nodes() {
		if n.ID == r.ID && n.Hostname == "remote" && n.Revision == 3 {
			return
		}
	}
	t.Fatal("remote record was not preserved")
}

func TestCorruptStateDoesNotCreateNewIdentity(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "state.json")
	if err := os.WriteFile(p, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(d, status.Node{Hostname: "local", OS: "linux"}); err == nil {
		s.Close()
		t.Fatal("corrupt state accepted")
	}
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "{broken" {
		t.Fatalf("state overwritten: %q, %v", b, err)
	}
}

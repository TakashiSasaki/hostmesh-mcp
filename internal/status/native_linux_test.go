//go:build linux

package status

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryRestrictedProc(t *testing.T) {
	// Exercise the native readers with a restricted procfs view. A missing
	// /proc/stat can return an empty CPU slice with a nil error.
	dir := t.TempDir()
	t.Setenv("HOST_PROC", dir)
	first := readHistory(t.Context())
	if first.times != nil || first.memory != nil {
		t.Fatal("missing statistics were treated as usable")
	}
	meminfo := filepath.Join(dir, "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal: 100 kB\nMemAvailable: 42 kB\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second := readHistory(t.Context())
	if second.times != nil || second.memory == nil || second.memory.AvailableBytes != 42*1024 {
		t.Fatalf("memory-only reading: %+v", second)
	}
	if err := os.Remove(meminfo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte("cpu  10 0 0 90 0 0 0 0 0 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	third := readHistory(t.Context())
	if third.times == nil || third.memory != nil {
		t.Fatalf("CPU-only reading: %+v", third)
	}
	h := &historyBuffer{}
	h.record(historyReading{}, first)
	h.record(first, second)
	h.record(second, third)
	data, err := json.Marshal(h.snapshot())
	if err != nil || strings.Contains(string(data), dir) || !strings.Contains(string(data), "unavailable") {
		t.Fatalf("missing data or OS path disclosure: %s, %v", data, err)
	}
}

func TestNativePartialAndTotalFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	collect := Native(t.Context(), []string{missing}, nil, "test", false)
	node := Node{OS: "linux"}

	got, err := collect(t.Context(), node, Query{Sections: []string{"system", "filesystems"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Sections.System == nil || len(got.Sections.Filesystems) != 0 || got.Errors["filesystems"] == "" ||
		got.Errors["filesystems:"+missing] == "" {
		t.Fatalf("unexpected partial result: %+v", got)
	}

	_, err = collect(t.Context(), node, Query{Sections: []string{"filesystems"}})
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "COLLECTION_FAILED" {
		t.Fatalf("want COLLECTION_FAILED, got %v", err)
	}
}

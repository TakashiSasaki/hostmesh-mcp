package status

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSystemdStates(t *testing.T) {
	input := `Result=exit-code
NRestarts=23
Id=actual.service
Names=actual.service alias.service
LoadState=loaded
ActiveState=failed
SubState=failed
Environment=SECRET

Id=absent.service
LoadState=not-found
ActiveState=inactive
SubState=dead

Id=busy.service
ActiveState=activating
SubState=auto-restart

Id=live.service
LoadState=not-found
ActiveState=active
SubState=running
NRestarts=0

Id=odd.service
ActiveState=unexpected

Id=unused.service
ActiveState=active
`
	names := []string{"alias.service", "live.service", "busy.service", "absent.service", "unknown.service", "odd.service"}
	rows := parseSystemdServices(names, input)
	if len(rows) != len(names) {
		t.Fatal(rows)
	}
	for i, state := range []string{"failed", "active", "transitioning", "missing", "unknown", "unknown"} {
		if rows[i].Name != names[i] || rows[i].State != state {
			t.Errorf("wrong row %d: %+v", i, rows[i])
		}
	}
	if rows[0].Restarts == nil || *rows[0].Restarts != 23 || rows[0].Result != "exit-code" || rows[1].Restarts == nil || *rows[1].Restarts != 0 || rows[2].SubState != "auto-restart" || rows[4].ErrorCode != "NO_STATUS" || rows[5].ErrorCode != "UNKNOWN_STATE" {
		t.Fatalf("unexpected details: %+v", rows)
	}
	out, _ := json.Marshal(rows)
	for _, private := range []string{"actual.service", "unused.service", "SECRET"} {
		if strings.Contains(string(out), private) {
			t.Fatal("unconfigured data in output")
		}
	}
}

func TestServiceCommandBound(t *testing.T) {
	var dst serviceOutput
	if _, err := dst.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Write([]byte("x")); err == nil {
		t.Fatal("accepted more than 1 MiB")
	}
}

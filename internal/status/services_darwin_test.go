package status

import "testing"

func TestLaunchdStates(t *testing.T) {
	names := []string{"org.example.live", "org.example.idle", "org.example.missing", "org.example.error"}
	output := "PID\tStatus\tLabel\n-\t-15\torg.example.idle\n4\t0\torg.example.live\n?\t?\torg.example.error\n983\t0\tprivate\n"
	rows, err := parseLaunchdServices(names, output)
	if err != nil || len(rows) != 4 || rows[0].Name != names[0] || rows[0].State != "active" || rows[1].State != "inactive" || rows[1].LastExitCode == nil || *rows[1].LastExitCode != -15 || rows[2].State != "missing" || rows[3].State != "unknown" {
		t.Fatalf("launchd rows: %+v %v", rows, err)
	}
	if _, err := parseLaunchdServices(names, "invalid header\n"); err == nil {
		t.Fatal("unknown table must not report every job missing")
	}
}

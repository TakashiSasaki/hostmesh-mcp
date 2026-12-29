package status

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsServiceStates(t *testing.T) {
	for _, tc := range []struct {
		state, code uint32
		want        string
	}{
		{windows.SERVICE_RUNNING, 0, "active"},
		{windows.SERVICE_STOPPED, 0, "inactive"},
		{windows.SERVICE_STOPPED, 1067, "failed"},
		{windows.SERVICE_PAUSED, 0, "paused"},
		{windows.SERVICE_START_PENDING, 0, "transitioning"},
		{12345, 0, "unknown"},
	} {
		s := windowsServiceState("Example", windows.SERVICE_STATUS_PROCESS{CurrentState: tc.state, Win32ExitCode: tc.code})
		if s.State != tc.want || tc.state == windows.SERVICE_STOPPED && (s.LastExitCode == nil || *s.LastExitCode != int64(tc.code)) {
			t.Fatalf("wrong state: %+v", s)
		}
	}
	never := windowsServiceState("Example", windows.SERVICE_STATUS_PROCESS{CurrentState: windows.SERVICE_STOPPED, Win32ExitCode: uint32(windows.ERROR_SERVICE_NEVER_STARTED)})
	if never.State != "inactive" || never.LastExitCode != nil {
		t.Fatalf("never-started service misreported: %+v", never)
	}
	if s := windowsServiceError("Example", windows.ERROR_ACCESS_DENIED); s.State != "unknown" || s.ErrorCode != "ACCESS_DENIED" {
		t.Fatalf("access denied: %+v", s)
	}
	if s := windowsServiceError("Example", windows.ERROR_SERVICE_DOES_NOT_EXIST); s.State != "missing" {
		t.Fatalf("missing: %+v", s)
	}
}

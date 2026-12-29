package status

import (
	"context"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

const serviceManager = "windows_scm"
const serviceNameHint = "an exact Windows service name, not a display name"

func readServiceStates(ctx context.Context, names []string) ([]ServiceState, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, errors.New("cannot connect to the local Windows Service Control Manager")
	}
	defer windows.CloseServiceHandle(manager)
	rows := make([]ServiceState, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows = append(rows, readWindowsService(manager, name))
	}
	return rows, nil
}

func readWindowsService(manager windows.Handle, name string) ServiceState {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return unknownService(name, "INVALID_NAME")
	}
	h, err := windows.OpenService(manager, ptr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return windowsServiceError(name, err)
	}
	defer windows.CloseServiceHandle(h)
	var s windows.SERVICE_STATUS_PROCESS
	var needed uint32
	if err = windows.QueryServiceStatusEx(h, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&s)), uint32(unsafe.Sizeof(s)), &needed); err != nil {
		return windowsServiceError(name, err)
	}
	return windowsServiceState(name, s)
}

func windowsServiceError(name string, err error) ServiceState {
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return ServiceState{Name: name, State: "missing"}
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return unknownService(name, "ACCESS_DENIED")
	default:
		return unknownService(name, "QUERY_FAILED")
	}
}

func windowsServiceState(name string, s windows.SERVICE_STATUS_PROCESS) ServiceState {
	row := ServiceState{Name: name}
	switch s.CurrentState {
	case windows.SERVICE_RUNNING:
		row.State = "active"
	case windows.SERVICE_PAUSED:
		row.State = "paused"
	case windows.SERVICE_START_PENDING, windows.SERVICE_STOP_PENDING, windows.SERVICE_CONTINUE_PENDING, windows.SERVICE_PAUSE_PENDING:
		row.State = "transitioning"
	case windows.SERVICE_STOPPED:
		row.State = "inactive"
		// A demand-start service may not have run since boot.
		if s.Win32ExitCode == uint32(windows.ERROR_SERVICE_NEVER_STARTED) {
			return row
		}
		code := int64(s.Win32ExitCode)
		row.LastExitCode = &code
		if code != 0 {
			row.State = "failed"
		}
	default:
		return unknownService(name, "UNKNOWN_STATE")
	}
	return row
}

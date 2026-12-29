package status

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
)

const maxServices = 16

// Names are configured locally at startup. A status Query never carries names.
type ServiceList struct {
	Manager    string         `json:"manager" jsonschema:"systemd, windows_scm or launchd (current domain)"`
	Configured bool           `json:"configured" jsonschema:"False means service monitoring is disabled. No manager was queried."`
	Items      []ServiceState `json:"items"`
}

type ServiceState struct {
	Name         string  `json:"name"`
	State        string  `json:"state" jsonschema:"active, inactive, failed, transitioning, paused, missing or unknown. Inactive may be normal for an on-demand service."`
	SubState     string  `json:"sub_state,omitempty" jsonschema:"systemd substate when available"`
	Result       string  `json:"result,omitempty" jsonschema:"systemd last service result, independent of the current state"`
	Restarts     *uint64 `json:"restarts,omitempty" jsonschema:"systemd NRestarts counter, not a restart rate"`
	LastExitCode *int64  `json:"last_exit_code,omitempty" jsonschema:"Windows service Win32 exit code when stopped or launchd last exit status"`
	ErrorCode    string  `json:"error_code,omitempty" jsonschema:"Why state is unknown. Never treat a query error as a stopped service."`
}

func ValidateServices(names []string) error {
	if len(names) > maxServices {
		return fmt.Errorf("services: configure at most %d service names", maxServices)
	}
	seen := make(map[string]bool, len(names))
	for i, name := range names {
		if !validServiceName(name) {
			return fmt.Errorf("services[%d]: expected %s (1 to 255 bytes, no patterns or paths)", i, serviceNameHint)
		}
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToLower(name)
		}
		if seen[key] {
			return fmt.Errorf("services[%d]: duplicate service name", i)
		}
		seen[key] = true
	}
	return nil
}

func validServiceName(name string) bool {
	if name == "" || len(name) > 255 || name[0] == '-' || strings.TrimSpace(name) != name || name == "." || name == ".." {
		return false
	}
	if runtime.GOOS == "linux" {
		stem, ok := strings.CutSuffix(name, ".service")
		unit, instance, template := strings.Cut(stem, "@")
		if !ok || unit == "" || template && instance == "" {
			return false
		}
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("_.@:-", r):
		case runtime.GOOS == "windows" && r == ' ':
		default:
			return false
		}
	}
	return true
}

type serviceMonitor struct {
	names []string
	mu    sync.Mutex
}

func (m *serviceMonitor) collect(ctx context.Context, diagnostics map[string]string) (*ServiceList, error) {
	list := &ServiceList{Manager: serviceManager, Configured: len(m.names) > 0, Items: []ServiceState{}}
	if !list.Configured {
		return list, nil
	}
	// Limit concurrent probes even if many peers request the section at once.
	if !m.mu.TryLock() {
		return nil, errors.New("service status collection is busy")
	}
	defer m.mu.Unlock()
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := readServiceStates(probe, m.names)
	if probe.Err() != nil {
		return nil, probe.Err()
	}
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ErrorCode != "" {
			diagnostics["services:"+row.Name] = row.ErrorCode
		}
	}
	list.Items = rows
	return list, nil
}

func unknownService(name, code string) ServiceState {
	return ServiceState{Name: name, State: "unknown", ErrorCode: code}
}

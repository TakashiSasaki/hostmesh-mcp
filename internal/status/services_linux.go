package status

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
)

const serviceManager = "systemd"
const serviceNameHint = "an exact systemd system unit name ending in .service, including the instance for templates such as worker@1.service"

func readServiceStates(ctx context.Context, names []string) ([]ServiceState, error) {
	args := append([]string{"--system", "--no-pager", "--no-ask-password", "show", "--property=Id,Names,LoadState,ActiveState,SubState,NRestarts,Result", "--"}, names...)
	out, err := serviceCommand(ctx, "/usr/bin/systemctl", args...)
	if errors.Is(err, os.ErrNotExist) {
		out, err = serviceCommand(ctx, "/bin/systemctl", args...)
	}
	if err != nil {
		return nil, errors.New("cannot read systemd services; check that systemctl and the local system manager are available")
	}
	return parseSystemdServices(names, out), nil
}

// Match names, including unit aliases, instead of relying on block order.
func parseSystemdServices(names []string, out string) []ServiceState {
	found := make(map[string]ServiceState)
	for block := range strings.SplitSeq(out, "\n\n") {
		fields := map[string]string{}
		for line := range strings.SplitSeq(block, "\n") {
			if key, value, ok := strings.Cut(line, "="); ok {
				fields[key] = value
			}
		}
		row := systemdState(fields)
		for alias := range strings.FieldsSeq(fields["Id"] + " " + fields["Names"]) {
			found[alias] = row
		}
	}
	rows := make([]ServiceState, 0, len(names))
	for _, name := range names {
		r, ok := found[name]
		if !ok {
			r = unknownService(name, "NO_STATUS")
		}
		r.Name = name
		rows = append(rows, r)
	}
	return rows
}

func systemdState(fields map[string]string) ServiceState {
	// A service may be active after its unit file was removed.
	row := ServiceState{}
	switch active := fields["ActiveState"]; active {
	case "active", "failed":
		row.State = active
	case "inactive":
		if fields["LoadState"] == "not-found" {
			return ServiceState{State: "missing"}
		}
		row.State = "inactive"
	case "activating", "deactivating", "reloading", "refreshing", "maintenance":
		row.State = "transitioning"
	default:
		return unknownService("", "UNKNOWN_STATE")
	}
	row.SubState = systemdToken(fields["SubState"])
	row.Result = systemdToken(fields["Result"])
	if count, err := strconv.ParseUint(fields["NRestarts"], 10, 64); err == nil {
		row.Restarts = &count
	}
	return row
}

func systemdToken(s string) string {
	if len(s) > 48 {
		return ""
	}
	for _, ch := range s {
		if ch != '-' && (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') {
			return ""
		}
	}
	return s
}

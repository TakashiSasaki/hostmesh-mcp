package status

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

const serviceManager = "launchd"
const serviceNameHint = "an exact launchd label in the current domain"

func readServiceStates(ctx context.Context, names []string) ([]ServiceState, error) {
	// list without a label returns only PID, last status, label. A per-job
	// print can include arguments, environment variables and other private data.
	out, err := serviceCommand(ctx, "/bin/launchctl", "list")
	if err != nil {
		return nil, errors.New("cannot read launchd jobs in the current domain")
	}
	return parseLaunchdServices(names, out)
}

func parseLaunchdServices(names []string, out string) ([]ServiceState, error) {
	header, body, ok := strings.Cut(out, "\n")
	if !ok || strings.Join(strings.Fields(header), " ") != "PID Status Label" {
		return nil, errors.New("unrecognized launchctl job table")
	}
	index := make(map[string]int, len(names))
	rows := make([]ServiceState, len(names))
	for i, name := range names {
		index[name] = i
		rows[i] = ServiceState{Name: name, State: "missing"}
	}
	for line := range strings.SplitSeq(body, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		i, selected := index[f[2]]
		if !selected {
			continue
		}
		row := &rows[i]
		if f[0] == "-" {
			// An idle on-demand job is not necessarily a failure.
			row.State = "inactive"
		} else if pid, err := strconv.ParseInt(f[0], 10, 32); err == nil && pid > 0 {
			row.State = "active"
		} else {
			*row = unknownService(row.Name, "UNKNOWN_STATE")
		}
		if code, err := strconv.ParseInt(f[1], 10, 32); err == nil {
			row.LastExitCode = &code
		}
	}
	return rows, nil
}

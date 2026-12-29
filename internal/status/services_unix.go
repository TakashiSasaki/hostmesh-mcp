//go:build linux || darwin

package status

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"
)

// Capture only bounded stdout. Never include command output or inherited
// service-manager overrides (e.g. remote bus addresses) in monitoring results.
type serviceOutput struct {
	data bytes.Buffer
}

func (w *serviceOutput) Write(p []byte) (int, error) {
	if len(p) > (1<<20)-w.data.Len() {
		return 0, errors.New("service status output exceeds 1 MiB")
	}
	return w.data.Write(p)
}

func serviceCommand(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	cmd.WaitDelay = 250 * time.Millisecond
	var out serviceOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.data.String(), nil
}

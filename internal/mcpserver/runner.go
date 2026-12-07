package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ProcessRunner executes this binary with fixed argument arrays, never a shell.
// Subprocesses isolate Cobra's package-level state between concurrent clients.
func ProcessRunner(executable string) Runner {
	return func(ctx context.Context, args ...string) (json.RawMessage, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, append(args, "--json")...)
		cmd.Env = append(os.Environ(), "HOMEYCTL_NO_UPDATE_CHECK=1", "NO_COLOR=1")
		var stdout, stderr limitedBuffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if err != nil {
			return nil, fmt.Errorf("homeyctl failed (%v): %s\n%s", err, stderr.String(), stdout.String())
		}
		if stdout.exceeded || stderr.exceeded {
			return nil, fmt.Errorf("command output exceeded 8 MiB; use a more specific query")
		}
		if !json.Valid(stdout.Bytes()) {
			return nil, fmt.Errorf("homeyctl returned invalid JSON: %s", strings.TrimSpace(stderr.String()))
		}
		return append(json.RawMessage(nil), stdout.Bytes()...), nil
	}
}

type limitedBuffer struct {
	buffer   bytes.Buffer
	exceeded bool
}

func (b *limitedBuffer) Bytes() []byte  { return b.buffer.Bytes() }
func (b *limitedBuffer) String() string { return b.buffer.String() }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (8 << 20) - b.buffer.Len()
	if n > remaining {
		p = p[:remaining]
		b.exceeded = true
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

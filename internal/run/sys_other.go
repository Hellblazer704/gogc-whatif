//go:build !linux

package run

import (
	"context"
	"os"
	"os/exec"
	"runtime"
)

// Memory is only measured on Linux. Elsewhere predictions cover the heap but
// not the resident set.

func ownGroup(*exec.Cmd)     {}
func kill(cmd *exec.Cmd)     { cmd.Process.Kill() }
func (m *memory) sample(int) {}
func treeCPU(int) float64    { return 0 }
func askToStop(cmd *exec.Cmd) {
	if runtime.GOOS == "windows" || cmd.Process.Signal(os.Interrupt) != nil {
		cmd.Process.Kill()
	}
}

func shell(ctx context.Context, line string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd", "/C", line)
	}
	return exec.CommandContext(ctx, "sh", "-c", line)
}

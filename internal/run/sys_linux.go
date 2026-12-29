package run

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func ownGroup(cmd *exec.Cmd)  { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func askToStop(cmd *exec.Cmd) { syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
func kill(cmd *exec.Cmd)      { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

func shell(ctx context.Context, line string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", line)
}

// sample reads the memory of the largest process in the tree under pid, so a
// program started through a wrapper script is still measured.
func (m *memory) sample(pid int) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(line, "VmRSS:"):
			m.rss = max(m.rss, kib(line))
		case strings.HasPrefix(line, "RssAnon:"):
			m.anon = max(m.anon, kib(line))
		}
	}
	for _, c := range children(pid) {
		m.sample(c)
	}
}

func children(pid int) (out []int) {
	p := strconv.Itoa(pid)
	tasks, err := os.ReadDir("/proc/" + p + "/task")
	if err != nil {
		return nil
	}
	for _, t := range tasks {
		b, err := os.ReadFile("/proc/" + p + "/task/" + t.Name() + "/children")
		if err != nil {
			continue
		}
		for _, f := range strings.Fields(string(b)) {
			if n, err := strconv.Atoi(f); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

func kib(line string) int64 {
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0
	}
	n, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return 0
	}
	return n << 10
}

// treeCPU is the CPU time used so far by pid and its children, in seconds.
func treeCPU(pid int) float64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	// The name field may contain spaces; the numbers start after the last ')'.
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	total := 0.0
	if len(f) > 14 {
		for _, x := range f[11:15] { // utime, stime and those of reaped children
			n, _ := strconv.ParseFloat(x, 64)
			total += n / 100 // USER_HZ is 100 on every Linux Go supports
		}
	}
	for _, c := range children(pid) {
		total += treeCPU(c)
	}
	return total
}

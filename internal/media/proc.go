package media

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// procWaitDelay bounds how long a finished or killed child's pipes may stay
// open (a grandchild holding them) before its group is killed.
const procWaitDelay = 2 * time.Second

// ErrOverflow is a child that printed more than its stdout cap.
var ErrOverflow = errors.New("output too large")

// fenceError is a CPU list that could not be applied to a child.
type fenceError struct{ msg string }

func (e *fenceError) Error() string { return e.msg }

// procSpec is one child: explicit argv (never a shell), environment and
// working directory, stdout capped, stderr kept as a bounded tail.
type procSpec struct {
	argv      []string
	env       []string
	dir       string
	cpus      []int // fence; nil runs plain
	fence     bool  // nice 10 and I/O level 7 even without cpus
	stdin     []byte
	stdoutCap int
	stderrCap int
}

type procResult struct {
	stdout   []byte
	stderr   []byte
	exitCode int
}

// runProc runs one child in its own process group until it exits or ctx
// ends. On ctx's end, a stdout overrun or pipes left open past
// procWaitDelay, the whole group is killed. It returns ctx's error on its
// end, ErrOverflow on an overrun, a *fenceError, or the start error; a
// non-zero exit is a result, not an error.
func runProc(ctx context.Context, p procSpec) (procResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &capBuffer{limit: p.stdoutCap, overflow: cancel}
	errTail := &tailBuffer{limit: p.stderrCap}
	cmd := exec.CommandContext(runCtx, p.argv[0], p.argv[1:]...)
	cmd.Env = p.env
	cmd.Dir = p.dir
	cmd.Stdout, cmd.Stderr = out, errTail
	if p.stdin != nil {
		cmd.Stdin = bytes.NewReader(p.stdin)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = procWaitDelay
	var err error
	if p.fence || len(p.cpus) > 0 {
		err = startFenced(cmd, p.cpus)
	} else {
		err = cmd.Start()
	}
	if err != nil {
		return procResult{exitCode: -1}, err
	}
	waitErr := cmd.Wait()
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		// The leader is gone but a member still holds the pipes, so the
		// group id cannot have been reused yet.
		_ = killGroup(cmd.Process.Pid)
	}
	res := procResult{stdout: out.bytes(), stderr: errTail.bytes(), exitCode: cmd.ProcessState.ExitCode()}
	switch {
	case ctx.Err() != nil:
		return res, ctx.Err()
	case out.overflowed():
		return res, ErrOverflow
	}
	return res, nil
}

// RunHandler runs argv (never a shell) with stdin, exactly env and dir, in
// its own process group, until it exits or ctx ends; the group is killed at
// ctx's end or past stdoutCap bytes of stdout (ErrOverflow). Its stderr is
// dropped. A non-zero exit is the exit code, not an error.
func RunHandler(ctx context.Context, argv, env []string, dir string, stdin []byte, stdoutCap int) ([]byte, int, error) {
	res, err := runProc(ctx, procSpec{argv: argv, env: env, dir: dir, stdin: stdin, stdoutCap: stdoutCap})
	return res.stdout, res.exitCode, err
}

func killGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// capBuffer keeps up to limit bytes and calls overflow once past it.
type capBuffer struct {
	mu       sync.Mutex
	buf      []byte
	limit    int
	over     bool
	overflow func()
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over {
		return len(p), nil
	}
	if len(b.buf)+len(p) > b.limit {
		b.over = true
		b.overflow()
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *capBuffer) bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...)
}

func (b *capBuffer) overflowed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.over
}

// tailBuffer keeps the last limit bytes written.
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.limit:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...)
}

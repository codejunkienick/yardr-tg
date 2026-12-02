//go:build linux

package media

import (
	"fmt"
	"os/exec"
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	fenceNice      = 10
	ioprioWhoProc  = 1
	ioprioClassBE  = 2
	ioprioLevel    = 7
	ioprioClassShf = 13
)

// startFenced starts cmd from a throwaway OS thread that first confines
// itself to cpus (when any), nice 10 and best-effort I/O level 7: Linux
// keeps these per thread and a child inherits its forking thread's, so the
// child is fenced and the daemon's own threads are not. The thread is never
// unlocked, so it exits with its goroutine and takes the fence with it.
// cpus that cannot be applied are a *fenceError; nice and I/O priority are
// best effort.
func startFenced(cmd *exec.Cmd, cpus []int) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := fenceThread(cpus); err != nil {
			done <- err
			return
		}
		done <- cmd.Start()
	}()
	return <-done
}

func fenceThread(cpus []int) error {
	if len(cpus) > 0 {
		var set unix.CPUSet
		set.Zero()
		for _, c := range cpus {
			if c >= len(set)*64 {
				return &fenceError{fmt.Sprintf("CPU %d is out of range", c)}
			}
			set.Set(c)
		}
		if err := unix.SchedSetaffinity(0, &set); err != nil {
			return &fenceError{"CPU affinity: " + errnoText(err)}
		}
	}
	// The raw syscall answers 20 - nice; a thread already nicer keeps its nice.
	if prio, err := unix.Getpriority(unix.PRIO_PROCESS, 0); err == nil && 20-prio < fenceNice {
		_ = unix.Setpriority(unix.PRIO_PROCESS, 0, fenceNice)
	}
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProc, 0, ioprioClassBE<<ioprioClassShf|ioprioLevel)
	return nil
}

// checkFence applies cpus to a throwaway thread, so a list that cannot be
// applied fails the note before it takes a turn in the queue.
func checkFence(cpus []int) error {
	if len(cpus) == 0 {
		return nil
	}
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread exits with the goroutine
		done <- fenceThread(cpus)
	}()
	return <-done
}

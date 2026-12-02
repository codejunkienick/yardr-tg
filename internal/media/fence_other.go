//go:build !linux

package media

import "os/exec"

// startFenced has no per-thread affinity or priority to hand down outside
// Linux: a configured CPU list fails the note, anything else starts plain.
func startFenced(cmd *exec.Cmd, cpus []int) error {
	if len(cpus) > 0 {
		return &fenceError{"CPU affinity is not available on this platform"}
	}
	return cmd.Start()
}

// checkFence refuses a CPU list: there is no affinity to apply.
func checkFence(cpus []int) error {
	if len(cpus) > 0 {
		return &fenceError{"CPU affinity is not available on this platform"}
	}
	return nil
}

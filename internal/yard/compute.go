package yard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ComputeStatus counts commands, not their weights. No command text, process
// identifiers or ticket paths cross the bridge.
type ComputeStatus struct {
	Held    int `json:"held"`
	Waiting int `json:"waiting"`
}

// Compute reads the user-wide pool, independent of the configured yard home.
// Follow compute.Pool.Status's lock order so a rename or release cannot
// double-count a ticket. Never create, reap or wait on a busy pool.
func Compute(ctx context.Context) *ComputeStatus {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	dir := filepath.Join(home, ".yardr", "compute")
	for _, name := range []string{"grant.lock", "log.lock"} {
		f := poolFile(filepath.Join(dir, name))
		if f == nil {
			return nil
		}
		defer f.Close()
		if syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	var status ComputeStatus
	if !countTickets(ctx, filepath.Join(dir, "held"), &status.Held) ||
		!countTickets(ctx, filepath.Join(dir, "waiting"), &status.Waiting) ||
		status.Held+status.Waiting == 0 {
		return nil
	}
	return &status
}

func poolFile(path string) *os.File {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil
	}
	return f
}

func countTickets(ctx context.Context, dir string, count *int) bool {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer d.Close()
	for ctx.Err() == nil {
		names, err := d.Readdirnames(64)
		if err == io.EOF {
			return true
		}
		if err != nil {
			return false
		}
		for _, name := range names {
			f := poolFile(filepath.Join(dir, name))
			if f == nil {
				return false
			}
			// A live owner holds an exclusive flock from publication to
			// release. Unlocked leftovers belong to the next yardr scan.
			err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
			if errors.Is(err, syscall.EWOULDBLOCK) {
				var ticket struct {
					ID string `json:"id"`
				}
				data, readErr := io.ReadAll(io.LimitReader(f, 65537))
				if readErr == nil && len(data) <= 65536 && json.Unmarshal(data, &ticket) == nil && ticket.ID != "" {
					*count++
					err = nil
				}
			}
			f.Close()
			if err != nil {
				return false
			}
		}
	}
	return false
}

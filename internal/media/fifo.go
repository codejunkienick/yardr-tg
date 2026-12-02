package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// The host-wide transcription queue, shared with the Python transcriber
// (voice_transcribe.Queue): the same directory, lock file, ticket names and
// flock protocol, so Go and Python bots on one host take turns in one FIFO.
const (
	QueueSubdir = ".local/state/voice-transcribe"
	queueLock   = "queue.lock"
	queuePoll   = 250 * time.Millisecond
)

var ticketRE = regexp.MustCompile(`^([0-9]{12})-([0-9]{1,10})\.ticket$`)

// errQueue is a queue failure; its text names the directory, never more.
type errQueue struct{ msg string }

func (e *errQueue) Error() string { return e.msg }

// Ticket is one place in the queue, held under flock from Enter to Close.
type Ticket struct {
	dir                   string
	name                  string
	dirFD, lockFD, tickFD int
}

// DefaultQueueDir is ~/.local/state/voice-transcribe.
func DefaultQueueDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, QueueSubdir), nil
}

// EnterQueue takes the next ticket in dir and waits, with no time limit but
// ctx, until every ticket ahead of it is gone. A ticket whose owner no longer
// holds its flock belongs to a process that died, and is removed. The
// returned ticket runs until Close.
func EnterQueue(ctx context.Context, dir string, poll time.Duration) (*Ticket, error) {
	if poll <= 0 {
		poll = queuePoll
	}
	t := &Ticket{dir: dir, dirFD: -1, lockFD: -1, tickFD: -1}
	fail := func(err error) (*Ticket, error) {
		t.Close()
		var q *errQueue
		if errors.As(err, &q) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &errQueue{fmt.Sprintf("queue %s: %s", dir, errnoText(err))}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	t.dirFD = fd
	var st unix.Stat_t
	if err := unix.Fstat(t.dirFD, &st); err != nil {
		return fail(err)
	}
	if int(st.Uid) != os.Getuid() || st.Mode&0o077 != 0 {
		return fail(&errQueue{"queue directory must be owner-only: " + dir})
	}
	if t.lockFD, err = unix.Openat(t.dirFD, queueLock, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600); err != nil {
		t.lockFD = -1
		return fail(err)
	}
	if err := t.take(); err != nil {
		return fail(err)
	}
	for {
		turn, err := t.myTurn()
		if err != nil {
			return fail(err)
		}
		if turn {
			return t, nil
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-time.After(poll):
		}
	}
}

// Name is the ticket's file name.
func (t *Ticket) Name() string { return t.name }

// take numbers the ticket one past the highest in the queue and locks it,
// all under the queue lock so arrival numbers are strictly ordered.
func (t *Ticket) take() error {
	return t.locked(func() error {
		tickets, err := t.tickets()
		if err != nil {
			return err
		}
		number := int64(1)
		if len(tickets) > 0 {
			number = tickets[len(tickets)-1].number + 1
		}
		name := fmt.Sprintf("%012d-%d.ticket", number, os.Getpid())
		fd, err := unix.Openat(t.dirFD, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err != nil {
			return err
		}
		t.tickFD, t.name = fd, name
		return unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	})
}

// myTurn reports whether every ticket ahead of ours is gone, removing dead ones.
func (t *Ticket) myTurn() (bool, error) {
	turn := false
	err := t.locked(func() error {
		tickets, err := t.tickets()
		if err != nil {
			return err
		}
		for _, tk := range tickets {
			if tk.name == t.name {
				turn = true
				return nil
			}
			fd, err := unix.Openat(t.dirFD, tk.name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			if err != nil {
				return err
			}
			lerr := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
			unix.Close(fd)
			if errors.Is(lerr, unix.EWOULDBLOCK) {
				return nil // alive: waiting or running ahead of us
			}
			if lerr != nil {
				return lerr
			}
			if err := unix.Unlinkat(t.dirFD, tk.name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				return err // its owner died
			}
		}
		return &errQueue{"our ticket left the queue"}
	})
	return turn, err
}

type ticketEntry struct {
	number int64
	name   string
}

func (t *Ticket) tickets() ([]ticketEntry, error) {
	// A fresh descriptor per listing: a directory fd's read offset is shared.
	fd, err := unix.Openat(t.dirFD, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), t.dir)
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return nil, err
	}
	var out []ticketEntry
	for _, n := range names {
		if m := ticketRE.FindStringSubmatch(n); m != nil {
			num, _ := strconv.ParseInt(m[1], 10, 64)
			out = append(out, ticketEntry{num, n})
		}
	}
	// Python sorts (number, name) tuples; equal numbers order by name.
	sort.Slice(out, func(i, j int) bool {
		if out[i].number != out[j].number {
			return out[i].number < out[j].number
		}
		return out[i].name < out[j].name
	})
	return out, nil
}

func (t *Ticket) locked(fn func() error) error {
	for {
		err := unix.Flock(t.lockFD, unix.LOCK_EX)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
	defer unix.Flock(t.lockFD, unix.LOCK_UN)
	return fn()
}

// Close leaves the queue: the ticket is removed under the queue lock and
// every descriptor closed. Safe to call more than once.
func (t *Ticket) Close() {
	if t == nil {
		return
	}
	if t.tickFD >= 0 && t.lockFD >= 0 {
		_ = t.locked(func() error {
			if err := unix.Unlinkat(t.dirFD, t.name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				return err
			}
			return nil
		})
	}
	for _, fd := range []*int{&t.tickFD, &t.lockFD, &t.dirFD} {
		if *fd >= 0 {
			unix.Close(*fd)
			*fd = -1
		}
	}
}

// errnoText is an OS error's short text without the path it carried.
func errnoText(err error) string {
	var errno unix.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

package yard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked is a lock another process holds.
var ErrLocked = errors.New("lock held by another process")

// Lock is an exclusive flock held for the life of the process. Its file is
// never removed: a path unlinked under a holder lets a second one in.
type Lock struct{ f *os.File }

// Close releases the lock.
func (l *Lock) Close() error { return l.f.Close() }

// LockBot takes the bot's lock in dir: one bridge polls a bot, whatever
// state dir it runs from. The name is the Python bridge's, so either
// excludes the other.
func LockBot(dir string, bot int64) (*Lock, error) {
	l, err := lockFile(filepath.Join(dir, fmt.Sprintf("telegram-bot-%d.lock", bot)))
	if errors.Is(err, ErrLocked) {
		return nil, fmt.Errorf("another bridge already owns bot %d: %w", bot, err)
	}
	return l, err
}

// LockCards takes the lock of the yard at home's native cards in dir, for a
// bridge with [yardr] cards = true: bots sharing one yard push its cards
// once. The yard is named by home's (st_dev, st_ino), so two spellings of
// one home are one lock; the name is the Python bridge's.
func LockCards(dir, home string) (*Lock, error) {
	info, err := os.Stat(home)
	if err != nil {
		return nil, errors.New("cards lock: yardr home unreadable")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.New("cards lock: no device and inode for yardr home")
	}
	l, err := lockFile(filepath.Join(dir, fmt.Sprintf("yardr-cards-%d-%d.lock", uint64(st.Dev), st.Ino)))
	if errors.Is(err, ErrLocked) {
		return nil, fmt.Errorf("another bridge already owns this yard's native cards; set [yardr] cards = false on one of them: %w", err)
	}
	return l, err
}

func lockFile(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", filepath.Base(path), err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock %s: %w", filepath.Base(path), err)
	}
	return &Lock{f: f}, nil
}

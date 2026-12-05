package yard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
)

func TestLockBotExcludesASecondBridge(t *testing.T) {
	dir := t.TempDir()
	first, err := LockBot(dir, 555)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockBot(dir, 555); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock of one bot: %v", err)
	}
	other, err := LockBot(dir, 556)
	if err != nil {
		t.Fatalf("another bot: %v", err)
	}
	other.Close()
	first.Close()
	again, err := LockBot(dir, 555)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	again.Close()
	if _, err := os.Stat(filepath.Join(dir, "telegram-bot-555.lock")); err != nil {
		t.Fatalf("lock file is the Python bridge's name: %v", err)
	}
}

// Two bots on one yard (two spellings of one home included) race for its
// cards: exactly one wins; a bot of another yard is not held back.
func TestLockCardsOneOwnerPerYard(t *testing.T) {
	locks, base := t.TempDir(), t.TempDir()
	home := filepath.Join(base, "yardr")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	var st syscall.Stat_t
	if err := syscall.Stat(home, &st); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("yardr-cards-%d-%d.lock", uint64(st.Dev), st.Ino)

	var won, lost atomic.Int32
	var mu sync.Mutex
	var held []*Lock
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h := home
			if i%2 == 1 {
				h = alias
			}
			l, err := LockCards(locks, h)
			switch {
			case err == nil:
				won.Add(1)
				mu.Lock()
				held = append(held, l)
				mu.Unlock()
			case errors.Is(err, ErrLocked):
				lost.Add(1)
			default:
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if won.Load() != 1 || lost.Load() != 7 {
		t.Fatalf("%d won, %d lost; want 1 and 7", won.Load(), lost.Load())
	}
	if _, err := os.Stat(filepath.Join(locks, name)); err != nil {
		t.Fatalf("lock is named by (st_dev, st_ino): %v", err)
	}
	if _, err := LockFilteredCards(locks, alias); !errors.Is(err, ErrLocked) {
		t.Fatalf("filtered lock alongside an unfiltered owner: %v", err)
	}

	otherHome := filepath.Join(base, "other")
	os.Mkdir(otherHome, 0o700)
	other, err := LockCards(locks, otherHome)
	if err != nil {
		t.Fatalf("another yard: %v", err)
	}
	other.Close()

	held[0].Close()
	l, err := LockCards(locks, alias)
	if err != nil {
		t.Fatalf("after the owner stopped: %v", err)
	}
	l.Close()

	if _, err := LockCards(locks, filepath.Join(base, "missing")); err == nil || errors.Is(err, ErrLocked) {
		t.Fatalf("missing home: %v", err)
	}
}

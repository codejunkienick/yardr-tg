package media

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const testPoll = 10 * time.Millisecond

// TestMain doubles as a queue contender in a separate process: with
// MEDIA_QUEUE_HELPER set to a queue directory it takes a ticket, prints
// "turn" when its turn starts, and leaves when stdin closes.
func TestMain(m *testing.M) {
	if dir := os.Getenv("MEDIA_QUEUE_HELPER"); dir != "" {
		t, err := EnterQueue(context.Background(), dir, testPoll)
		if err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		fmt.Println("turn")
		_, _ = io.Copy(io.Discard, os.Stdin)
		t.Close()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// contender is a queue member in another process (Go helper or Python).
type contender struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	turn  chan string
}

func startContender(t *testing.T, cmd *exec.Cmd) *contender {
	t.Helper()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &contender{cmd: cmd, stdin: stdin, turn: make(chan string, 1)}
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		c.turn <- strings.TrimSpace(line)
	}()
	t.Cleanup(func() { c.leave() })
	return c
}

func (c *contender) leave() {
	if c.stdin != nil {
		c.stdin.Close()
		c.stdin = nil
		_ = c.cmd.Wait()
	}
}

func goContender(t *testing.T, dir string) *contender {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "MEDIA_QUEUE_HELPER="+dir)
	return startContender(t, cmd)
}

func waitTickets(t *testing.T, dir string, n int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		names := ticketNames(dir)
		if len(names) >= n {
			return names
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited for %d tickets, have %v", n, names)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func ticketNames(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".ticket") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

func expectTurn(t *testing.T, c *contender, within time.Duration) {
	t.Helper()
	select {
	case line := <-c.turn:
		if line != "turn" {
			t.Fatalf("contender said %q", line)
		}
	case <-time.After(within):
		t.Fatal("contender did not get its turn")
	}
}

func expectWaiting(t *testing.T, c *contender) {
	t.Helper()
	select {
	case line := <-c.turn:
		t.Fatalf("contender ran out of turn: %q", line)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestQueueTicketFormat(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q")
	tk, err := EnterQueue(context.Background(), dir, testPoll)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("000000000001-%d.ticket", os.Getpid())
	if tk.Name() != want {
		t.Fatalf("ticket %q, want %q", tk.Name(), want)
	}
	st, _ := os.Stat(dir)
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("queue dir mode %v", st.Mode())
	}
	if _, err := os.Stat(filepath.Join(dir, "queue.lock")); err != nil {
		t.Fatal("no queue.lock")
	}
	tk.Close()
	if names := ticketNames(dir); len(names) != 0 {
		t.Fatalf("ticket left after Close: %v", names)
	}
}

func TestQueueFIFOAcrossProcessesAndGoroutines(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q")
	head, err := EnterQueue(context.Background(), dir, testPoll)
	if err != nil {
		t.Fatal(err)
	}
	// Arrivals alternate between other processes and goroutines here.
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	release := map[string]chan struct{}{}
	procs := map[string]*contender{}
	for i, kind := range []string{"proc", "goroutine", "proc", "goroutine"} {
		name := fmt.Sprintf("%s%d", kind, i)
		if kind == "proc" {
			procs[name] = goContender(t, dir)
		} else {
			ch := make(chan struct{})
			release[name] = ch
			wg.Add(1)
			go func() {
				defer wg.Done()
				tk, err := EnterQueue(context.Background(), dir, testPoll)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				order = append(order, name)
				mu.Unlock()
				<-ch
				tk.Close()
			}()
		}
		waitTickets(t, dir, i+2)
	}
	names := ticketNames(dir)
	for i, n := range names {
		if !regexp.MustCompile(fmt.Sprintf(`^%012d-[0-9]+\.ticket$`, i+1)).MatchString(n) {
			t.Fatalf("ticket %d is %q", i+1, n)
		}
	}
	for _, c := range procs {
		expectWaiting(t, c)
	}
	head.Close()
	// Run the queue: each member must be the only one running, in arrival order.
	for i, kind := range []string{"proc", "goroutine", "proc", "goroutine"} {
		name := fmt.Sprintf("%s%d", kind, i)
		if c := procs[name]; c != nil {
			expectTurn(t, c, 5*time.Second)
			c.leave()
			continue
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			mu.Lock()
			ran := len(order) > 0 && order[len(order)-1] == name
			mu.Unlock()
			if ran {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never ran; order %v", name, order)
			}
			time.Sleep(5 * time.Millisecond)
		}
		for later, c := range procs {
			if later > name {
				select {
				case line := <-c.turn:
					t.Fatalf("%s ran (%q) while %s held the queue", later, line, name)
				default:
				}
			}
		}
		close(release[name])
	}
	wg.Wait()
	if len(order) != 2 || order[0] != "goroutine1" || order[1] != "goroutine3" {
		t.Fatalf("goroutine order %v", order)
	}
}

func TestQueueRemovesDeadTicketAhead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A ticket nobody holds: its owner died.
	dead := filepath.Join(dir, "000000000007-99999.ticket")
	if err := os.WriteFile(dead, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tk, err := EnterQueue(context.Background(), dir, testPoll)
	if err != nil {
		t.Fatal(err)
	}
	defer tk.Close()
	if !strings.HasPrefix(tk.Name(), "000000000008-") {
		t.Fatalf("ticket %q does not follow the dead one", tk.Name())
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatal("dead ticket was not removed")
	}
}

func TestQueueWaitsBehindLiveTicketAndHonoursCancel(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q")
	owner := goContender(t, dir)
	expectTurn(t, owner, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := EnterQueue(ctx, dir, testPoll)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("EnterQueue behind a live ticket = %v", err)
	}
	if names := ticketNames(dir); len(names) != 1 {
		t.Fatalf("cancelled ticket left behind: %v", names)
	}
}

func TestQueueRefusesSharedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := EnterQueue(context.Background(), dir, testPoll)
	if err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatalf("EnterQueue on a 0755 dir = %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if _, err := EnterQueue(context.Background(), link, testPoll); err == nil {
		t.Fatal("EnterQueue followed a symlinked queue directory")
	}
}

func TestQueueTicketIsNotInheritedByChildren(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "q")
	tk, err := EnterQueue(context.Background(), dir, testPoll)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range []int{tk.dirFD, tk.lockFD, tk.tickFD} {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Fatalf("fd %d not close-on-exec", fd)
		}
	}
	tk.Close()
}

// pythonContender runs the Python transcriber's own Queue when
// VOICE_TRANSCRIBE_PY names its voice_transcribe.py.
func pythonContender(t *testing.T, dir string) *contender {
	script := os.Getenv("VOICE_TRANSCRIBE_PY")
	if script == "" {
		t.Skip("VOICE_TRANSCRIBE_PY not set: no Python transcriber to queue against")
	}
	code := `import sys
sys.dont_write_bytecode = True
sys.path.insert(0, sys.argv[1])
import voice_transcribe as v
q = v.Queue(sys.argv[2], poll=0.01)
with q:
    print("turn", flush=True)
    sys.stdin.read()
`
	return startContender(t, exec.Command("python3", "-I", "-c", code, filepath.Dir(script), dir))
}

func TestQueueSharedWithPythonTranscriber(t *testing.T) {
	if os.Getenv("VOICE_TRANSCRIBE_PY") == "" {
		t.Skip("VOICE_TRANSCRIBE_PY not set: no Python transcriber to queue against")
	}
	dir := filepath.Join(t.TempDir(), "q")
	// Go holds the head; Python queues behind it; Go queues behind Python.
	head, err := EnterQueue(context.Background(), dir, testPoll)
	if err != nil {
		t.Fatal(err)
	}
	py := pythonContender(t, dir)
	waitTickets(t, dir, 2)
	second := goContender(t, dir)
	waitTickets(t, dir, 3)
	expectWaiting(t, py)
	head.Close()
	expectTurn(t, py, 5*time.Second)
	expectWaiting(t, second)
	py.leave()
	expectTurn(t, second, 5*time.Second)
	second.leave()

	// A Python ticket whose process died is cleared by Go.
	py2 := pythonContender(t, dir)
	expectTurn(t, py2, 5*time.Second)
	_ = py2.cmd.Process.Kill()
	_ = py2.cmd.Wait()
	py2.stdin = nil
	if names := ticketNames(dir); len(names) != 1 {
		t.Fatalf("killed Python left %v", names)
	}
	tk, err := EnterQueue(context.Background(), dir, testPoll)
	if err != nil {
		t.Fatal(err)
	}
	tk.Close()
	if names := ticketNames(dir); len(names) != 0 {
		t.Fatalf("dead Python ticket not cleared: %v", names)
	}
}

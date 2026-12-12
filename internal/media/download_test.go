package media

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
)

var fixedNow = time.Date(2026, 12, 2, 23, 30, 0, 0, time.UTC)

func newTestMedia(t *testing.T, api Telegram) *Media {
	m := New(Options{StateDir: t.TempDir(), Telegram: api, QueueDir: filepath.Join(t.TempDir(), "q")})
	m.clock = func() time.Time { return fixedNow }
	return m
}

func TestFetchSavesOwnerOnlyUnderDateDirectory(t *testing.T) {
	api, client := testutil.NewTelegram(t)
	api.Files["F1"] = []byte("PDFDATA")
	m := newTestMedia(t, client)
	a := Attachment{Kind: "document", FileID: "F1", Name: "../../etc/Quarterly report (final).pdf", Duration: -1}
	s := m.Fetch(context.Background(), a, 42)
	want := filepath.Join(m.stateDir, "telegram-inbound", "20261202", "42-Quarterly_report_final_.pdf")
	if s.Failure != "" || s.Path != want || s.Size != 7 {
		t.Fatalf("Fetch = %+v, want path %s size 7", s, want)
	}
	if b, _ := os.ReadFile(want); string(b) != "PDFDATA" {
		t.Fatalf("saved content %q", b)
	}
	for p, mode := range map[string]os.FileMode{
		want: 0o600, filepath.Dir(want): 0o700 | os.ModeDir, filepath.Dir(filepath.Dir(want)): 0o700 | os.ModeDir,
	} {
		if st, _ := os.Stat(p); st.Mode() != mode {
			t.Errorf("%s mode %v, want %v", p, st.Mode(), mode)
		}
	}
	got := FormatAttachment(a, s, "  read this  ", "")
	if got != "[attachment saved: "+want+" | document | 7 bytes | caption: read this]\nread this" {
		t.Fatalf("note = %q", got)
	}
	assertNoTemp(t, filepath.Dir(want))
}

func TestFetchRefusesOverFiftyMiB(t *testing.T) {
	api, client := testutil.NewTelegram(t)
	api.Files["BIG"] = []byte("x")
	m := newTestMedia(t, client)

	// Telegram's own size on the message: skipped, nothing fetched.
	a := Attachment{Kind: "video", FileID: "BIG", KnownSize: MaxInboundBytes + 1, Duration: -1}
	s := m.Fetch(context.Background(), a, 7)
	if s.Failure != FailOversize || s.Size != MaxInboundBytes+1 || api.GetFiles() != 0 {
		t.Fatalf("known oversize: %+v getFile calls %d", s, api.GetFiles())
	}
	if got := FormatAttachment(a, s, "", ""); got !=
		"[attachment skipped: exceeds 52428800 byte limit (52428801 bytes) | video | file_id: BIG | caption: (none)]" {
		t.Fatalf("note = %q", got)
	}

	// getFile's size: skipped before any download.
	api.FileSizes["BIG"] = 60 << 20
	s = m.Fetch(context.Background(), Attachment{Kind: "video", FileID: "BIG", Duration: -1}, 8)
	if s.Failure != FailOversize || s.Size != 60<<20 || api.Downloads() != 0 {
		t.Fatalf("getFile oversize: %+v downloads %d", s, api.Downloads())
	}
}

func TestFetchOverrunInFlightNeverLands(t *testing.T) {
	api, client := testutil.NewTelegram(t)
	api.Files["LIE"] = make([]byte, MaxInboundBytes+10)
	api.NoContentLength.Store(true)
	m := newTestMedia(t, client)
	a := Attachment{Kind: "document", FileID: "LIE", Name: "small.bin", Duration: -1}
	s := m.Fetch(context.Background(), a, 9)
	if s.Failure != FailFetchFailed || api.Downloads() != DownloadAttempts {
		t.Fatalf("Fetch = %+v after %d downloads", s, api.Downloads())
	}
	day := filepath.Join(m.stateDir, "telegram-inbound", "20261202")
	entries, _ := os.ReadDir(day)
	if len(entries) != 0 {
		t.Fatalf("overrun left %v in %s", entries, day)
	}
	if got := FormatAttachment(a, s, "cap", ""); got !=
		"[attachment unavailable: could not fetch after 3 attempts | document | file_id: LIE | caption: cap]\ncap" {
		t.Fatalf("note = %q", got)
	}
}

func TestFetchRefusesSymlinkedInboundDirectories(t *testing.T) {
	for _, which := range []string{"root", "day"} {
		t.Run(which, func(t *testing.T) {
			api, client := testutil.NewTelegram(t)
			api.Files["F"] = []byte("data")
			m := newTestMedia(t, client)
			outside := t.TempDir()
			link := filepath.Join(m.stateDir, "telegram-inbound")
			if which == "day" {
				if err := os.MkdirAll(link, 0o700); err != nil {
					t.Fatal(err)
				}
				link = filepath.Join(link, "20261202")
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			s := m.Fetch(context.Background(), Attachment{Kind: "document", FileID: "F", Name: "a.txt", Duration: -1}, 1)
			if s.Failure != FailFetchFailed {
				t.Fatalf("Fetch through a symlinked %s = %+v", which, s)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Fatalf("wrote %v through the symlink", entries)
			}
		})
	}
}

func TestFetchReplacesSymlinkAtDestinationWithoutFollowingIt(t *testing.T) {
	api, client := testutil.NewTelegram(t)
	api.Files["F"] = []byte("new")
	m := newTestMedia(t, client)
	day := filepath.Join(m.stateDir, "telegram-inbound", "20261202")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(day, "5-a.txt")
	if err := os.Symlink(victim, dest); err != nil {
		t.Fatal(err)
	}
	s := m.Fetch(context.Background(), Attachment{Kind: "document", FileID: "F", Name: "a.txt", Duration: -1}, 5)
	if s.Failure != "" {
		t.Fatalf("Fetch = %+v", s)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("wrote through the destination symlink: victim now %q", b)
	}
	if st, _ := os.Lstat(dest); st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("destination is still the symlink")
	}
}

func TestAtomicWriteFailureLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	dfd, err := openDirAt(unix.AT_FDCWD, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dfd)
	// A failing write leaves no temp file and no destination behind.
	err = atomicWriteAt(dfd, "out", "inbound", func(f *os.File) error {
		_, _ = f.Write([]byte("partial"))
		return fmt.Errorf("network dropped")
	})
	if err == nil {
		t.Fatal("write error was swallowed")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("partial write left %v", entries)
	}
}

func TestFetchGivesUpAfterThreeAttempts(t *testing.T) {
	api, client := testutil.NewTelegram(t)
	api.Files["F"] = []byte("x")
	api.FailGetFile.Store(true)
	m := newTestMedia(t, client)
	s := m.Fetch(context.Background(), Attachment{Kind: "photo", FileID: "F", Duration: -1}, 3)
	if s.Failure != FailFetchFailed || api.GetFiles() != 3 {
		t.Fatalf("Fetch = %+v after %d getFile calls", s, api.GetFiles())
	}
}

func TestSanitizeFilename(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "fb",
		"..":                     "fb",
		"../../etc/passwd":       "passwd",
		`C:\Users\me\x.png`:      "x.png",
		".bashrc":                "bashrc",
		"__..__x":                "x",
		"a b?c.txt":              "a_b_c.txt",
		"отчёт.pdf":              "pdf",
		"  spaced.ogg  ":         "spaced.ogg",
		"a//":                    "fb",
		strings.Repeat("a", 200): strings.Repeat("a", 120),
	} {
		if got := SanitizeFilename(in, "fb"); got != want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExtractAttachment(t *testing.T) {
	var m tg.Message
	raw := `{"message_id":1,"chat":{"id":1,"type":"private"},"date":1,
		"photo":[{"file_id":"s","file_unique_id":"1","width":90,"height":90,"file_size":10},
		         {"file_id":"l","file_unique_id":"2","width":800,"height":600,"file_size":99},
		         {"file_id":"l2","file_unique_id":"3","width":600,"height":800,"file_size":50}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if a, ok := ExtractAttachment(&m); !ok || a.Kind != "photo" || a.FileID != "l" || a.KnownSize != 99 {
		t.Fatalf("photo = %+v", a)
	}
	raw = `{"message_id":2,"chat":{"id":1,"type":"private"},"date":1,
		"voice":{"file_id":"v","file_unique_id":"1","duration":75,"file_size":3000}}`
	m = tg.Message{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if a, ok := ExtractAttachment(&m); !ok || a.Kind != "voice" || a.Duration != 75 || FormatDuration(a.Duration) != "1:15" {
		t.Fatalf("voice = %+v", a)
	}
	m = tg.Message{}
	raw = `{"message_id":2,"chat":{"id":1,"type":"private"},"date":1,"audio":{"file_id":"a","file_unique_id":"1"}}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if a, _ := ExtractAttachment(&m); a.Duration != -1 || FormatDuration(a.Duration) != "?:??" {
		t.Errorf("no duration: %d", a.Duration)
	}
	// Only a plain non-negative integer is a duration, as Python's type(x) is int.
	for _, dur := range []string{`1.5`, `"3"`, `-1`, `true`, `null`} {
		if got := durationOf(json.RawMessage(`{"audio":{"duration":`+dur+`}}`), "audio"); got != -1 {
			t.Errorf("duration %s read as %d", dur, got)
		}
	}
	m = tg.Message{}
	_ = json.Unmarshal([]byte(`{"message_id":3,"chat":{"id":1,"type":"private"},"date":1,
		"video_note":{"file_id":"c","file_unique_id":"1"}}`), &m)
	if _, ok := ExtractAttachment(&m); ok {
		t.Fatal("a video note is not relayed as an attachment")
	}
}

func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

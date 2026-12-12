package media

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// A voice note's durable transcript job: <mid>-transcript.pending beside its
// audio, the same JSON the Python bridge writes, so either bridge can finish
// the other's jobs across a cutover or a rollback.
const (
	PendingSuffix   = "-transcript.pending"
	pendingMaxBytes = 64 * 1024
	pendingVersion  = 1
	pythonISOFormat = "2006-01-02T15:04:05.000000+00:00"
)

var (
	pendingNameRE = regexp.MustCompile(`^([0-9]{1,18})-transcript\.pending$`)
	audioNameRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}$`)
)

// transcribeKinds are the kinds transcribed, as in the Python bridge.
var transcribeKinds = map[string]bool{"voice": true, "audio": true}

// pending is one decoded record. raw keeps every key, so a rewrite never
// drops one this binary does not read.
type pending struct {
	raw       map[string]json.RawMessage
	Kind      string
	Duration  string
	AudioName string
	Attempts  int
	NoteSent  bool
	GaveUp    bool
	ThreadID  int64 // 0: none
	Forwarded bool
	Forward   Forward
}

func newPending(kind, duration, audioName string, mid, threadID int64, fwd *Forward, now time.Time) *pending {
	p := &pending{raw: map[string]json.RawMessage{}, Kind: kind, Duration: duration, AudioName: audioName, ThreadID: threadID}
	set := func(k string, v any) { p.raw[k], _ = json.Marshal(v) }
	set("version", pendingVersion)
	set("message_id", mid)
	set("provider_id", fmt.Sprintf("%d-transcript", mid))
	set("created_at", now.UTC().Format(pythonISOFormat))
	if fwd != nil {
		p.Forwarded, p.Forward = true, *fwd
		set("forwarded", fwd)
	}
	return p
}

func (p *pending) encode() ([]byte, error) {
	set := func(k string, v any) { p.raw[k], _ = json.Marshal(v) }
	set("kind", p.Kind)
	set("duration", p.Duration)
	set("audio_name", p.AudioName)
	set("attempts", p.Attempts)
	set("note_sent", p.NoteSent)
	set("gave_up", p.GaveUp)
	if p.ThreadID != 0 {
		set("thread_id", p.ThreadID)
	}
	return json.Marshal(p.raw)
}

var errPendingShape = errors.New("pending transcript file has an unexpected shape")

func decodePending(b []byte) (*pending, error) {
	p := &pending{}
	if err := json.Unmarshal(b, &p.raw); err != nil || p.raw == nil {
		return nil, errors.New("pending transcript file is not a JSON object")
	}
	str := func(k string) (string, bool) {
		var s string
		raw, ok := p.raw[k]
		return s, ok && len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil
	}
	integer := func(k string) (int64, bool) {
		n, err := strconv.ParseInt(string(p.raw[k]), 10, 64)
		return n, err == nil
	}
	flag := func(k string) (bool, bool) {
		switch string(p.raw[k]) {
		case "", "null", "false":
			return false, true
		case "true":
			return true, true
		}
		return false, false
	}
	var ok bool
	if p.AudioName, ok = str("audio_name"); !ok || !audioNameRE.MatchString(p.AudioName) {
		return nil, errPendingShape
	}
	attempts, ok := integer("attempts")
	if !ok || attempts < 0 || attempts > 1<<20 {
		return nil, errPendingShape
	}
	p.Attempts = int(attempts)
	if p.Kind, ok = str("kind"); !ok || !transcribeKinds[p.Kind] {
		return nil, errPendingShape
	}
	if p.Duration, ok = str("duration"); !ok {
		return nil, errPendingShape
	}
	if _, present := p.raw["thread_id"]; present {
		if p.ThreadID, ok = integer("thread_id"); !ok || p.ThreadID <= 0 {
			return nil, errPendingShape
		}
	}
	if p.NoteSent, ok = flag("note_sent"); !ok {
		return nil, errPendingShape
	}
	if p.GaveUp, ok = flag("gave_up"); !ok {
		return nil, errPendingShape
	}
	if raw, present := p.raw["forwarded"]; present {
		// Malformed fields still give a header, with "unknown" in them.
		var f map[string]any
		_ = json.Unmarshal(raw, &f)
		o, _ := f["origin"].(string)
		s, _ := f["sent"].(string)
		p.Forwarded, p.Forward = true, Forward{Origin: o, Sent: s}
	}
	return p, nil
}

func pendingName(mid int64) string { return strconv.FormatInt(mid, 10) + PendingSuffix }

// pendingWrite replaces the record atomically.
func (m *Media) pendingWrite(day string, mid int64, p *pending) error {
	b, err := p.encode()
	if err != nil {
		return err
	}
	dfd, err := m.openDay(day, false)
	if err != nil {
		return err
	}
	defer unix.Close(dfd)
	return atomicWriteAt(dfd, pendingName(mid), "pending", func(f *os.File) error {
		_, err := f.Write(b)
		return err
	})
}

// pendingRead is the record, nil when there is none. Anything but a plain
// file of at most 64 KiB holding a record's shape is refused.
func (m *Media) pendingRead(day string, mid int64) (*pending, error) {
	dfd, err := m.openDay(day, false)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dfd)
	fd, err := unix.Openat(dfd, pendingName(mid), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("pending transcript file refused (not a plain file)")
	}
	f := os.NewFile(uintptr(fd), pendingName(mid))
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("pending transcript file refused (not a plain file)")
	}
	buf := make([]byte, pendingMaxBytes+1)
	n := 0
	for n < len(buf) {
		k, rerr := f.Read(buf[n:])
		n += k
		if rerr != nil || k == 0 {
			break
		}
	}
	if n > pendingMaxBytes {
		return nil, errors.New("pending transcript file is too large")
	}
	return decodePending(buf[:n])
}

func (m *Media) pendingDelete(day string, mid int64) error {
	dfd, err := m.openDay(day, false)
	if err != nil {
		return err
	}
	defer unix.Close(dfd)
	if err := unix.Unlinkat(dfd, pendingName(mid), 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("pending transcript file could not be removed: %s", errnoText(err))
	}
	return nil
}

// listDir is the sorted names in a pinned directory.
func listDir(dfd int) ([]string, error) {
	fd, err := unix.Openat(dfd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), ".")
	defer f.Close()
	names, err := f.Readdirnames(-1)
	sort.Strings(names)
	return names, err
}

// Reconcile queues the transcripts a previous run left pending (their
// first note sent, not given up) and returns how many. Only plain date
// directories under a plain inbound root are read.
func (m *Media) Reconcile() int {
	if !m.Enabled() {
		return 0
	}
	in, err := m.openInbound(false)
	if err != nil {
		return 0
	}
	days, err := listDir(in)
	unix.Close(in)
	if err != nil {
		return 0
	}
	queued := 0
	for _, day := range days {
		if !dayRE.MatchString(day) {
			continue
		}
		dfd, err := m.openDay(day, false)
		if err != nil {
			continue
		}
		names, err := listDir(dfd)
		unix.Close(dfd)
		if err != nil {
			continue
		}
		for _, name := range names {
			match := pendingNameRE.FindStringSubmatch(name)
			if match == nil {
				continue
			}
			mid, _ := strconv.ParseInt(match[1], 10, 64)
			p, err := m.pendingRead(day, mid)
			if err != nil {
				m.log.Warn("voice pending file refused", "msg", mid, "err", err)
				continue
			}
			if p == nil || p.GaveUp || !p.NoteSent {
				continue
			}
			m.enqueue(job{mid: mid, day: day})
			queued++
		}
	}
	return queued
}

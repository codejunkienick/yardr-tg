// Package media handles the bridge's files: inbound Telegram attachments
// saved owner-only under the state directory, outbound attachments checked
// against the protected-path policy, and voice notes transcribed in two
// phases through the host-wide whisper queue shared with the Python bridge.
package media

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"yardr-tg/internal/config"
)

// Relay of a voice note's transcript.
const (
	transcriptKind     = "transcript"
	pendingRelayTries  = 3
	transcriptIDSuffix = "-transcript"
)

// relayBackoff are the waits after the first and second failed relay.
var relayBackoff = []time.Duration{5 * time.Second, 30 * time.Second}

// Transcript is the second relay of a voice note. ProviderID is its
// idempotency key: a retry after a lost acknowledgement lands on the same
// yard entry. ThreadID is the topic the note was written in (0: General).
type Transcript struct {
	MessageID  int64
	ProviderID string
	Kind       string
	Text       string
	ThreadID   int64
	Forwarded  bool
}

// RelayFunc delivers a transcript to the yard; an error is retried.
type RelayFunc func(ctx context.Context, t Transcript) error

// Options configure a Media.
type Options struct {
	StateDir   string
	Telegram   Telegram
	Transcribe config.Transcribe // transcription runs when Enabled
	Relay      RelayFunc
	Log        *slog.Logger
	QueueDir   string // "" is ~/.local/state/voice-transcribe
}

// Media is one bridge's inbound files and transcription worker.
type Media struct {
	stateDir string
	tg       Telegram
	cfg      config.Transcribe
	relay    RelayFunc
	log      *slog.Logger
	queueDir string

	// Seams for tests.
	clock     func() time.Time
	poll      time.Duration
	backoff   []time.Duration
	nvidiaSMI string
	lookPath  func(string) (string, error)

	mu   sync.Mutex
	jobs []job
	wake chan struct{}
}

type job struct {
	mid int64
	day string
}

// Job is a transcription waiting for its first note to be relayed.
type Job struct {
	mid   int64
	day   string
	state *pending
}

// New builds a Media. Run must be started for queued transcripts to go out.
func New(o Options) *Media {
	m := &Media{
		stateDir: o.StateDir, tg: o.Telegram, cfg: o.Transcribe, relay: o.Relay, log: o.Log, queueDir: o.QueueDir,
		backoff: relayBackoff, lookPath: exec.LookPath, wake: make(chan struct{}, 1),
	}
	if m.log == nil {
		m.log = slog.New(slog.DiscardHandler)
	}
	if m.queueDir == "" {
		m.queueDir, _ = DefaultQueueDir()
	}
	return m
}

// Enabled reports whether voice and audio notes are transcribed.
func (m *Media) Enabled() bool { return m.cfg.Enabled && m.relay != nil }

// Prepare fetches the attachment and returns the text of its first relay.
// For a voice or audio note with transcription on, the durable job record
// is written before that text is returned, so a restart at any later point
// still delivers the transcript; the returned Job goes to Confirm once the
// note is relayed. Otherwise the Job is nil.
func (m *Media) Prepare(ctx context.Context, a Attachment, mid int64, caption string, fwd *Forward, threadID int64) (string, *Job) {
	saved := m.Fetch(ctx, a, mid)
	header := ""
	if fwd != nil {
		header = ForwardHeader(*fwd)
	}
	if m.Enabled() && saved.Failure == "" && transcribeKinds[a.Kind] {
		duration := FormatDuration(a.Duration)
		day := filepath.Base(filepath.Dir(saved.Path))
		state := newPending(a.Kind, duration, filepath.Base(saved.Path), mid, threadID, fwd, m.now())
		existing, err := m.pendingRead(day, mid)
		if err == nil && existing == nil {
			err = m.pendingWrite(day, mid, state)
		}
		if err == nil {
			return formatVoicePending(a.Kind, duration, saved.Path, caption, header), &Job{mid: mid, day: day, state: state}
		}
		m.log.Warn("voice transcript queue unavailable; relaying without transcription", "msg", mid, "err", err)
	}
	return FormatAttachment(a, saved, caption, header), nil
}

// Confirm marks the job's first note sent and queues the transcription. An
// error means the record could not be updated: the caller keeps its inbound
// cursor, so the note is re-relayed under the same id and the record
// written again.
func (m *Media) Confirm(j *Job) error {
	j.state.NoteSent = true
	if err := m.pendingWrite(j.day, j.mid, j.state); err != nil {
		m.log.Warn("voice transcript queue not updated; cursor retained", "msg", j.mid, "err", err)
		return err
	}
	m.enqueue(job{mid: j.mid, day: j.day})
	return nil
}

func (m *Media) enqueue(j job) {
	m.mu.Lock()
	m.jobs = append(m.jobs, j)
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Media) next() (job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.jobs) == 0 {
		return job{}, false
	}
	j := m.jobs[0]
	m.jobs = m.jobs[1:]
	return j, true
}

// Run transcribes queued notes one at a time until ctx ends. A note cut
// off by ctx keeps its record, and Reconcile queues it on the next start.
func (m *Media) Run(ctx context.Context) {
	for {
		j, ok := m.next()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-m.wake:
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		m.process(ctx, j)
	}
}

func (m *Media) process(ctx context.Context, j job) {
	state, err := m.pendingRead(j.day, j.mid)
	if err != nil {
		m.log.Warn("voice pending file refused", "msg", j.mid, "err", err)
		return
	}
	if state == nil || state.GaveUp || !state.NoteSent {
		return // delivered, abandoned, or its first note is still to be redelivered
	}
	path := filepath.Join(m.stateDir, InboundDir, j.day, state.AudioName)
	started := time.Now()
	text, dev, err := m.transcribe(ctx, path)
	if ctx.Err() != nil {
		return
	}
	reason := ""
	var f *failure
	switch {
	case errors.As(err, &f):
		reason = reasonFor(f.code)
	case err != nil:
		reason = reasonFor("exited")
	default:
		if text = CleanLine(text, transcriptMax); text == "" {
			reason = reasonFor("no_speech")
		}
	}
	// One line per note: the device and why, never the text.
	secs := time.Since(started).Round(100 * time.Millisecond).Seconds()
	if reason != "" {
		m.log.Info("voice transcription failed", "msg", j.mid, "reason", reason, "seconds", secs, "device", dev)
	} else {
		m.log.Info("voice transcription done", "msg", j.mid, "seconds", secs, "device", dev)
	}
	header := ""
	if state.Forwarded {
		header = ForwardHeader(state.Forward)
	}
	body := formatVoiceTranscript(state.Kind, state.Duration, j.mid, path, text, reason, header)
	m.deliver(ctx, j, state, body)
}

// deliver relays the transcript, retrying a failed relay with backoff and
// giving up after pendingRelayTries; each attempt is recorded first.
func (m *Media) deliver(ctx context.Context, j job, state *pending, body string) {
	t := Transcript{MessageID: j.mid, ProviderID: pendingProviderID(j.mid), Kind: transcriptKind, Text: body,
		ThreadID: state.ThreadID, Forwarded: state.Forwarded}
	for {
		err := m.relay(ctx, t)
		if err == nil {
			if derr := m.pendingDelete(j.day, j.mid); derr != nil {
				m.log.Warn("voice pending file not removed", "msg", j.mid, "err", derr)
			}
			return
		}
		if ctx.Err() != nil {
			return // shutting down: the record stays for the next start
		}
		state.Attempts++
		if state.Attempts >= pendingRelayTries {
			state.GaveUp = true
		}
		if werr := m.pendingWrite(j.day, j.mid, state); werr != nil {
			m.log.Warn("voice pending file not updated", "msg", j.mid, "err", werr)
			return
		}
		if state.GaveUp {
			m.log.Warn("voice transcript relay gave up", "msg", j.mid, "attempts", state.Attempts)
			return
		}
		wait := m.backoff[min(state.Attempts-1, len(m.backoff)-1)]
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func pendingProviderID(mid int64) string { return strconv.FormatInt(mid, 10) + transcriptIDSuffix }

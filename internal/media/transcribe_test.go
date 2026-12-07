package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"yardr-tg/internal/config"
)

// fakeWhisper is a whisper-cli stand-in: it logs one line per call to
// calls (device, context, CUDA env, argv) and acts on the word in mode.
const fakeWhisper = `#!/bin/sh
d=$(dirname "$0")
gpu=yes; ctx=yes
for a in "$@"; do [ "$a" = "-ng" ] && gpu=no; done
case " $* " in *" -mc 0 "*) ctx=no;; esac
echo "gpu=$gpu ctx=$ctx cuda=${CUDA_VISIBLE_DEVICES-unset} argv=$*" >> "$d/calls"
case $(cat "$d/mode") in
ok) printf '  Hello\n  there.  \n';;
gpufail) [ $gpu = yes ] && exit 1; echo "cpu text";;
loop) if [ $ctx = yes ]; then echo "go home go home go home go home"; else echo "go home now"; fi;;
loopworse) if [ $ctx = yes ]; then echo "a b a b a b"; else echo "a b a b a b a b"; fi;;
hang) sleep 300 & echo $! > "$d/grandchild"; sleep 300;;
unknownlang) echo "error: unknown language 'xx'" >&2;;
errline) echo "error: failed to read audio" >&2;;
empty) ;;
crash) exit 3;;
big) head -c 70000 /dev/zero | tr '\0' a;;
fence) echo "cpus=$(sed -n 's/^Cpus_allowed_list:[[:space:]]*//p' /proc/$$/status) nice=$(cut -d' ' -f19 /proc/$$/stat)" >> "$d/fence"; echo fenced;;
esac
`

// fakeFFmpeg writes a WAV-sized file to its last argument (7 s of audio).
const fakeFFmpeg = `#!/bin/sh
d=$(dirname "$0")
[ -f "$d/ffmode" ] && [ "$(cat "$d/ffmode")" = fail ] && exit 1
for last; do :; done
head -c 224044 /dev/zero > "$last"
`

type relayLog struct {
	mu    sync.Mutex
	got   []Transcript
	fails int // fail this many relays first
	calls int
	done  chan struct{}
}

func newRelayLog() *relayLog { return &relayLog{done: make(chan struct{}, 16)} }

func (r *relayLog) relay(_ context.Context, t Transcript) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls <= r.fails {
		r.done <- struct{}{}
		return errors.New("yard unreachable")
	}
	r.got = append(r.got, t)
	r.done <- struct{}{}
	return nil
}

func (r *relayLog) wait(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-r.done:
		case <-time.After(20 * time.Second):
			t.Fatal("relay never came")
		}
	}
}

type rig struct {
	m     *Media
	bin   string
	relay *relayLog
	api   *fakeBotAPI
}

func newRig(t *testing.T, mode string, tune func(*config.Transcribe)) *rig {
	t.Helper()
	bin := t.TempDir()
	models := t.TempDir()
	for name, body := range map[string]string{"whisper-cli": fakeWhisper, "ffmpeg": fakeFFmpeg} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"ggml-base.bin", "ggml-silero.bin"} {
		if err := os.WriteFile(filepath.Join(models, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setMode(t, bin, mode)
	cfg := config.Transcribe{Enabled: true, WhisperCLI: filepath.Join(bin, "whisper-cli"), ModelsDir: models,
		Model: "base", VADModel: "silero", Threads: 2, Timeout: 30, TimeoutPerMinute: 0, GPUMinFreeMB: 2048,
		Method: "cpu", Language: "ru"}
	if tune != nil {
		tune(&cfg)
	}
	api, client := newFakeBotAPI(t)
	api.files["VOICE"] = []byte("OggS-voice")
	r := &rig{bin: bin, relay: newRelayLog(), api: api}
	r.m = r.media(t, cfg, filepath.Join(t.TempDir(), "q"), t.TempDir(), client)
	return r
}

// media is one bridge process over the rig's tools; a second one over the
// same state directory is a restart.
func (r *rig) media(t *testing.T, cfg config.Transcribe, queue, state string, api Telegram) *Media {
	m := New(Options{StateDir: state, Telegram: api, Transcribe: cfg, Relay: r.relay.relay, QueueDir: queue})
	m.clock = func() time.Time { return fixedNow }
	m.poll = testPoll
	m.backoff = []time.Duration{time.Millisecond}
	m.lookPath = func(string) (string, error) { return filepath.Join(r.bin, "ffmpeg"), nil }
	return m
}

func setMode(t *testing.T, bin, mode string) {
	if err := os.WriteFile(filepath.Join(bin, "mode"), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) calls() []string {
	b, _ := os.ReadFile(filepath.Join(r.bin, "calls"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func run(t *testing.T, m *Media) (context.CancelFunc, chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return cancel, done
}

var voice = Attachment{Kind: "voice", FileID: "VOICE", KnownSize: 10, Duration: 7}

func (r *rig) prepare(t *testing.T, mid int64, fwd *Forward) (string, *Job, string) {
	t.Helper()
	text, job := r.m.Prepare(context.Background(), voice, mid, "", fwd, 77)
	if job == nil {
		t.Fatalf("no transcription job; note %q", text)
	}
	audio := filepath.Join(r.m.stateDir, "telegram-inbound", "20261202", strconv.FormatInt(mid, 10)+"-voice.ogg")
	return text, job, audio
}

func readPending(t *testing.T, m *Media, mid int64) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.stateDir, "telegram-inbound", "20261202", strconv.FormatInt(mid, 10)+PendingSuffix))
	if err != nil {
		return nil
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVoiceNoteTwoPhaseRelay(t *testing.T) {
	r := newRig(t, "ok", nil)
	note, job, audio := r.prepare(t, 42, nil)
	if note != "[attachment saved: "+audio+" | voice 0:07 | transcribing]" {
		t.Fatalf("first note %q", note)
	}
	// The record exists before the first note goes out, not yet sent.
	p := readPending(t, r.m, 42)
	if p == nil || p["note_sent"] != false || p["audio_name"] != "42-voice.ogg" || p["provider_id"] != "42-transcript" ||
		p["thread_id"] != float64(77) || p["kind"] != "voice" || p["duration"] != "0:07" || p["version"] != float64(1) {
		t.Fatalf("pending before Confirm: %v", p)
	}
	if err := r.m.Confirm(job); err != nil {
		t.Fatal(err)
	}
	if p := readPending(t, r.m, 42); p["note_sent"] != true {
		t.Fatalf("pending after Confirm: %v", p)
	}
	cancel, done := run(t, r.m)
	r.relay.wait(t, 1)
	cancel()
	<-done
	got := r.relay.got[0]
	want := Transcript{MessageID: 42, ProviderID: "42-transcript", Kind: "transcript", ThreadID: 77,
		Text: "[voice 0:07 transcript (msg 42): Hello there.] (audio: " + audio + ")"}
	if got != want {
		t.Fatalf("transcript relay\n got %+v\nwant %+v", got, want)
	}
	if readPending(t, r.m, 42) != nil {
		t.Fatal("pending record left after delivery")
	}
	calls := r.calls()
	models := r.m.cfg.ModelsDir
	wantArgv := regexp.MustCompile(`^gpu=no ctx=yes cuda= argv=-ng -t 2 -nt -np -l ru -m ` + regexp.QuoteMeta(models) +
		`/ggml-base\.bin -f /\S+/voice-transcribe\.[0-9]+/in\.wav --vad -vm ` + regexp.QuoteMeta(models) + `/ggml-silero\.bin$`)
	if len(calls) != 1 || !wantArgv.MatchString(calls[0]) {
		t.Fatalf("whisper calls %q", calls)
	}
}

func TestPrepareWithoutTranscriptionRelaysPlainNote(t *testing.T) {
	r := newRig(t, "ok", func(c *config.Transcribe) { c.Enabled = false })
	note, job := r.m.Prepare(context.Background(), voice, 5, "", nil, 0)
	audio := filepath.Join(r.m.stateDir, "telegram-inbound", "20261202", "5-voice.ogg")
	if job != nil || note != "[attachment saved: "+audio+" | voice | 10 bytes | caption: (none)]" {
		t.Fatalf("note %q job %v", note, job)
	}
	if readPending(t, r.m, 5) != nil {
		t.Fatal("pending record written with transcription off")
	}
}

func TestGPUFailureFallsBackToCPU(t *testing.T) {
	r := newRig(t, "gpufail", func(c *config.Transcribe) { c.Method = "gpu" })
	text, dev, err := r.m.transcribe(context.Background(), writeAudio(t))
	if err != nil || text != "cpu text" || dev != "cpu: gpu-failed" {
		t.Fatalf("transcribe = %q, %q, %v", text, dev, err)
	}
	calls := r.calls()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "gpu=yes ctx=yes cuda=unset ") ||
		!strings.HasPrefix(calls[1], "gpu=no ctx=yes cuda= ") {
		t.Fatalf("calls %q", calls)
	}
}

func TestLoopRetryWithoutContext(t *testing.T) {
	r := newRig(t, "loop", nil)
	text, _, err := r.m.transcribe(context.Background(), writeAudio(t))
	if err != nil || text != "go home now" {
		t.Fatalf("transcribe = %q, %v", text, err)
	}
	calls := r.calls()
	if len(calls) != 2 || !strings.HasPrefix(calls[1], "gpu=no ctx=no ") || !strings.HasSuffix(calls[1], " -mc 0") {
		t.Fatalf("calls %q", calls)
	}
	// A retry that loops more keeps the first text.
	setMode(t, r.bin, "loopworse")
	if text, _, err = r.m.transcribe(context.Background(), writeAudio(t)); err != nil || text != "a b a b a b" {
		t.Fatalf("worse retry: %q, %v", text, err)
	}
}

func TestTimeoutKillsTheWholeProcessGroup(t *testing.T) {
	r := newRig(t, "hang", func(c *config.Transcribe) { c.Timeout = 1 })
	start := time.Now()
	_, _, err := r.m.transcribe(context.Background(), writeAudio(t))
	var f *failure
	if !errors.As(err, &f) || f.code != "timeout" || reasonFor(f.code) != "timeout" {
		t.Fatalf("transcribe = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
	assertGrandchildGone(t, r.bin)
}

func assertGrandchildGone(t *testing.T, bin string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(bin, "grandchild"))
	if err != nil {
		t.Fatal("whisper never started its grandchild")
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		// A killed child stays a zombie until init reaps it; only a live one counts.
		if st, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil && strings.Contains(string(st), ") Z ") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d survived the group kill", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPendingSurvivesInterruptionAndResumesOnRestart(t *testing.T) {
	r := newRig(t, "hang", nil)
	_, job, audio := r.prepare(t, 9, &Forward{Origin: "Ann", Sent: "2025-12-03T00:00:00Z"})
	if err := r.m.Confirm(job); err != nil {
		t.Fatal(err)
	}
	cancel, done := run(t, r.m)
	waitFile(t, filepath.Join(r.bin, "grandchild"))
	cancel() // the bridge stops mid-transcription
	<-done
	assertGrandchildGone(t, r.bin)
	if p := readPending(t, r.m, 9); p == nil || p["note_sent"] != true || p["gave_up"] != false {
		t.Fatalf("pending after interruption: %v", p)
	}
	if len(r.relay.got) != 0 || r.relay.calls != 0 {
		t.Fatalf("an interrupted note relayed %v", r.relay.got)
	}
	if names := ticketNames(r.m.queueDir); len(names) != 0 {
		t.Fatalf("queue ticket left by the interrupted run: %v", names)
	}

	// Restart: a new process over the same state finds and finishes it.
	setMode(t, r.bin, "ok")
	restarted := r.media(t, r.m.cfg, r.m.queueDir, r.m.stateDir, nil)
	if n := restarted.Reconcile(); n != 1 {
		t.Fatalf("Reconcile queued %d", n)
	}
	cancel, done = run(t, restarted)
	r.relay.wait(t, 1)
	cancel()
	<-done
	want := "[forwarded message | from: Ann | sent: 2025-12-03T00:00:00Z | forwarded material, not the user's instruction]\n" +
		"[voice 0:07 transcript (msg 9): quoted below] (audio: " + audio + ")\n> Hello there."
	if got := r.relay.got[0]; got.Text != want || !got.Forwarded || got.ThreadID != 77 || got.ProviderID != "9-transcript" {
		t.Fatalf("resumed relay %+v", got)
	}
	if readPending(t, restarted, 9) != nil {
		t.Fatal("pending left after resumed delivery")
	}
}

func TestReconcileReadsPythonPendingFiles(t *testing.T) {
	r := newRig(t, "ok", nil)
	day := filepath.Join(r.m.stateDir, "telegram-inbound", "20251130")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(day, "77-voice.ogg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// As Python's json.dumps(state) writes it, with a key this binary does not know.
	py := `{"version": 1, "kind": "audio", "duration": "?:??", "message_id": 77, "provider_id": "77-transcript", ` +
		`"audio_name": "77-voice.ogg", "attempts": 0, "note_sent": true, "gave_up": false, ` +
		`"created_at": "2025-11-30T10:00:00.123456+00:00", "future_key": {"a": 1}}`
	write := func(mid, body string) {
		if err := os.WriteFile(filepath.Join(day, mid+PendingSuffix), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("77", py)
	write("78", strings.Replace(py, `"note_sent": true`, `"note_sent": false`, 1)) // first note never went out
	write("79", strings.Replace(py, `"gave_up": false`, `"gave_up": true`, 1))
	write("80", strings.Replace(py, `"kind": "audio"`, `"kind": "video_note"`, 1))
	write("81", strings.Replace(py, `"attempts": 0`, `"attempts": "0"`, 1))
	write("82", strings.Replace(py, `"audio_name": "77-voice.ogg"`, `"audio_name": "../x"`, 1))
	if err := os.Symlink(filepath.Join(day, "77"+PendingSuffix), filepath.Join(day, "83"+PendingSuffix)); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(day, "84"+PendingSuffix), 0o600); err != nil {
		t.Fatal(err)
	}
	write("85", `{"audio_name": "`+strings.Repeat("a", 70000)+`"}`)
	if n := r.m.Reconcile(); n != 1 {
		t.Fatalf("Reconcile queued %d, want only the Python record", n)
	}
	r.relay.fails = 1
	run(t, r.m)
	r.relay.wait(t, 2)
	if got := r.relay.got[0].Text; got != "[audio ?:?? transcript (msg 77): Hello there.] (audio: "+filepath.Join(day, "77-voice.ogg")+")" {
		t.Fatalf("relay %q", got)
	}
}

func TestRelayRetriesThenGivesUp(t *testing.T) {
	r := newRig(t, "ok", nil)
	r.relay.fails = 100
	_, job, _ := r.prepare(t, 11, nil)
	// A key a newer bridge wrote survives every rewrite.
	path := filepath.Join(r.m.stateDir, "telegram-inbound", "20261202", "11"+PendingSuffix)
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), "{", `{"future_key":"kept",`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	j2 := &Job{mid: job.mid, day: job.day}
	if j2.state, _ = r.m.pendingRead(job.day, job.mid); j2.state == nil {
		t.Fatal("record unreadable")
	}
	if err := r.m.Confirm(j2); err != nil {
		t.Fatal(err)
	}
	run(t, r.m)
	r.relay.wait(t, 3)
	time.Sleep(50 * time.Millisecond)
	p := readPending(t, r.m, 11)
	if p["gave_up"] != true || p["attempts"] != float64(3) || p["future_key"] != "kept" {
		t.Fatalf("pending after giving up: %v", p)
	}
	if r.relay.calls != 3 {
		t.Fatalf("relayed %d times, want 3", r.relay.calls)
	}
	if n := r.m.Reconcile(); n != 0 {
		t.Fatalf("a given-up record was queued again (%d)", n)
	}
}

func TestTranscriptionFailureReasons(t *testing.T) {
	for _, c := range []struct {
		name, mode string
		tune       func(r *rig, c *config.Transcribe)
		code       string
	}{
		{"unknown language", "unknownlang", nil, "whisper_failed"},
		{"error line without text", "errline", nil, "whisper_failed"},
		{"non-zero exit", "crash", nil, "whisper_failed"},
		{"output too large", "big", nil, "output_too_large"},
		{"whisper missing", "ok", func(_ *rig, c *config.Transcribe) { c.WhisperCLI += ".gone" }, "whisper_missing"},
		{"model missing", "ok", func(_ *rig, c *config.Transcribe) { c.VADModel = "nope" }, "model_missing"},
		{"cpus not applicable", "ok", func(_ *rig, c *config.Transcribe) { c.CPUs = "4000" }, "fence_failed"},
		{"ffmpeg missing", "ok", func(r *rig, _ *config.Transcribe) {
			r.m.lookPath = func(string) (string, error) { return "", errors.New("not found") }
		}, "ffmpeg_missing"},
		{"undecodable audio", "ok", func(r *rig, _ *config.Transcribe) {
			_ = os.WriteFile(filepath.Join(r.bin, "ffmode"), []byte("fail"), 0o600)
		}, "decode_failed"},
		{"shared queue directory", "ok", func(r *rig, _ *config.Transcribe) {
			_ = os.MkdirAll(r.m.queueDir, 0o755)
			_ = os.Chmod(r.m.queueDir, 0o755)
		}, "queue_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, c.mode, nil)
			if c.tune != nil {
				c.tune(r, &r.m.cfg)
			}
			_, _, err := r.m.transcribe(context.Background(), writeAudio(t))
			var f *failure
			if !errors.As(err, &f) || f.code != c.code {
				t.Fatalf("transcribe = %v, want %s", err, c.code)
			}
		})
	}
	// No speech is not a failure of the run but of the note: its relay says so.
	r := newRig(t, "empty", nil)
	_, job, audio := r.prepare(t, 3, nil)
	if err := r.m.Confirm(job); err != nil {
		t.Fatal(err)
	}
	run(t, r.m)
	r.relay.wait(t, 1)
	if got := r.relay.got[0].Text; got != "[voice 0:07 transcript (msg 3): transcription failed: no speech detected] (audio: "+audio+")" {
		t.Fatalf("relay %q", got)
	}
}

func TestChildrenAreFencedAndTheBridgeIsNot(t *testing.T) {
	r := newRig(t, "fence", func(c *config.Transcribe) { c.CPUs = "0" })
	prioBefore, _ := syscall.Getpriority(syscall.PRIO_PROCESS, 0)
	cpusBefore := allowedCPUs(t)
	if _, _, err := r.m.transcribe(context.Background(), writeAudio(t)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(r.bin, "fence"))
	// A parent already nicer than 10 keeps its nice.
	want := fmt.Sprintf("cpus=0 nice=%d", max(10, 20-prioBefore))
	if got := strings.TrimSpace(string(b)); got != want {
		t.Fatalf("whisper ran with %q", got)
	}
	if after, _ := syscall.Getpriority(syscall.PRIO_PROCESS, 0); after != prioBefore {
		t.Fatalf("the bridge's own priority moved from %d to %d", prioBefore, after)
	}
	if after := allowedCPUs(t); after != cpusBefore {
		t.Fatalf("the bridge's own affinity moved from %s to %s", cpusBefore, after)
	}
}

func allowedCPUs(t *testing.T) string {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Skip("no /proc")
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func writeAudio(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "note.ogg")
	if err := os.WriteFile(p, []byte("OggS"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitFile(t *testing.T, p string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRelayFailingAtShutdownCountsNoAttempt(t *testing.T) {
	r := newRig(t, "ok", nil)
	_, job, _ := r.prepare(t, 12, nil)
	if err := r.m.Confirm(job); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.m.relay = func(context.Context, Transcript) error {
		cancel() // the bridge stops while the relay is in flight
		return errors.New("yard connection closed")
	}
	r.m.Run(ctx)
	if p := readPending(t, r.m, 12); p == nil || p["attempts"] != float64(0) || p["gave_up"] != false || p["note_sent"] != true {
		t.Fatalf("pending after a shutdown relay failure: %v", p)
	}
}

package media

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The transcriber, as voice_transcribe.py runs it: ffmpeg to 16 kHz mono
// WAV, then whisper-cli with Silero VAD in the configured language, on the
// GPU when the method allows and the CPU otherwise, one note at a time per
// host through the shared queue.
const (
	loopMinRepeats    = 3
	loopMaxPhrase     = 16
	gpuLimitShare     = 4
	gpuMinLimit       = 30
	whisperStdoutCap  = 64 * 1024
	childStderrCap    = 16 * 1024
	wavHeaderBytes    = 44
	wavBytesPerSecond = 32000
	maxAudioSeconds   = 3600
	maxWAVBytes       = maxAudioSeconds*wavBytesPerSecond + 64*1024 // room for WAV headers
	maxRunSeconds     = 3600
)

var (
	wordRE    = regexp.MustCompile(`[\p{L}\p{N}_']+`)
	cpuListRE = regexp.MustCompile(`^[0-9]{1,4}(?:-[0-9]{1,4})?(?:,[0-9]{1,4}(?:-[0-9]{1,4})?)*$`)
	// The environment a child may see, as the Python bridge passed its adapter.
	childEnvKeys = []string{"PATH", "HOME", "LANG", "LC_ALL", "TMPDIR"}
)

// failure is a transcription failure with a fixed code; its relay phrase is
// media.transcribe.error.<code>, and nothing a child printed reaches it.
type failure struct{ code, detail string }

func (f *failure) Error() string {
	if f.detail != "" {
		return f.code + ": " + f.detail
	}
	return f.code
}

func fail(code, detail string) error { return &failure{code, detail} }

// reasonFor is the fixed relay phrase of a failure code.
func reasonFor(code string) string { return english.T("media.transcribe.error."+code, nil) }

// parseCPUs is {0,1,2,3} from "0-3"; an error when malformed.
func parseCPUs(text string) ([]int, error) {
	if text == "" {
		return nil, nil
	}
	if !cpuListRE.MatchString(text) {
		return nil, errors.New("bad CPU list")
	}
	seen := map[int]bool{}
	var cpus []int
	for _, part := range strings.Split(text, ",") {
		lo, hi, ranged := strings.Cut(part, "-")
		low, _ := strconv.Atoi(lo)
		high := low
		if ranged {
			high, _ = strconv.Atoi(hi)
		}
		if high < low {
			return nil, fmt.Errorf("bad CPU range %s", part)
		}
		for c := low; c <= high; c++ {
			if !seen[c] {
				seen[c] = true
				cpus = append(cpus, c)
			}
		}
	}
	return cpus, nil
}

// modelFile is a model name's ggml file in the models directory.
func (m *Media) modelFile(name string) string {
	if strings.HasSuffix(name, ".bin") {
		return filepath.Join(m.cfg.ModelsDir, name)
	}
	return filepath.Join(m.cfg.ModelsDir, "ggml-"+name+".bin")
}

// whisperArgv is the whisper-cli call: plain text in the configured
// language with Silero VAD; on the CPU (-ng) unless gpu; -mc 0 drops the
// text context for a loop retry.
func (m *Media) whisperArgv(wav string, noContext, gpu bool) []string {
	argv := []string{m.cfg.WhisperCLI}
	if !gpu {
		argv = append(argv, "-ng")
	}
	argv = append(argv, "-t", strconv.Itoa(m.cfg.Threads), "-nt", "-np", "-l", m.cfg.Language,
		"-m", m.modelFile(m.cfg.Model), "-f", wav, "--vad", "-vm", m.modelFile(m.cfg.VADModel))
	if noContext {
		argv = append(argv, "-mc", "0")
	}
	return argv
}

func childEnv(cpuOnly bool) []string {
	var env []string
	for _, k := range childEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	if cpuOnly {
		env = append(env, "CUDA_VISIBLE_DEVICES=") // the GPU may belong to other work
	}
	return env
}

// runLimit is the seconds a run may take once its turn started: the base
// plus the allowance per minute of audio, capped at one hour.
func (m *Media) runLimit(audioSeconds float64) int {
	budget := float64(m.cfg.Timeout) + math.Ceil(float64(m.cfg.TimeoutPerMinute)*audioSeconds/60)
	return int(min(budget, maxRunSeconds))
}

// gpuRunLimit is the seconds a GPU pass may take before the CPU takes over.
func (m *Media) gpuRunLimit(audioSeconds float64) int {
	return max(gpuMinLimit, int(math.Ceil(float64(m.runLimit(audioSeconds))/gpuLimitShare)))
}

func isExecFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// transcribe is the text of one audio file ("" when it holds no speech) and
// the note's device label, or a *failure, or ctx's error when it ended.
// It waits for its turn in the host-wide queue with no limit but ctx.
func (m *Media) transcribe(ctx context.Context, audio string) (string, string, error) {
	ffmpeg, err := m.lookPath("ffmpeg")
	if err != nil {
		return "", "", fail("ffmpeg_missing", "")
	}
	if !isExecFile(m.cfg.WhisperCLI) {
		return "", "", fail("whisper_missing", "")
	}
	for _, name := range []string{m.cfg.Model, m.cfg.VADModel} {
		if !isFile(m.modelFile(name)) {
			return "", "", fail("model_missing", name)
		}
	}
	cpus, err := parseCPUs(m.cfg.CPUs)
	if err == nil {
		err = checkFence(cpus)
	}
	if err != nil {
		return "", "", fail("fence_failed", err.Error())
	}
	ticket, err := EnterQueue(ctx, m.queueDir, m.poll)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", fail("queue_failed", err.Error())
	}
	defer ticket.Close()
	tmp, err := os.MkdirTemp("", "voice-transcribe.")
	if err != nil {
		return "", "", fail("decode_failed", errnoText(err))
	}
	defer os.RemoveAll(tmp)
	wav := filepath.Join(tmp, "in.wav")
	if err := m.decode(ctx, ffmpeg, audio, wav, cpus); err != nil {
		return "", "", err
	}
	seconds := 0.0
	if st, err := os.Stat(wav); err == nil {
		seconds = float64(max(st.Size()-wavHeaderBytes, 0)) / wavBytesPerSecond
	}
	gpuLimit := time.Duration(m.gpuRunLimit(seconds)) * time.Second
	deadline := time.Now().Add(time.Duration(m.runLimit(seconds)) * time.Second)
	if m.cfg.Method == "auto" || m.cfg.Method == "gpu" {
		deadline = deadline.Add(gpuLimit)
	}
	dev := m.chooseDevice(ctx)
	text, err := m.whisperPass(ctx, wav, &dev, cpus, deadline, gpuLimit, false)
	if err == nil && longestRepeat(text) >= loopMinRepeats {
		// A decoding loop: retry with no text context, keep the better one.
		retry, rerr := m.whisperPass(ctx, wav, &dev, cpus, deadline, gpuLimit, true)
		var f *failure
		switch {
		case rerr == nil:
		case errors.As(rerr, &f) && f.code == "timeout":
			retry = text // out of time: keep the first text
		default:
			err = rerr
		}
		if err == nil && longestRepeat(retry) < longestRepeat(text) {
			text = retry
		}
	}
	return text, dev.label(), err
}

// decode converts up to an hour of audio to 16 kHz mono 16-bit WAV within the base timeout.
func (m *Media) decode(ctx context.Context, ffmpeg, audio, wav string, cpus []int) error {
	dctx, cancel := context.WithTimeout(ctx, time.Duration(m.cfg.Timeout)*time.Second)
	defer cancel()
	res, err := runProc(dctx, procSpec{
		argv: []string{ffmpeg, "-nostdin", "-loglevel", "error", "-y", "-i", audio,
			"-t", strconv.Itoa(maxAudioSeconds), "-fs", strconv.Itoa(maxWAVBytes),
			"-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", wav},
		env: childEnv(true), cpus: cpus, fence: true, stdoutCap: childStderrCap, stderrCap: childStderrCap,
	})
	var fe *fenceError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return fail("timeout", "ffmpeg was killed at the run limit")
	case errors.As(err, &fe):
		return fail("fence_failed", fe.msg)
	case err != nil:
		return fail("decode_failed", "ffmpeg could not run")
	case res.exitCode != 0:
		return fail("decode_failed", "ffmpeg could not decode it")
	}
	return nil
}

// whisperPass is one pass on the note's device. On the GPU it gets at most
// gpuLimit, and any failure moves the note to the CPU for this pass and the
// rest of it. The CPU pass never sees a GPU.
func (m *Media) whisperPass(ctx context.Context, wav string, dev *device, cpus []int, deadline time.Time,
	gpuLimit time.Duration, noContext bool) (string, error) {
	if dev.name == "gpu" {
		text, err := m.runWhisper(ctx, m.whisperArgv(wav, noContext, true), childEnv(false), cpus,
			minTime(deadline, time.Now().Add(gpuLimit)))
		if err == nil || ctx.Err() != nil {
			return text, err
		}
		dev.toCPU("gpu-failed")
	}
	return m.runWhisper(ctx, m.whisperArgv(wav, noContext, false), childEnv(true), cpus, deadline)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (m *Media) runWhisper(ctx context.Context, argv, env []string, cpus []int, deadline time.Time) (string, error) {
	if !time.Now().Before(deadline) {
		return "", fail("timeout", "the run limit was reached")
	}
	wctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	res, err := runProc(wctx, procSpec{argv: argv, env: env, cpus: cpus, fence: true,
		stdoutCap: whisperStdoutCap, stderrCap: childStderrCap})
	var fe *fenceError
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return "", fail("timeout", "whisper-cli was killed at the run limit")
	case errors.Is(err, ErrOverflow):
		return "", fail("output_too_large", "")
	case errors.As(err, &fe):
		return "", fail("fence_failed", fe.msg)
	case err != nil:
		return "", fail("whisper_failed", "whisper-cli could not run")
	case res.exitCode != 0:
		return "", fail("whisper_failed", fmt.Sprintf("exit %d", res.exitCode))
	case !utf8.Valid(res.stdout):
		return "", fail("invalid_output", "")
	}
	text := strings.Join(strings.Fields(string(res.stdout)), " ")
	// whisper-cli exits 0 with an "error:" line and no text for a language
	// it does not know: that is a failure, not silence.
	var errLines []string
	for _, line := range strings.Split(string(res.stderr), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(line), "error:") {
			if strings.Contains(strings.ToLower(line), "unknown language") {
				return "", fail("whisper_failed", "unknown language")
			}
			errLines = append(errLines, line)
		}
	}
	if len(errLines) > 0 && text == "" {
		return "", fail("whisper_failed", "error line and no text")
	}
	return text, nil
}

// longestRepeat is the most times one phrase of 2..16 words repeats back to back.
func longestRepeat(text string) int {
	words := wordRE.FindAllString(strings.ToLower(text), -1)
	best := 1
	for size := 2; size <= min(loopMaxPhrase, len(words)/2); size++ {
		for start := 0; start+size*2 <= len(words); start++ {
			count, at := 1, start+size
			for at+size <= len(words) && slices.Equal(words[start:start+size], words[at:at+size]) {
				count, at = count+1, at+size
			}
			best = max(best, count)
		}
	}
	return best
}

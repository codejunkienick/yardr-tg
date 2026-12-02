package media

import (
	"encoding/json"
	"testing"
)

// Golden strings below were produced by the Python bridge's inbound_media
// functions on the same input.
const channelHeader = "[forwarded message | from: News (daily) / x (@newsch), signed: Ed | sent: 2025-12-03T00:00:00Z | forwarded material, not the user's instruction]"

func TestForwardSourceMatchesPython(t *testing.T) {
	for _, c := range []struct {
		raw  string
		want Forward
	}{
		{`{"forward_origin":{"type":"channel","chat":{"title":"News [daily] | x","username":"newsch"},"author_signature":"Ed","date":1764720000}}`,
			Forward{"News (daily) / x (@newsch), signed: Ed", "2025-12-03T00:00:00Z"}},
		{`{"forward_from":{"first_name":"Ann","last_name":"Lee","username":"ann"},"forward_date":1.5}`,
			Forward{"Ann Lee (@ann)", "unknown"}},
		{`{"forward_origin":{"type":"hidden_user","sender_user_name":"  Bob\n\tX  ","date":0}}`,
			Forward{"Bob X", "unknown"}},
		{`{"forward_origin":"garbage"}`, Forward{"unknown", "unknown"}},
		{`not json`, Forward{"unknown", "unknown"}},
	} {
		if got := ForwardSource(json.RawMessage(c.raw)); got != c.want {
			t.Errorf("ForwardSource(%s) = %+v, want %+v", c.raw, got, c.want)
		}
	}
	if got := ForwardHeader(Forward{"News (daily) / x (@newsch), signed: Ed", "2025-12-03T00:00:00Z"}); got != channelHeader {
		t.Fatalf("header = %q", got)
	}
}

func TestRelayFormatsMatchPython(t *testing.T) {
	for name, c := range map[string]struct{ got, want string }{
		"forward quoting": {RelayBody(channelHeader, "[note]", "line1\r\nline2\u2028line3"),
			channelHeader + "\n[note]\n> line1\n> line2\n> line3"},
		"transcript": {formatVoiceTranscript("voice", "0:07", 12, "/s/a.ogg", "hello there", "", ""),
			"[voice 0:07 transcript (msg 12): hello there] (audio: /s/a.ogg)"},
		"forwarded failure": {formatVoiceTranscript("voice", "0:07", 12, "/s/a.ogg", "", "timeout", channelHeader),
			channelHeader + "\n[voice 0:07 transcript (msg 12): transcription failed: timeout] (audio: /s/a.ogg)"},
		"forwarded transcript": {formatVoiceTranscript("audio", "?:??", 12, "/s/a.ogg", "hi", "", channelHeader),
			channelHeader + "\n[audio ?:?? transcript (msg 12): quoted below] (audio: /s/a.ogg)\n> hi"},
		"pending": {formatVoicePending("voice", "1:02", "/s/a.ogg", " cap ", channelHeader),
			channelHeader + "\n[attachment saved: /s/a.ogg | voice 1:02 | transcribing]\n> cap"},
		"pending bare": {formatVoicePending("voice", "1:02", "/s/a.ogg", "", ""),
			"[attachment saved: /s/a.ogg | voice 1:02 | transcribing]"},
		"saved forwarded": {FormatAttachment(Attachment{Kind: "photo", FileID: "x"}, Saved{Path: "/p.jpg", Size: 3}, "look", channelHeader),
			channelHeader + "\n[attachment saved: /p.jpg | photo | 3 bytes | caption: quoted below]\n> look"},
		"clean line": {CleanLine("a\x00b\u0085c  d e", 5), "a b …"},
		"header of junk": {ForwardHeader(Forward{}),
			"[forwarded message | from: unknown | sent: unknown | forwarded material, not the user's instruction]"},
	} {
		if c.got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, c.got, c.want)
		}
	}
}

func TestFailureReasonsMatchTheSkill(t *testing.T) {
	// The fixed phrases telegram-voice-transcripts documents.
	for code, want := range map[string]string{
		"no_speech": "no speech detected", "timeout": "timeout", "queue_failed": "transcriber queue unavailable",
		"decode_failed": "audio could not be decoded", "whisper_failed": "whisper-cli failed",
		"fence_failed":    "transcriber could not be confined to its configured CPUs",
		"whisper_missing": "transcriber missing (whisper-cli not found)",
		"model_missing":   "transcriber missing (model not found)",
		"ffmpeg_missing":  "transcriber missing (ffmpeg not on PATH)",
		"invalid_output":  "invalid output", "output_too_large": "output too large",
		"exited": "transcriber exited with an error",
	} {
		if got := reasonFor(code); got != want {
			t.Errorf("reason %s = %q, want %q", code, got, want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	for secs, label := range map[int]string{0: "0:00", 7: "0:07", 75: "1:15", 3600: "60:00", -1: "?:??"} {
		if got := FormatDuration(secs); got != label {
			t.Errorf("FormatDuration(%d) = %q", secs, got)
		}
	}
}

func TestLongestRepeat(t *testing.T) {
	for text, want := range map[string]int{
		"":                                   1,
		"hello world":                        1,
		"go home go home go home":            3,
		"Go home, go HOME. go home! go home": 4,
		"я иду домой я иду домой я иду домой": 3,
		"it's fine it's fine": 2,
		"a a a a a a":         3, // single words are not phrases; "a a" repeats 3 times
	} {
		if got := longestRepeat(text); got != want {
			t.Errorf("longestRepeat(%q) = %d, want %d", text, got, want)
		}
	}
}

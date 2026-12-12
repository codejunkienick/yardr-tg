package httpapi

import (
	"strings"
	"testing"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

func TestPeerReadbackRetry(t *testing.T) {
	refuse := func(code string) error { return &yard.CallError{Method: "EventsSince", Code: code} }
	cases := map[error]bool{refuse("replacing"): true, refuse("forbidden"): false, yard.ErrUnavailable: true}
	for err, want := range cases {
		if got := peerReadbackRetry(err); got != want {
			t.Errorf("%v: %v, want %v", err, got, want)
		}
	}
}

func TestMailAnsweredPreview(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{{"en", "↩ Re: Paint &lt;it&gt; &amp; dry?"}, {"ru", "↩ Ответ на: Paint &lt;it&gt; &amp; dry?"}} {
		if p := mailParts(i18n.MustFor(tc.lang), letter{header: "H", replyPreview: "Paint <it> & dry?", text: strings.Repeat("x", 4100)}); len(p) < 2 || !strings.Contains(p[0], tc.want) || strings.Contains(p[1], "↩") {
			t.Fatalf("%s parts=%d", tc.lang, len(p))
		}
	}
	if p := mailParts(i18n.MustFor("en"), letter{header: "H", text: "ok"}); strings.Contains(p[0], "↩") {
		t.Fatalf("unexpected reply line: %s", p[0])
	}
}

package media

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/tg"
)

// policy is the real package-level protected-path check.
type policy struct{}

func (policy) IsProtectedPath(p string) bool { return config.IsProtectedPath(p) }

func reason(err error) string {
	var oe *OutboundError
	if errors.As(err, &oe) {
		return oe.Reason
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestOutboundRefusesProtectedPaths(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	shot := write("shot.png", 10)
	key := write("server.pem", 10)
	tokenLink := filepath.Join(dir, "innocent.png")
	if err := os.Symlink(write("bot.token", 10), tokenLink); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(dir, "hard.png")
	if err := os.Link(shot, hard); err != nil {
		t.Fatal(err)
	}
	db := write("telegram-bridge.sqlite3", 10)
	if _, err := PrepareOutbound(policy{}, "", write("ok.png", 10)); err != nil {
		t.Fatalf("plain screenshot refused: %v", err)
	}
	t.Setenv("HOME", dir)
	cfg := &config.Config{Path: dir + "/settings"}
	if err := os.Mkdir(dir+"/.ssh", 0o700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"alias": ".ssh", ".ssh/out": "..", "bounce": ".ssh/out", "loop": "loop", "dangling": "absent",
		"safe": dir, "indirect": "safe", "back": ".ssh/..", "last": ".ssh/out/ok.png",
	} {
		if err := os.Symlink(target, dir+"/"+link); err != nil {
			t.Fatal(err)
		}
	}
	const protected = "attachment_path_is_a_bridge_credential"
	for _, c := range []struct{ path, want string }{
		{key, protected}, {tokenLink, protected}, {hard, protected}, {db, protected},
		{"/proc/self/environ", protected}, {cfg.Path, protected}, {dir + "/secret.png", protected},
		{dir + "/.ssh/missing.png", protected}, {dir + "/alias/sub/missing.png", protected},
		{dir + "/alias/out/missing.png", protected}, {dir + "/alias/out/ok.png", protected},
		{dir + "/bounce/missing.png", protected}, {dir + "/bounce/ok.png", protected}, {dir + "/loop/file", protected},
		{dir + "/back/ok.png", protected}, {dir + "/last", protected},
		{dir + "/indirect/ok.png", ""}, {dir + "/indirect/missing.png", "attachment_file_missing_or_not_regular"},
		{dir + "/foo.env", protected}, {dir + "/telegram-bridge.toml", protected},
		{dir + "/dangling", protected}, {dir + "/dangling/file", protected}, {dir + "/../missing.png", protected},
		{"relative.png", "attachment_path_must_be_absolute"},
		{dir + "/a;b.png", "attachment_path_unsupported_characters"},
		{"", "attachment_path_required"},
		{filepath.Join(dir, "missing.png"), "attachment_file_missing_or_not_regular"},
		{dir, "attachment_file_missing_or_not_regular"},
	} {
		_, err := PrepareOutbound(cfg, "", c.path)
		if got := reason(err); got != c.want {
			t.Errorf("%s: %q, want %q", c.path, got, c.want)
		}
	}
	if !cfg.IsProtectedPath(dir + "/missing.png") {
		t.Fatal("missing path allowed by config")
	}
	if _, err := PrepareOutbound(nil, "", shot); reason(err) != "attachment_path_is_a_bridge_credential" {
		t.Errorf("no policy must fail closed, got %v", err)
	}
	if _, err := PrepareOutbound(policy{}, "sticker", shot); reason(err) != "attachment_kind_unsupported" {
		t.Errorf("unknown kind: %v", err)
	}
}

func TestOutboundSizeCapsAndKinds(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.png")
	f, _ := os.Create(big)
	_ = f.Truncate(10*1024*1024 + 1)
	f.Close()
	if _, err := PrepareOutbound(policy{}, "", big); reason(err) != "attachment_exceeds_size_limit" {
		t.Errorf("photo over 10 MiB: %v", err)
	}
	// The same file as a document is within its 50 MiB.
	o, err := PrepareOutbound(policy{}, tg.KindDocument, big)
	if err != nil || o.Kind != tg.KindDocument || o.Size != 10*1024*1024+1 {
		t.Errorf("as document: %+v, %v", o, err)
	}
	for path, kind := range map[string]string{"/a/b.JPG": "photo", "/a/b.webm": "video", "/a/b.ogg": "document", "/a/b": "document"} {
		if got := InferKind(path); got != kind {
			t.Errorf("InferKind(%s) = %s", path, got)
		}
	}
}

func TestOutboundSniffsExtensionless(t *testing.T) {
	dir := t.TempDir()
	blob := func(name string, head []byte) string {
		body := append(append([]byte{}, head...), bytes.Repeat([]byte("x"), 64)...)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for i, c := range []struct {
		head, kind, ext string
	}{
		{"\x89PNG\r\n\x1a\n", tg.KindPhoto, ".png"},
		{"\xff\xd8\xff\xe0", tg.KindPhoto, ".jpg"},
		{"RIFF\x00\x00\x00\x00WEBP", tg.KindDocument, ".webp"},
		{"GIF89a", tg.KindDocument, ".gif"},
		{"\x00\x00\x00\x18ftyp", tg.KindVideo, ".mp4"},
		{"%PDF-1.4", tg.KindDocument, ".pdf"},
		{"not a magic number", tg.KindDocument, ""},
		{"hi", tg.KindDocument, ""}, // shorter than any signature
	} {
		name := fmt.Sprintf("blob%d", i)
		o, err := PrepareOutbound(policy{}, "", blob(name, []byte(c.head)))
		if err != nil || o.Kind != c.kind || o.File.Name != name+c.ext {
			t.Errorf("case %d: %+v, %v", i, o, err)
		}
	}
	// An explicit kind wins; the sniffed extension still names the upload.
	o, err := PrepareOutbound(policy{}, tg.KindDocument, blob("keep", []byte("\x89PNG\r\n\x1a\n")))
	if err != nil || o.Kind != tg.KindDocument || o.File.Name != "keep.png" {
		t.Errorf("explicit kind: %+v, %v", o, err)
	}
	// A named extension is never sniffed: garbage stays what it claims.
	if o, err := PrepareOutbound(policy{}, "", blob("fake.png", []byte("garbage"))); err != nil || o.Kind != tg.KindPhoto || o.File.Name != "fake.png" {
		t.Errorf("extensioned: %+v, %v", o, err)
	}
	// The resolved kind's cap applies: an 11 MiB extensionless PNG is a photo over 10 MiB.
	big := filepath.Join(dir, "bigblob")
	f, _ := os.Create(big)
	_, _ = f.Write([]byte("\x89PNG\r\n\x1a\n"))
	_ = f.Truncate(10*1024*1024 + 1)
	f.Close()
	if _, err := PrepareOutbound(policy{}, "", big); reason(err) != "attachment_exceeds_size_limit" {
		t.Errorf("extensionless photo over 10 MiB: %v", err)
	}
	if _, err := PrepareOutbound(policy{}, tg.KindDocument, big); err != nil {
		t.Errorf("same blob as document: %v", err)
	}
}

func TestOutboundFIFODoesNotBlock(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe.png")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := PrepareOutbound(policy{}, "", fifo); done <- err }()
	select {
	case err := <-done:
		if reason(err) != "attachment_file_missing_or_not_regular" {
			t.Fatalf("FIFO: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PrepareOutbound blocked on a FIFO")
	}
}

func TestOutboundOpenRechecksAfterSwap(t *testing.T) {
	dir := t.TempDir()
	shot := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(shot, []byte("PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	o, err := PrepareOutbound(policy{}, "", shot)
	if err != nil {
		t.Fatal(err)
	}
	if o.File.Name != "shot.png" {
		t.Fatalf("upload name %q", o.File.Name)
	}
	rc, err := o.File.Open()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "PNG" {
		t.Fatalf("read %q", b)
	}
	// The path now names a secret: the next Open (a resend) refuses it.
	secret := filepath.Join(dir, "api.key")
	if err := os.WriteFile(secret, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(shot); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, shot); err != nil {
		t.Fatal(err)
	}
	if rc, err := o.File.Open(); reason(err) != "attachment_path_is_a_bridge_credential" {
		if rc != nil {
			b, _ := io.ReadAll(rc)
			rc.Close()
			t.Fatalf("Open after swap read %q", b)
		}
		t.Fatalf("Open after swap: %v", err)
	}
}

func TestOutboundUploadNameIsSafe(t *testing.T) {
	dir := t.TempDir()
	odd := filepath.Join(dir, `we"ird name.png`)
	if err := os.WriteFile(odd, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	o, err := PrepareOutbound(policy{}, "", odd)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(o.File.Name, "\"\r\n/\\ ") || o.File.Name != "we_ird_name.png" {
		t.Fatalf("upload name %q", o.File.Name)
	}
}

// swapPolicy swaps the path for a symlink to a secret right after the
// pre-open check allows it: the race the post-open check closes.
type swapPolicy struct {
	path, secret string
	calls        int
}

func (s *swapPolicy) IsProtectedPath(p string) bool {
	s.calls++
	protected := config.IsProtectedPath(p)
	if s.calls == 1 && !protected {
		_ = os.Remove(s.path)
		_ = os.Symlink(s.secret, s.path)
	}
	return protected
}

func TestOutboundPostOpenCheckClosesTheSwapRace(t *testing.T) {
	dir := t.TempDir()
	shot := filepath.Join(dir, "shot.png")
	secret := filepath.Join(dir, "id_ed25519")
	for p, body := range map[string]string{shot: "PNG", secret: "KEY"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PrepareOutbound(&swapPolicy{path: shot, secret: secret}, "", shot); reason(err) != "attachment_path_is_a_bridge_credential" {
		t.Fatalf("swap between check and open: %v", err)
	}
}

func TestOutboundNeverOpensAProtectedPath(t *testing.T) {
	// A FIFO behind a protected name: a writer blocked on it is released
	// only if something opens it for reading.
	fifo := filepath.Join(t.TempDir(), "bot.token")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{})
	go func() {
		f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err == nil {
			f.Close()
		}
		close(opened)
	}()
	if _, err := PrepareOutbound(policy{}, "", fifo); reason(err) != "attachment_path_is_a_bridge_credential" {
		t.Fatalf("protected FIFO: %v", err)
	}
	select {
	case <-opened:
		t.Fatal("the protected path was opened")
	case <-time.After(200 * time.Millisecond):
	}
	// Release the writer.
	if f, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		<-opened
		f.Close()
	}
}

func TestOutboundRefusesLinkedAndDeletedDescriptors(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "shot-*.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	link := f.Name() + ".link"
	if err := os.Link(f.Name(), link); err != nil {
		t.Fatal(err)
	}
	// Snapshot descriptor metadata before each unlink, as in a post-open race.
	for _, name := range []string{link, f.Name()} {
		opened, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		if openedAllowed(policy{}, f, opened, f.Name()) {
			t.Errorf("descriptor allowed after unlinking %s", filepath.Base(name))
		}
	}
}

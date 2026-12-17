package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"yardr-tg/internal/tg"
)

// Inbound attachments, as the Python bridge saves them:
// <state_dir>/telegram-inbound/<YYYYMMDD UTC>/<message_id>-<name>, owner-only.
const (
	MaxInboundBytes  = 50 * 1024 * 1024
	DownloadAttempts = 3
	InboundDir       = "telegram-inbound"
	nameLimit        = 120
)

// Failure values of Saved.
const (
	FailOversize    = "oversize"
	FailFetchFailed = "fetch_failed"
)

var defaultNames = map[string]string{
	"photo": "photo.jpg", "video": "video.mp4", "voice": "voice.ogg", "audio": "audio.mp3", "document": "document.bin",
}

var unsafeNameRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// Telegram is the part of the Bot API client the downloader uses.
type Telegram interface {
	GetFile(ctx context.Context, fileID string) (*tg.File, error)
	DownloadFile(ctx context.Context, filePath string, w io.Writer, maxBytes int64) (int64, error)
}

// Attachment is the one supported file on a message.
type Attachment struct {
	Kind      string
	FileID    string
	KnownSize int64 // 0 when Telegram gave none
	Name      string
	Duration  int // seconds; -1 when Telegram gave none
}

// Saved is one fetch's outcome: Path and Size on success, else Failure.
type Saved struct {
	Path    string
	Size    int64
	Failure string
}

// ExtractAttachment returns the first supported file on m: the largest
// photo size, else a document, video, voice or audio. Video notes,
// stickers and the rest are not attachments here.
func ExtractAttachment(m *tg.Message) (Attachment, bool) {
	if m == nil {
		return Attachment{}, false
	}
	if p := largestPhoto(m.Photo); p != nil {
		return Attachment{Kind: "photo", FileID: p.FileID, KnownSize: p.FileSize, Duration: -1}, true
	}
	for _, c := range []struct {
		kind  string
		media *tg.Media
	}{{"document", m.Document}, {"video", m.Video}, {"voice", m.Voice}, {"audio", m.Audio}} {
		if c.media != nil && c.media.FileID != "" {
			return Attachment{Kind: c.kind, FileID: c.media.FileID, KnownSize: c.media.FileSize, Name: c.media.FileName,
				Duration: durationOf(m.Raw, c.kind)}, true
		}
	}
	return Attachment{}, false
}

func largestPhoto(sizes []tg.PhotoSize) *tg.PhotoSize {
	var best *tg.PhotoSize
	for i := range sizes {
		s := &sizes[i]
		if s.FileID == "" {
			continue
		}
		if best == nil || area(s) > area(best) || (area(s) == area(best) && s.FileSize > best.FileSize) {
			best = s
		}
	}
	return best
}

func area(s *tg.PhotoSize) int64 { return int64(s.Width) * int64(s.Height) }

// durationOf is the integer "duration" of the message's kind object, or -1
// when Telegram gave none or not a plain integer.
func durationOf(raw json.RawMessage, kind string) int {
	var msg map[string]json.RawMessage
	if json.Unmarshal(raw, &msg) != nil {
		return -1
	}
	var media map[string]json.RawMessage
	if json.Unmarshal(msg[kind], &media) != nil {
		return -1
	}
	n, err := strconv.Atoi(string(media["duration"]))
	if err != nil || n < 0 {
		return -1
	}
	return n
}

// SanitizeFilename keeps the final path component of name, replaces any run
// outside [A-Za-z0-9._-] with '_', strips leading dots and underscores, and
// caps the result; fallback when nothing is left.
func SanitizeFilename(name, fallback string) string {
	candidate := strings.TrimSpace(name)
	candidate = strings.ReplaceAll(candidate, `\`, "/")
	if i := strings.LastIndex(candidate, "/"); i >= 0 {
		candidate = candidate[i+1:]
	}
	candidate = strings.TrimLeft(unsafeNameRE.ReplaceAllString(candidate, "_"), "._")
	if candidate == "" {
		candidate = fallback
	}
	if len(candidate) > nameLimit {
		candidate = candidate[:nameLimit] // ASCII only by now, or the ASCII fallback
	}
	return candidate
}

// destName is the saved file's name in its date directory.
func destName(kind string, mid int64, original string) string {
	fallback := defaultNames[kind]
	if fallback == "" {
		fallback = "file.bin"
	}
	name := SanitizeFilename(original, fallback)
	// Pending transcription records share this directory with attachments.
	if strings.HasSuffix(name, ".pending") {
		name += ".bin"
	}
	return strconv.FormatInt(mid, 10) + "-" + name
}

// Fetch downloads one attachment, at most DownloadAttempts tries so a
// persistent failure degrades to a relay note rather than holding inbound
// delivery. A file over MaxInboundBytes, by Telegram's word or in flight,
// is skipped and never lands.
func (m *Media) Fetch(ctx context.Context, a Attachment, mid int64) Saved {
	if a.KnownSize > MaxInboundBytes {
		return Saved{Size: a.KnownSize, Failure: FailOversize}
	}
	day := m.now().UTC().Format("20060102")
	name := destName(a.Kind, mid, a.Name)
	for range DownloadAttempts {
		if ctx.Err() != nil {
			break
		}
		f, err := m.tg.GetFile(ctx, a.FileID)
		if err != nil || f == nil || f.FilePath == "" {
			continue
		}
		size := f.FileSize
		if size == 0 {
			size = a.KnownSize
		}
		if size > MaxInboundBytes {
			return Saved{Size: size, Failure: FailOversize}
		}
		// An overrun in flight is refused by the client and retried like any
		// failed download, as the Python bridge's capped curl was.
		n, err := m.saveDownload(ctx, day, name, f.FilePath)
		if err != nil {
			m.log.Warn("inbound attachment download failed", "msg", mid, "kind", a.Kind, "err", err)
			continue
		}
		return Saved{Path: filepath.Join(m.stateDir, InboundDir, day, name), Size: n}
	}
	return Saved{Failure: FailFetchFailed}
}

func (m *Media) saveDownload(ctx context.Context, day, name, remote string) (int64, error) {
	dfd, err := m.openDay(day, true)
	if err != nil {
		return 0, err
	}
	defer unix.Close(dfd)
	var n int64
	err = atomicWriteAt(dfd, name, "inbound", func(f *os.File) error {
		var derr error
		n, derr = m.tg.DownloadFile(ctx, remote, f, MaxInboundBytes)
		return derr
	})
	return n, err
}

// openDirAt opens name under dfd as a directory, never through a symlink,
// creating it owner-only first when create is set.
func openDirAt(dfd int, name string, create bool) (int, error) {
	if create {
		if err := unix.Mkdirat(dfd, name, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, fmt.Errorf("create %s: %s", name, errnoText(err))
		}
	}
	fd, err := unix.Openat(dfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return -1, fmt.Errorf("refusing %s: not a plain directory", name)
		}
		return -1, fmt.Errorf("open %s: %s", name, errnoText(err))
	}
	if create {
		_ = unix.Fchmod(fd, 0o700)
	}
	return fd, nil
}

// openInbound pins <state_dir>/telegram-inbound. The state directory itself
// is the operator's setting; below it nothing is followed through a symlink.
func (m *Media) openInbound(create bool) (int, error) {
	if m.stateDir == "" {
		return -1, errors.New("state directory required for inbound attachment storage")
	}
	if create {
		if err := os.MkdirAll(m.stateDir, 0o700); err != nil {
			return -1, fmt.Errorf("create state directory: %s", errnoText(err))
		}
	}
	root, err := unix.Open(m.stateDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open state directory: %s", errnoText(err))
	}
	defer unix.Close(root)
	return openDirAt(root, InboundDir, create)
}

// openDay pins one date directory under the inbound root.
func (m *Media) openDay(day string, create bool) (int, error) {
	if !dayRE.MatchString(day) {
		return -1, errors.New("inbound date directory name is malformed")
	}
	in, err := m.openInbound(create)
	if err != nil {
		return -1, err
	}
	defer unix.Close(in)
	return openDirAt(in, day, create)
}

var dayRE = regexp.MustCompile(`^[0-9]{8}$`)

// atomicWriteAt writes name under dfd through an unpredictable temp name
// created O_EXCL|O_NOFOLLOW (a pre-placed file or symlink is refused),
// fsyncs it and renames it into place relative to the same pinned
// directory, so a partial file never carries the final name.
func atomicWriteAt(dfd int, name, prefix string, write func(*os.File) error) error {
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := "." + prefix + "-" + hex.EncodeToString(rnd[:]) + ".tmp"
	fd, err := unix.Openat(dfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("%s temp file could not be created safely: %s", prefix, errnoText(err))
	}
	f := os.NewFile(uintptr(fd), tmp)
	renamed := false
	defer func() {
		if !renamed {
			_ = unix.Unlinkat(dfd, tmp, 0)
		}
	}()
	if err := write(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("%s write failed: %s", prefix, errnoText(err))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("%s write failed: %s", prefix, errnoText(err))
	}
	if err := unix.Renameat(dfd, tmp, dfd, name); err != nil {
		return fmt.Errorf("%s rename failed: %s", prefix, errnoText(err))
	}
	renamed = true
	_ = unix.Fsync(dfd)
	return nil
}

func (m *Media) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

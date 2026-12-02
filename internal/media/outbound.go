package media

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"yardr-tg/internal/tg"
)

// Outbound attachment kinds and their size caps, as the Python bridge's.
var outboundLimits = map[string]int64{
	tg.KindPhoto: 10 * 1024 * 1024, tg.KindVideo: 50 * 1024 * 1024, tg.KindDocument: 50 * 1024 * 1024,
	tg.KindVoice: 50 * 1024 * 1024, tg.KindVideoNote: 50 * 1024 * 1024,
}

// Protector is the outbound path policy; *config.Config is one.
type Protector interface{ IsProtectedPath(path string) bool }

// OutboundError refuses an outbound attachment; Reason is the Python
// bridge's code for it (the send API's answer).
type OutboundError struct{ Reason string }

func (e *OutboundError) Error() string { return "attachment refused: " + e.Reason }

func refuse(reason string) error { return &OutboundError{reason} }

// InferKind is photo for .png/.jpg/.jpeg, video for .webm/.mp4, else document.
func InferKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg":
		return tg.KindPhoto
	case ".webm", ".mp4":
		return tg.KindVideo
	}
	return tg.KindDocument
}

// Outbound is a checked attachment ready to hand to the Bot API client.
type Outbound struct {
	Kind string
	Path string
	Size int64
	File tg.InputFile
}

// PrepareOutbound checks one outbound attachment before anything of it is
// read: a supported kind ("" infers it), an absolute path without ; or ,,
// not protected by policy, a readable regular file within the kind's cap.
// Every Open of the returned file checks the policy again against the
// file actually opened, so a path swapped after this check fails closed.
func PrepareOutbound(policy Protector, kind, path string) (Outbound, error) {
	if kind == "" {
		kind = InferKind(path)
	}
	limit, ok := outboundLimits[kind]
	switch {
	case !ok:
		return Outbound{}, refuse("attachment_kind_unsupported")
	case path == "":
		return Outbound{}, refuse("attachment_path_required")
	case !filepath.IsAbs(path):
		return Outbound{}, refuse("attachment_path_must_be_absolute")
	case strings.ContainsAny(path, ";,"):
		return Outbound{}, refuse("attachment_path_unsupported_characters")
	}
	f, size, err := openOutbound(policy, path, limit)
	if err != nil {
		return Outbound{}, err
	}
	f.Close()
	name := SanitizeFilename(filepath.Base(path), "file")
	return Outbound{Kind: kind, Path: path, Size: size, File: tg.InputFile{
		Name: name,
		Open: func() (io.ReadCloser, error) {
			f, _, err := openOutbound(policy, path, limit)
			return f, err
		},
	}}, nil
}

// openOutbound opens path for reading only when the policy allows it (a
// device or FIFO behind a protected name is never even opened), then
// confirms that the descriptor is the regular file the path names now and
// that the policy still allows it, within limit bytes.
func openOutbound(policy Protector, path string, limit int64) (*os.File, int64, error) {
	if policy == nil || policy.IsProtectedPath(path) {
		return nil, 0, refuse("attachment_path_is_a_bridge_credential")
	}
	// O_NONBLOCK: a FIFO put in the file's place never blocks the open.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, refuse("attachment_file_missing_or_not_regular")
		}
		if os.IsPermission(err) {
			return nil, 0, refuse("attachment_file_not_readable")
		}
		return nil, 0, refuse("attachment_file_unreadable")
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, 0, refuse("attachment_file_unreadable")
	}
	f := os.NewFile(uintptr(fd), filepath.Base(path))
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		f.Close()
		return nil, 0, refuse("attachment_file_missing_or_not_regular")
	}
	if named, err := os.Stat(path); err != nil || !os.SameFile(opened, named) || policy.IsProtectedPath(path) {
		f.Close()
		return nil, 0, refuse("attachment_path_is_a_bridge_credential")
	}
	if opened.Size() > limit {
		f.Close()
		return nil, 0, refuse("attachment_exceeds_size_limit")
	}
	return f, opened.Size(), nil
}

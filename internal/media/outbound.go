package media

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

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
// An extensionless path is sniffed for magic bytes after the safety
// checks: "" infers the kind from them (document when unknown) and the
// upload name gains the sniffed extension.
func PrepareOutbound(policy Protector, kind, path string) (Outbound, error) {
	infer := kind == ""
	if infer && filepath.Ext(path) != "" {
		kind = InferKind(path)
		infer = false
	}
	var limit int64
	if infer {
		for _, l := range outboundLimits {
			if l > limit {
				limit = l
			}
		}
	} else {
		var ok bool
		limit, ok = outboundLimits[kind]
		if !ok {
			return Outbound{}, refuse("attachment_kind_unsupported")
		}
	}
	switch {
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
	ext, sniffed := "", ""
	if filepath.Ext(path) == "" {
		ext, sniffed = sniffOutbound(f)
	}
	f.Close()
	if infer {
		kind = sniffed
		if kind == "" {
			kind = tg.KindDocument
		}
		limit = outboundLimits[kind]
		if size > limit {
			return Outbound{}, refuse("attachment_exceeds_size_limit")
		}
	}
	name := SanitizeFilename(filepath.Base(path), "file")
	if ext != "" && filepath.Ext(name) == "" {
		name += ext
	}
	return Outbound{Kind: kind, Path: path, Size: size, File: tg.InputFile{
		Name: name,
		Open: func() (io.ReadCloser, error) {
			f, _, err := openOutbound(policy, path, limit)
			return f, err
		},
	}}, nil
}

// sniffOutbound reads up to 512 leading bytes from the already-opened
// descriptor and reports the matching extension and attachment kind, or
// "" when the bytes match nothing known. WebP reports document, as
// InferKind does for an explicit .webp.
func sniffOutbound(f *os.File) (string, string) {
	var head [512]byte
	n, _ := f.ReadAt(head[:], 0)
	b := head[:n]
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return ".png", tg.KindPhoto
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return ".jpg", tg.KindPhoto
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return ".webp", tg.KindDocument
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return ".gif", tg.KindDocument
	case len(b) >= 8 && string(b[4:8]) == "ftyp":
		return ".mp4", tg.KindVideo
	case len(b) >= 5 && string(b[:5]) == "%PDF-":
		return ".pdf", tg.KindDocument
	}
	return "", ""
}

// Only the policy can confirm absence is safe to disclose, including
// when a path disappears between the initial check and open.
func pathRefusal(policy Protector, path string) error {
	if p, ok := policy.(interface{ CanReportMissing(string) bool }); ok && p.CanReportMissing(path) {
		return refuse("attachment_file_missing_or_not_regular")
	}
	return refuse("attachment_path_is_a_bridge_credential")
}

// openOutbound opens path for reading only when the policy allows it (a
// device or FIFO behind a protected name is never even opened), then
// confirms that the descriptor is the regular file the path names now and
// that the policy still allows it, within limit bytes.
func openOutbound(policy Protector, path string, limit int64) (*os.File, int64, error) {
	if policy == nil || policy.IsProtectedPath(path) {
		return nil, 0, pathRefusal(policy, path)
	}
	// O_NONBLOCK: a FIFO put in the file's place never blocks the open.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, pathRefusal(policy, path)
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
	if !openedAllowed(policy, f, opened, path) {
		f.Close()
		return nil, 0, refuse("attachment_path_is_a_bridge_credential")
	}
	if opened.Size() > limit {
		f.Close()
		return nil, 0, refuse("attachment_exceeds_size_limit")
	}
	return f, opened.Size(), nil
}

// openedAllowed judges the open descriptor, not the name, which may have been
// swapped since the open: on Linux the kernel's path for the descriptor goes
// through the policy, and a file with other hard links is refused (another
// name could be a protected one). Without /proc it falls back to the name
// still matching the descriptor.
func openedAllowed(policy Protector, f *os.File, opened os.FileInfo, path string) bool {
	if st, ok := opened.Sys().(*syscall.Stat_t); !ok || st.Nlink > 1 {
		return false
	}
	if resolved, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); err == nil {
		// The procfs suffix can mask credential filenames from the path policy.
		return !strings.HasSuffix(resolved, " (deleted)") && !policy.IsProtectedPath(resolved)
	}
	named, err := os.Stat(path)
	return err == nil && os.SameFile(opened, named) && !policy.IsProtectedPath(path)
}

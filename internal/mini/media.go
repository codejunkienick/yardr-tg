package mini

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/media"
	"yardr-tg/internal/yard"
)

var mediaHashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Kept pages are metadata only. HTML is never admitted to the gallery
// or loaded into the authenticated Mini App.
type keptPage struct {
	Name     string `json:"name"`
	PageKind string `json:"page_kind"`
}

func keptPages(files []yard.BlobRef, hasSecret func(string) bool) []keptPage {
	var pages []keptPage
	for _, f := range files {
		if f.NotTaken != "" || !mediaHashRE.MatchString(f.Hash) || (f.PageKind != "deck" && f.PageKind != "board") {
			continue
		}
		if typ, _, err := mime.ParseMediaType(f.Type); err != nil || typ != "text/html" {
			continue
		}
		name, _ := sanitizeInboxText(f.Name, 120, false, hasSecret)
		pages = append(pages, keptPage{Name: name, PageKind: f.PageKind})
	}
	return pages
}

type mediaItem struct {
	Hash    string    `json:"hash"`
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Bytes   int64     `json:"bytes"`
	NoteSeq uint64    `json:"note_seq"`
	Author  string    `json:"author"`
	At      time.Time `json:"at"`
}

func visualType(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "video/mp4":
		return true
	}
	return false
}

func beadMedia(notes []yard.BeadNote) []mediaItem {
	items := []mediaItem{}
	for _, note := range notes {
		for _, file := range note.Files {
			if file.NotTaken == "" && mediaHashRE.MatchString(file.Hash) && visualType(file.Type) {
				items = append(items, mediaItem{
					Hash: file.Hash, Name: file.Name, Type: file.Type, Bytes: file.Bytes,
					NoteSeq: note.Seq, Author: note.Author, At: note.At,
				})
			}
		}
	}
	return items
}

func hasNoteBlob(view *yard.BeadView, id, hash string) bool {
	if view == nil || view.ID != id {
		return false
	}
	for _, note := range view.Notes {
		for _, file := range note.Files {
			if file.Hash == hash && file.NotTaken == "" {
				return true
			}
		}
	}
	return false
}

// Bead blobs are regular entries in a real blobs directory. Apply the
// outbound policy as well, including its checks for protected aliases and
// multiply linked files, every time PrepareOutbound checks the path.
type blobPolicy struct{ cfg *config.Config }

func (p blobPolicy) IsProtectedPath(path string) bool {
	if p.cfg.IsProtectedPath(path) {
		return true
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() {
		return true
	}
	entry, err := os.Lstat(path)
	return err != nil || !entry.Mode().IsRegular()
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request, rest string) {
	id, hash, found := strings.Cut(rest, "/")
	if !found || !beadIDRE.MatchString(id) || !mediaHashRE.MatchString(hash) {
		writeError(w, http.StatusBadRequest, "invalid bead id or media hash")
		return
	}
	if s.yard == nil || !filepath.IsAbs(s.cfg.Yardr.Home) {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	view, err := s.yard.Bead(r.Context(), id)
	if err != nil && !errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	if err != nil || !hasNoteBlob(view, id, hash) {
		writeError(w, http.StatusNotFound, "media not found")
		return
	}

	path := filepath.Join(s.cfg.Yardr.Home, "blobs", hash)
	out, err := media.PrepareOutbound(blobPolicy{s.cfg}, "", path)
	if err != nil {
		writeError(w, http.StatusNotFound, "media not found")
		return
	}
	reader, err := out.File.Open()
	if err != nil {
		writeError(w, http.StatusNotFound, "media not found")
		return
	}
	defer reader.Close()
	file, ok := reader.(*os.File)
	if !ok {
		writeError(w, http.StatusInternalServerError, "media unreadable")
		return
	}
	info, err := file.Stat()
	if err != nil || info.Size() != out.Size {
		writeError(w, http.StatusNotFound, "media not found")
		return
	}
	// Bound the response even if the opened file grows during streaming.
	body := io.NewSectionReader(file, 0, out.Size)
	var head [512]byte
	n, err := body.ReadAt(head[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusInternalServerError, "media unreadable")
		return
	}
	mime := http.DetectContentType(head[:n])
	if !visualType(mime) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported media type")
		return
	}

	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("ETag", `"`+hash+`"`)
	h.Set("Cache-Control", "private, max-age=3600")
	h.Add("Vary", initDataHeader)
	http.ServeContent(w, r, hash, time.Time{}, body)
}

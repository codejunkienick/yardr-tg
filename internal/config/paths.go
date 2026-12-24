package config

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
)

// ExpandHome replaces a leading ~ or ~/ with home; other paths are unchanged.
func ExpandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// SameFile reports whether two paths name one file: equal resolved paths
// (an alias included) or, when both exist, the same device and inode.
func SameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, errA := resolve(a)
	rb, errB := resolve(b)
	if errA == nil && errB == nil && ra == rb {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// EqualSecret compares two secrets in time independent of where they
// differ and of their lengths; an empty secret never matches.
func EqualSecret(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// Home-relative directories nothing may be sent from.
var protectedHomeDirs = []string{
	".ssh", ".gnupg", ".aws", ".kube", ".docker", ".password-store", ".config/gcloud",
	".config/yardr-tg", ".local/share/keyrings",
}

// Home-relative files nothing may be sent.
var protectedHomeFiles = []string{".netrc", ".git-credentials", ".pgpass", ".config/nushell/local.nu"}

// System trees and files nothing may be sent from.
var protectedSystem = []string{"/proc", "/sys", "/dev", "/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/ssh"}

// Base-name fragments and suffixes that mark credentials or bridge state.
var (
	protectedNameParts = []string{"token", "secret", "credential", "password", "passwd"}
	protectedNames     = []string{"telegram-bridge.toml", "yardr-tg.toml"}
	protectedSuffixes  = []string{
		".pem", ".key", ".p12", ".pfx", ".kdbx", ".env",
		".db", ".db-wal", ".db-shm", ".db-journal", ".sqlite", ".sqlite3", ".sqlite-wal", ".sqlite-shm",
		".sqlite3-wal", ".sqlite3-shm",
	}
	protectedPrefixes = []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", ".env"}
)

// IsProtectedPath reports whether path must never leave the machine through
// the bridge: credentials, keys, bridge settings and SQLite files, by its
// written and its resolved (symlink-free) form. It fails closed: an empty,
// relative, ..-bearing, missing or unresolvable path, a dangling symlink
// and a file with more than one hard link are all protected, and so is
// every path while the home directory is unknown.
func IsProtectedPath(path string) bool {
	return classifyPath(path, homeDir(), nil) != pathAllowed
}

// IsProtectedPath is the package check plus this yard's own secret files,
// settings file and state directory database, matched through aliases and
// hard links.
func (c *Config) IsProtectedPath(path string) bool {
	return classifyPath(path, homeDir(), c.protectedFiles()) != pathAllowed
}

// homeDir is $HOME, else the passwd entry's home; empty when neither is an
// absolute path.
func homeDir() string {
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		return home
	}
	if u, err := user.Current(); err == nil && filepath.IsAbs(u.HomeDir) {
		return u.HomeDir
	}
	return ""
}

func (c *Config) protectedFiles() []string {
	files := []string{c.Path, c.TokenFile, c.CallbackSecretFile, c.Yardr.HookSecretFile}
	for _, p := range c.allPicks() {
		files = append(files, p.EnvFile)
	}
	out := files[:0]
	for _, f := range files {
		if f != "" {
			if abs, err := filepath.Abs(f); err == nil {
				out = append(out, abs)
			}
		}
	}
	return out
}

func (c *Config) allPicks() []SwitchPick {
	var picks []SwitchPick
	if c.Yardr.SwitchModel != nil {
		picks = append(picks, c.Yardr.SwitchModel.Picks...)
	}
	for _, sc := range c.Yardr.SwitchCrews {
		picks = append(picks, sc.Picks...)
	}
	return picks
}

// CanReportMissing distinguishes an ordinary absent attachment from a
// protected path for diagnostics only. Neither may be opened.
func (c *Config) CanReportMissing(path string) bool {
	return classifyPath(path, homeDir(), c.protectedFiles()) == pathMissing
}

type pathStatus uint8

const (
	pathProtected pathStatus = iota
	pathMissing
	pathAllowed
)

func classifyPath(path, home string, files []string) pathStatus {
	if home == "" || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return pathProtected
	}
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == ".." {
			return pathProtected
		}
	}
	clean := filepath.Clean(path)
	if matchesDenylist(clean, home) {
		return pathProtected
	}
	resolved, err := resolve(clean)
	if err != nil {
		return pathProtected
	}
	rh, err := resolve(home)
	if err != nil || (rh != home && matchesDenylist(clean, rh)) || matchesDenylist(resolved, rh) {
		return pathProtected
	}
	if clean != resolved && protectedHop(clean, rh) {
		return pathProtected
	}
	st, statErr := os.Stat(path)
	if statErr == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && st.Mode().IsRegular() && uint64(sys.Nlink) > 1 {
			return pathProtected // another name may be a secret's
		}
	}
	for _, f := range files {
		if f == clean || f == resolved {
			return pathProtected
		}
		if rf, err := resolve(f); err == nil && rf == resolved {
			return pathProtected
		}
		if statErr == nil {
			if fst, ferr := os.Stat(f); ferr == nil && os.SameFile(st, fst) {
				return pathProtected
			}
		}
	}
	if statErr == nil {
		return pathAllowed
	}
	// resolve preserves a missing tail. Confirm absence without following
	// a final symlink, even if the entry changed during resolution.
	if errors.Is(statErr, fs.ErrNotExist) {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return pathMissing
		}
	}
	return pathProtected
}

// maxLinkHops bounds symlink expansion, as Linux does.
const maxLinkHops = 40

// A later symlink can lead back out of a protected tree. Follow path one
// link at a time and check every place it passes through, so no hop inside
// a protected tree is skipped. It fails closed.
func protectedHop(path, home string) bool {
	const sep = string(filepath.Separator)
	cur, rest, hops := sep, strings.Split(path, sep), 0
	for len(rest) > 0 {
		next := filepath.Join(cur, rest[0]) // cur has no links, so ".." is exact
		rest = rest[1:]
		probe := next
		if len(rest) > 0 {
			probe = filepath.Join(next, "x") // tree rules only, not a parent's name
		}
		if matchesDenylist(probe, home) {
			return true
		}
		st, err := os.Lstat(next)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		if err != nil || st.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		target, err := os.Readlink(next)
		if hops++; err != nil || hops > maxLinkHops {
			return true
		}
		if filepath.IsAbs(target) {
			cur = sep
		}
		rest = append(strings.Split(target, sep), rest...)
	}
	return false
}

func matchesDenylist(p, home string) bool {
	for _, sys := range protectedSystem {
		if within(p, sys) {
			return true
		}
	}
	if home != "" {
		for _, d := range protectedHomeDirs {
			if within(p, filepath.Join(home, d)) {
				return true
			}
		}
		for _, f := range protectedHomeFiles {
			if p == filepath.Join(home, f) {
				return true
			}
		}
		if rel, err := filepath.Rel(filepath.Join(home, ".config"), p); err == nil && !strings.HasPrefix(rel, "..") {
			if first := strings.SplitN(rel, string(filepath.Separator), 2)[0]; strings.HasSuffix(first, "-telegram") {
				return true // a yardr-telegram yard's credentials and settings
			}
		}
	}
	base := strings.ToLower(filepath.Base(p))
	for _, part := range protectedNameParts {
		if strings.Contains(base, part) {
			return true
		}
	}
	for _, s := range protectedSuffixes {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	for _, n := range protectedNames {
		if base == n {
			return true
		}
	}
	for _, pre := range protectedPrefixes {
		if strings.HasPrefix(base, pre) {
			return true
		}
	}
	return false
}

func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// resolve is the symlink-free form of an absolute path. A missing tail is
// joined to its deepest existing parent; a dangling symlink, or any error
// other than a missing component, is an error so the caller fails closed.
func resolve(p string) (string, error) {
	cur, rest := filepath.Clean(p), ""
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", errors.New("dangling symlink")
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// MaxSecretBytes caps a token or secret file.
const MaxSecretBytes = 4096

// ReadSecret reads a token or secret from an owner-only regular file: one
// word, its surrounding whitespace trimmed. Errors name the file, never
// what it holds.
func ReadSecret(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", fail("secret file is unreadable: %s", path)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", fail("secret file is unreadable: %s", path)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || int(sys.Uid) != os.Getuid() {
		return "", fail("secret file must be an owner-only regular file (mode 0600): %s", path)
	}
	raw := make([]byte, MaxSecretBytes+1)
	n, err := io.ReadFull(f, raw)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", fail("secret file is unreadable: %s", path)
	}
	v := strings.TrimSpace(string(raw[:n]))
	if n > MaxSecretBytes || v == "" || strings.ContainsFunc(v, unicode.IsSpace) {
		return "", fail("secret file is empty or malformed: %s", path)
	}
	return v, nil
}

// EnsureSecret reads the secret at path, first writing a fresh random one
// owner-only when there is none, as the Python bridge's callback secret.
func EnsureSecret(path string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fail("secret file directory is not writable: %s", path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			f.Close()
			_ = os.Remove(path)
			return "", fail("no randomness for %s", path)
		}
		_, werr := f.WriteString(base64.RawURLEncoding.EncodeToString(b[:]) + "\n")
		if serr := f.Sync(); werr == nil {
			werr = serr
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(path)
			return "", fail("secret file not written: %s", path)
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return "", fail("secret file not written: %s", path)
	}
	return ReadSecret(path)
}

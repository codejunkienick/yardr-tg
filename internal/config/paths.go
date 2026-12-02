package config

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
// relative or ..-bearing path, a dangling symlink, an unresolvable path and
// a file with more than one hard link are all protected.
func IsProtectedPath(path string) bool {
	home, _ := os.UserHomeDir()
	return isProtected(path, home, nil)
}

// IsProtectedPath is the package check plus this yard's own secret files,
// settings file and state directory database, matched through aliases and
// hard links.
func (c *Config) IsProtectedPath(path string) bool {
	home, _ := os.UserHomeDir()
	return isProtected(path, home, c.protectedFiles())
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

func isProtected(path, home string, files []string) bool {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return true
	}
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == ".." {
			return true
		}
	}
	clean := filepath.Clean(path)
	resolved, err := resolve(clean)
	if err != nil {
		return true
	}
	if home != "" {
		if rh, err := resolve(home); err == nil {
			home = rh
		}
	}
	for _, p := range []string{clean, resolved} {
		if matchesDenylist(p, home) {
			return true
		}
	}
	st, statErr := os.Stat(resolved)
	if statErr == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && st.Mode().IsRegular() && uint64(sys.Nlink) > 1 {
			return true // another name may be a secret's
		}
	}
	for _, f := range files {
		if rf, err := resolve(f); err == nil && rf == resolved {
			return true
		}
		if statErr == nil {
			if fst, ferr := os.Stat(f); ferr == nil && os.SameFile(st, fst) {
				return true
			}
		}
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

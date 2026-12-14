package main

import (
	"bytes"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr-tg/internal/config"
	"yardr-tg/skills"
)

func TestSkillsExtract(t *testing.T) {
	for _, source := range []string{"settings", "env", "dir"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			settings := filepath.Join(root, "bridge.toml")
			dir := filepath.Join(root, "skills")
			args := []string{"skills", "extract"}
			t.Setenv(config.EnvSettings, "")
			switch source {
			case "settings":
				args = append(args, "--settings", settings)
			case "env":
				t.Setenv(config.EnvSettings, settings)
			case "dir":
				dir = filepath.Join(root, "skill's staging")
				args = append(args, "--settings", settings, "--dir", dir)
			}
			const name = "telegram-formatting"
			path := filepath.Join(dir, name, "SKILL.md")
			must0(t, os.MkdirAll(filepath.Dir(path), 0o755))
			must0(t, os.WriteFile(path, []byte("old"), 0o644))
			custom := filepath.Join(dir, "telegram-local", "SKILL.md")
			must0(t, os.MkdirAll(filepath.Dir(custom), 0o755))
			must0(t, os.WriteFile(custom, []byte("custom"), 0o644))
			var out, stderr bytes.Buffer
			if code := run(args, &out, &stderr); code != 0 {
				t.Fatalf("extract exit %d: %s", code, &stderr)
			}
			glob := dir + "/telegram-*"
			if source == "dir" {
				glob = "'" + root + "/skill'\\''s staging'/telegram-*"
			}
			if want := `for s in ` + glob + `; do yardr skill add "$s"; done` + "\n"; out.String() != want {
				t.Fatalf("install loop = %q, want %q", &out, want)
			}
			want, err := fs.ReadFile(skills.FS, name+"/SKILL.md")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("extracted skill differs from bundle (read error %v)", err)
			}
			if got, err := os.ReadFile(custom); err != nil || string(got) != "custom" {
				t.Fatalf("custom skill changed (read error %v)", err)
			}
			assertMode(t, dir, 0o700)
			assertMode(t, filepath.Dir(path), 0o700)
			assertMode(t, path, 0o600)
		})
	}
}

func TestSkillsStatusAndStartupNotice(t *testing.T) {
	for _, state := range []string{"missing", "up-to-date", "outdated", "unreadable"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			settings := filepath.Join(root, "bridge.toml")
			dir := filepath.Join(root, "skills")
			path := filepath.Join(dir, "telegram-formatting", "SKILL.md")
			if state != "missing" {
				must0(t, writeEmbeddedSkills(dir))
			}
			if state == "unreadable" {
				must0(t, os.Remove(path))
				must0(t, os.Symlink(settings, path))
			}
			var modified []byte
			if state == "outdated" {
				var err error
				modified, err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				modified[0] ^= 1
				must0(t, os.WriteFile(path, modified, 0o600))
			}
			var status, stderr, checked, logged bytes.Buffer
			drift := state != "up-to-date"
			code := run([]string{"skills", "status", "--settings", settings}, &status, &stderr)
			wantCode := 0
			if drift {
				wantCode = exitFail
			}
			if code != wantCode || !strings.Contains(status.String(), "telegram-formatting: "+state+"\n") || stderr.Len() != 0 {
				t.Fatalf("status exit %d, stdout %q, stderr %q", code, &status, &stderr)
			}

			// Stop at existing local validation so neither command contacts Telegram.
			cfg := &config.Config{Path: settings, StateDir: root, TokenFile: filepath.Join(root, "token"),
				Yardr: config.Yardr{HookURL: "http://127.0.0.1:8000/hooks/tgbridge"}}
			if code, err := check(cfg, &checked); code != exitFail || err != nil {
				t.Fatalf("check exit %d, err %v", code, err)
			}
			if _, err := serve(cfg, slog.New(slog.NewTextHandler(&logged, nil))); err == nil {
				t.Fatal("serve accepted a missing token file")
			}
			for name, output := range map[string]string{"check": checked.String(), "serve": logged.String()} {
				count := strings.Count(output, "Bundled Telegram skills")
				if drift && (count != 1 || !strings.Contains(output, "yardr-tg skills extract --settings") ||
					!strings.Contains(output, "yardr skill add")) || !drift && count != 0 {
					t.Fatalf("%s notice for %s: %q", name, state, output)
				}
			}
			if state == "missing" {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("read-only commands changed missing directory: %v", err)
				}
			}
			if state == "outdated" {
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, modified) {
					t.Fatalf("read-only commands changed outdated skill: %v", err)
				}
			}
		})
	}
}

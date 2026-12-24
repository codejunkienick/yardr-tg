package main

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr-tg/internal/config"
	"yardr-tg/internal/tg"
	"yardr-tg/skills"
)

const coreSkills = "telegram-attachments telegram-formatting telegram-run-asks telegram-voice-transcripts"

func skillSettings(t *testing.T, root string, mini bool) string {
	opts, err := parseInitFlags([]string{"--operator", "op"}, io.Discard, initDeps{})
	must0(t, err)
	must0(t, opts.resolveAndValidate(root))
	raw := renderInitConfig(opts, &tg.User{ID: 1, Username: "bot"}, 2, 0, root+"/token", root+"/callback", "http://127.0.0.1:8000/hooks/tgbridge", root+"/hook")
	raw = fmt.Appendf(raw, "[mini]\nenabled = %t\n", mini)
	path := filepath.Join(root, "bridge.toml")
	must0(t, os.WriteFile(path, raw, 0o600))
	return path
}

func TestSkillsExtract(t *testing.T) {
	for _, source := range []string{"settings", "env", "dir", "both"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			settings := skillSettings(t, root, source != "settings")
			t.Setenv(config.EnvSettings, settings)
			dir := filepath.Join(root, "skills")
			args, names, dest := []string{"skills", "extract"}, coreSkills, dir
			if source == "settings" || source == "both" {
				args = append(args, "--settings", settings)
			}
			if source == "dir" || source == "both" {
				dir = filepath.Join(root, "skill's staging")
				args = append(args, "--dir", dir)
				dest = "'" + root + "/skill'\\''s staging'"
			}
			if source == "env" || source == "both" {
				names = "telegram-attachments telegram-formatting telegram-miniapp telegram-run-asks telegram-voice-transcripts"
			}
			path := filepath.Join(dir, "telegram-formatting", "SKILL.md")
			must0(t, os.MkdirAll(filepath.Dir(path), 0o755))
			must0(t, os.WriteFile(path, []byte("old"), 0o644))
			custom := filepath.Join(dir, "telegram-local", "SKILL.md")
			must0(t, os.MkdirAll(filepath.Dir(custom), 0o755))
			must0(t, os.WriteFile(custom, []byte("custom"), 0o644))
			var out, stderr bytes.Buffer
			if code := run(args, &out, &stderr); code != 0 {
				t.Fatalf("extract exit %d: %s", code, &stderr)
			}
			files, err := filepath.Glob(dir + "/telegram-*/SKILL.md")
			must0(t, err)
			if len(files) != len(strings.Fields(names))+1 || out.String() != "for s in "+names+"; do yardr skill add "+dest+`/"$s"; done`+"\n" {
				t.Fatalf("skills %v, loop %q", files, &out)
			}
			for name := range strings.FieldsSeq(names) {
				want, err := skills.FS.ReadFile(name + "/SKILL.md")
				must0(t, err)
				if got, err := os.ReadFile(filepath.Join(dir, name, "SKILL.md")); err != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s differs from bundle (read error %v)", name, err)
				}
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
	for _, state := range []string{"missing", "up-to-date", "outdated", "unreadable", "mini missing"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			settings := skillSettings(t, root, state == "mini missing")
			dir := filepath.Join(root, "skills")
			path := filepath.Join(dir, "telegram-formatting", "SKILL.md")
			if state != "missing" && run([]string{"skills", "extract", "--dir", dir}, io.Discard, os.Stderr) != 0 {
				t.Fatal("core extraction failed")
			}
			if state == "unreadable" {
				must0(t, os.Remove(path))
				must0(t, os.Symlink(settings, path))
			}
			var modified []byte
			if state == "outdated" {
				var err error
				modified, err = os.ReadFile(path)
				must0(t, err)
				modified[0] ^= 1
				must0(t, os.WriteFile(path, modified, 0o600))
			}
			var status, stderr, checked, logged bytes.Buffer
			drift := state != "up-to-date"
			code := run([]string{"skills", "status", "--settings", settings}, &status, &stderr)
			want, count := "telegram-formatting: "+state, 4
			if state == "mini missing" {
				want, count = "telegram-miniapp: missing", 5
			}
			if (drift && code != exitFail) || (!drift && code != 0) || !strings.Contains(status.String(), want+"\n") || strings.Count(status.String(), "\n") != count || stderr.Len() != 0 {
				t.Fatalf("status exit %d, stdout %q, stderr %q", code, &status, &stderr)
			}

			// Stop at existing local validation so neither command contacts Telegram.
			cfg, err := load(settings)
			must0(t, err)
			cfg.Yardr.Home, cfg.Yardr.Socket = "", ""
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
			if _, err := os.Stat(dir); state == "missing" && !os.IsNotExist(err) {
				t.Fatalf("read-only commands changed missing directory: %v", err)
			}
			if got, err := os.ReadFile(path); state == "outdated" && (err != nil || !bytes.Equal(got, modified)) {
				t.Fatalf("read-only commands changed outdated skill: %v", err)
			}
		})
	}
}

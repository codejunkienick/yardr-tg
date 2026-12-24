package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/skills"
)

func runSkills(args []string, out, stderr io.Writer) int {
	catalog := i18n.MustFor(i18n.English)
	help := func(w io.Writer) { fmt.Fprintln(w, catalog.T("skills.usage", nil)) }
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		help(out)
		return 0
	}
	if len(args) == 0 || (args[0] != "extract" && args[0] != "status") {
		help(stderr)
		return exitUsage
	}

	flags := flag.NewFlagSet("yardr-tg skills "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { help(stderr) }
	settings := flags.String("settings", "", "")
	var dir string
	if args[0] == "extract" {
		flags.StringVar(&dir, "dir", "", "")
	}
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return exitUsage
	}
	if flags.NArg() != 0 {
		help(stderr)
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "yardr-tg:", err)
		return exitFail
	}
	// Standalone staging ignores the ambient bridge settings.
	var mini bool
	if dir == "" || *settings != "" {
		cfg, err := load(*settings)
		if err != nil {
			return fail(err)
		}
		mini = cfg.Mini.Enabled
		if dir == "" {
			dir = filepath.Join(filepath.Dir(cfg.Path), "skills")
		}
	}
	bundle, err := bundledSkills(mini)
	if err != nil {
		return fail(err)
	}
	if args[0] == "extract" {
		if err := bundle.write(dir); err != nil {
			return fail(err)
		}
		fmt.Fprintln(out, bundle.addLoop(dir, "yardr"))
		return 0
	}
	current := bundle.inspect(dir, func(name, state string) {
		fmt.Fprintf(out, "%s: %s\n", name, catalog.T("skills."+state, nil))
	})
	if !current {
		return exitFail
	}
	return 0
}

type bundledSkill struct {
	name string
	data []byte
}

type skillBundle []bundledSkill

func bundledSkills(mini bool) (skillBundle, error) {
	entries, err := fs.ReadDir(skills.FS, ".")
	if err != nil {
		return nil, errors.New("skills: cannot list bundled skills")
	}
	var bundle skillBundle
	for _, entry := range entries {
		name := entry.Name()
		if name == "telegram-miniapp" && !mini {
			continue
		}
		if entry.IsDir() && strings.HasPrefix(name, "telegram-") {
			data, err := fs.ReadFile(skills.FS, name+"/SKILL.md")
			if err != nil {
				return nil, fmt.Errorf("skills: cannot read bundled skill %s", name)
			}
			bundle = append(bundle, bundledSkill{name, data})
		}
	}
	return bundle, nil
}

// write refreshes the bundled copies for binary-only installs.
func (bundle skillBundle) write(dir string) error {
	dir = filepath.Clean(dir)
	if err := privateSkillsDir(dir); err != nil {
		return err
	}
	for _, skill := range bundle {
		path := filepath.Join(dir, skill.name)
		if err := privateSkillsDir(path); err != nil {
			return err
		}
		if err := writePrivateFile(filepath.Join(path, "SKILL.md"), skill.data, true); err != nil {
			return err
		}
	}
	return nil
}

func privateSkillsDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("skills: cannot create directory %q", path)
	}
	if st, err := os.Lstat(path); err != nil || !st.IsDir() {
		return fmt.Errorf("skills: expected a directory at %q", path)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return fmt.Errorf("skills: cannot set 0700 on directory %q", path)
	}
	return nil
}

func (bundle skillBundle) inspect(dir string, report func(name, state string)) bool {
	root := skillDirState(dir)
	current := true
	for _, skill := range bundle {
		state := root
		if state == "" {
			path := filepath.Join(dir, skill.name)
			state = skillDirState(path)
			if state == "" {
				state = skillFileState(filepath.Join(path, "SKILL.md"), skill.data)
			}
		}
		current = current && state == "current"
		if report != nil {
			report(skill.name, state)
		}
	}
	return current
}

func skillDirState(path string) string {
	st, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case err != nil || !st.IsDir():
		return "unreadable"
	default:
		return ""
	}
}

func skillFileState(path string, want []byte) string {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "missing"
	}
	if err != nil {
		return "unreadable"
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "unreadable"
	}
	if st.Size() != int64(len(want)) {
		return "outdated"
	}
	got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
	if err != nil {
		return "unreadable"
	}
	if !bytes.Equal(got, want) {
		return "outdated"
	}
	return "current"
}

func skillsNotice(cfg *config.Config) string {
	dir := filepath.Join(filepath.Dir(cfg.Path), "skills")
	bundle, err := bundledSkills(cfg.Mini.Enabled)
	if err == nil && bundle.inspect(dir, nil) {
		return ""
	}
	return i18n.MustFor(cfg.Language).T("skills.notice", map[string]any{
		"extract": "yardr-tg skills extract --settings " + shellSingleQuote(cfg.Path),
		"add":     bundle.addLoop(dir, "yardr"),
	})
}

// List the selected skills so an old Mini App copy stays out of the install loop.
func (bundle skillBundle) addLoop(dir, yardr string) string {
	var names []string
	for _, skill := range bundle {
		names = append(names, skill.name)
	}
	dir = filepath.Clean(dir)
	if strings.HasPrefix(dir, "-") {
		dir = "./" + dir
	}
	dir = strings.TrimSuffix(dir, string(filepath.Separator))
	if strings.ContainsFunc(dir, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./-", r)
	}) {
		dir = shellSingleQuote(dir)
	}
	return fmt.Sprintf(`for s in %s; do %s skill add %s/"$s"; done`, strings.Join(names, " "), yardr, dir)
}

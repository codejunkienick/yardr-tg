package media

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr-tg/internal/config"
)

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfiguredGPUCheckContract(t *testing.T) {
	for _, c := range []struct {
		out, want string
	}{
		{`echo '{"gpu": true}'`, "gpu"},
		{`echo '{"gpu": false}'`, "cpu: busy"},
		{`echo '{"gpu": false, "reason": "vram-low"}'`, "cpu: vram-low"},
		{`echo '{"gpu": true, "reason": "warm"}'`, "gpu: warm"},
		{`echo '{"gpu": true, "reason": "gpu-off"}'`, "cpu: check-error"}, // reserved
		{`echo '{"gpu": true, "reason": "Bad Reason"}'`, "cpu: check-error"},
		{`echo '{"gpu": true, "extra": 1}'`, "cpu: check-error"},
		{`echo '{"gpu": 1}'`, "cpu: check-error"},
		{`echo '[true]'`, "cpu: check-error"},
		{`echo '{"gpu": true}'; exit 1`, "cpu: check-error"},
		{`head -c 5000 /dev/zero | tr '\0' ' '; echo '{"gpu": true}'`, "cpu: check-error"},
	} {
		check := writeScript(t, t.TempDir(), "check", c.out+"\n")
		if got := runGPUCheck(context.Background(), check, 2048).label(); got != c.want {
			t.Errorf("%s: device %q, want %q", c.out, got, c.want)
		}
	}
}

func TestConfiguredGPUCheckSeesOnlyItsEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SECRET_TOKEN", "never-passed")
	check := writeScript(t, dir, "check", `env | cut -d= -f1 | sort | tr '\n' ' ' > seen; pwd >> seen; echo '{"gpu": true}'`+"\n")
	runGPUCheck(context.Background(), check, 4096)
	b, _ := os.ReadFile(filepath.Join(dir, "seen"))
	got := strings.Fields(string(b))
	// sh may add PWD, SHLVL and _ itself; nothing of ours beyond the four.
	for _, k := range got[:len(got)-1] {
		switch k {
		case "PATH", "HOME", "LANG", "GPU_MIN_FREE_MB", "PWD", "SHLVL", "_":
		default:
			t.Errorf("check saw %s", k)
		}
	}
	if got[len(got)-1] != dir {
		t.Errorf("check ran in %s, want %s", got[len(got)-1], dir)
	}
}

func TestNativeGPUCheck(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"1000, 8000", "gpu"},
		{"7000, 8000", "cpu: vram-low"},
		{"9000, 8000", "gpu: unknown"},
		{"1000, 8000\n1000, 8000", "gpu: unknown"}, // several GPUs
		{"garbage", "gpu: unknown"},
	} {
		smi := writeScript(t, t.TempDir(), "nvidia-smi", "echo '"+c.out+"'\n")
		if got := nativeGPUCheck(context.Background(), 2048, smi).label(); got != c.want {
			t.Errorf("nvidia-smi %q: device %q, want %q", c.out, got, c.want)
		}
	}
	failing := writeScript(t, t.TempDir(), "nvidia-smi", "exit 9\n")
	if got := nativeGPUCheck(context.Background(), 2048, failing).label(); got != "gpu: unknown" {
		t.Errorf("failing nvidia-smi: %q", got)
	}
}

func TestChooseDeviceByMethod(t *testing.T) {
	m := New(Options{Transcribe: config.Transcribe{Method: "cpu", GPUMinFreeMB: 2048}})
	if got := m.chooseDevice(context.Background()).label(); got != "cpu: gpu-off" {
		t.Errorf("cpu: %q", got)
	}
	m.cfg.Method = "gpu"
	if got := m.chooseDevice(context.Background()).label(); got != "gpu" {
		t.Errorf("gpu: %q", got)
	}
	m.cfg.Method = "auto"
	m.nvidiaSMI = writeScript(t, t.TempDir(), "nvidia-smi", "echo '7900, 8000'\n")
	if got := m.chooseDevice(context.Background()).label(); got != "cpu: vram-low" {
		t.Errorf("auto, native: %q", got)
	}
	m.cfg.GPUCheck = writeScript(t, t.TempDir(), "check", `echo '{"gpu": true}'`+"\n")
	if got := m.chooseDevice(context.Background()).label(); got != "gpu" {
		t.Errorf("auto, configured: %q", got)
	}
}

func TestRunLimits(t *testing.T) {
	m := New(Options{Transcribe: config.Transcribe{Timeout: 120, TimeoutPerMinute: 120}})
	if got := m.runLimit(90); got != 300 {
		t.Errorf("runLimit(90 s) = %d", got)
	}
	if got := m.gpuRunLimit(90); got != 75 {
		t.Errorf("gpuRunLimit(90 s) = %d", got)
	}
	if got := m.gpuRunLimit(0); got != 30 {
		t.Errorf("gpuRunLimit(0) = %d", got)
	}
}

func TestParseCPUs(t *testing.T) {
	got, err := parseCPUs("0-2,5,1")
	if err != nil || len(got) != 4 || got[0] != 0 || got[3] != 5 {
		t.Fatalf("parseCPUs = %v, %v", got, err)
	}
	for _, bad := range []string{"3-1", "a", "1,,2", "-1"} {
		if _, err := parseCPUs(bad); err == nil {
			t.Errorf("parseCPUs(%q) accepted", bad)
		}
	}
}

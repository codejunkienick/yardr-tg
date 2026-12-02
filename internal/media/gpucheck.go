package media

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The method-auto GPU check, as voice_transcribe.run_gpu_check runs it.
const (
	gpuCheckTimeout  = 15 * time.Second
	gpuCheckMaxBytes = 4 * 1024
	gpuCheckPath     = "/usr/local/bin:/usr/bin:/bin"
	nvidiaSMITimeout = 5 * time.Second
)

var (
	gpuReasonRE       = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	gpuReservedReason = map[string]bool{"gpu-failed": true, "gpu-off": true, "check-error": true}
	nvidiaSMIArgs     = []string{"--query-gpu=memory.used,memory.total", "--format=csv,noheader,nounits"}
	nvidiaSMILineRE   = regexp.MustCompile(`^([0-9]{1,9}), ([0-9]{1,9})$`)
)

// device is one note's device: it starts where the check put it and only
// ever moves from the GPU to the CPU.
type device struct{ name, reason string }

func (d *device) toCPU(reason string) { d.name, d.reason = "cpu", reason }

// label is the device's one log line: gpu, gpu: <reason> or cpu: <reason>.
func (d device) label() string {
	if d.name == "gpu" {
		if d.reason == "gpu" {
			return "gpu"
		}
		return "gpu: " + d.reason
	}
	return "cpu: " + d.reason
}

// chooseDevice is the GPU for method gpu, the check's answer for auto, else the CPU.
func (m *Media) chooseDevice(ctx context.Context) device {
	switch m.cfg.Method {
	case "gpu":
		return device{"gpu", "gpu"}
	case "auto":
		if m.cfg.GPUCheck != "" {
			return runGPUCheck(ctx, m.cfg.GPUCheck, m.cfg.GPUMinFreeMB)
		}
		return nativeGPUCheck(ctx, m.cfg.GPUMinFreeMB, m.nvidiaSMI)
	}
	return device{"cpu", "gpu-off"}
}

func checkPATH() string {
	if isWSL() {
		return gpuCheckPath + ":/usr/lib/wsl/lib"
	}
	return gpuCheckPath
}

func isWSL() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	raw, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(raw)), "microsoft")
}

// runGPUCheck runs the configured check alone (no shell), empty stdin, in
// its own directory, with only PATH, HOME, LANG and GPU_MIN_FREE_MB, for at
// most 15 s and 4 KiB of stdout. Anything but exactly {"gpu": bool} or
// {"gpu": bool, "reason": "<a-z 0-9 ->"} with a reason not of our own is
// the CPU with check-error. Nothing else it prints goes anywhere.
func runGPUCheck(ctx context.Context, check string, minFreeMB int) device {
	cpuErr := device{"cpu", "check-error"}
	home, _ := os.UserHomeDir()
	lang := os.Getenv("LANG")
	if lang == "" {
		lang = "C.UTF-8"
	}
	ctx, cancel := context.WithTimeout(ctx, gpuCheckTimeout)
	defer cancel()
	res, err := runProc(ctx, procSpec{
		argv:      []string{check},
		env:       []string{"PATH=" + checkPATH(), "HOME=" + home, "LANG=" + lang, "GPU_MIN_FREE_MB=" + strconv.Itoa(minFreeMB)},
		dir:       filepath.Dir(check),
		stdoutCap: gpuCheckMaxBytes,
	})
	if err != nil || res.exitCode != 0 || !utf8.Valid(res.stdout) {
		return cpuErr
	}
	var answer map[string]json.RawMessage
	if json.Unmarshal(res.stdout, &answer) != nil {
		return cpuErr
	}
	rawGPU, ok := answer["gpu"]
	if !ok || len(answer) > 2 || (len(answer) == 2 && answer["reason"] == nil) {
		return cpuErr
	}
	var gpu bool
	if !isJSONBool(rawGPU) || json.Unmarshal(rawGPU, &gpu) != nil {
		return cpuErr
	}
	reason := ""
	if raw, ok := answer["reason"]; ok {
		if json.Unmarshal(raw, &reason) != nil || !gpuReasonRE.MatchString(reason) || gpuReservedReason[reason] {
			return cpuErr
		}
	}
	if gpu {
		return device{"gpu", def(reason, "gpu")}
	}
	return device{"cpu", def(reason, "busy")}
}

func isJSONBool(raw json.RawMessage) bool {
	s := string(bytes.TrimSpace(raw))
	return s == "true" || s == "false"
}

// nativeGPUCheck is the transcriber pack's default check (gpu_check.py):
// Metal on Apple Silicon; otherwise nvidia-smi's one GPU with at least
// minFreeMB free, vram-low below it, and unknown (so the GPU is tried and a
// failing run falls back to the CPU) when it cannot tell.
func nativeGPUCheck(ctx context.Context, minFreeMB int, nvidiaSMI string) device {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return device{"gpu", "gpu"}
	}
	unknown := device{"gpu", "unknown"}
	if nvidiaSMI == "" {
		nvidiaSMI = lookPathIn("nvidia-smi", checkPATH())
		if nvidiaSMI == "" {
			return unknown
		}
	}
	ctx, cancel := context.WithTimeout(ctx, nvidiaSMITimeout)
	defer cancel()
	res, err := runProc(ctx, procSpec{
		argv:      append([]string{nvidiaSMI}, nvidiaSMIArgs...),
		env:       []string{"PATH=" + checkPATH()},
		stdoutCap: gpuCheckMaxBytes,
	})
	if err != nil || res.exitCode != 0 || !utf8.Valid(res.stdout) {
		return unknown
	}
	lines := strings.Split(strings.TrimSpace(string(res.stdout)), "\n")
	if len(lines) != 1 {
		return unknown
	}
	match := nvidiaSMILineRE.FindStringSubmatch(strings.TrimSpace(lines[0]))
	if match == nil {
		return unknown
	}
	used, _ := strconv.Atoi(match[1])
	total, _ := strconv.Atoi(match[2])
	if used > total {
		return unknown
	}
	if total-used >= minFreeMB {
		return device{"gpu", "gpu"}
	}
	return device{"cpu", "vram-low"}
}

// lookPathIn finds an executable name in a PATH list, or "".
func lookPathIn(name, path string) string {
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func def(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

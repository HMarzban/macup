package automate

import (
	"context"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
)

// VerifyResult reports the outcome of post-apply health gates for a formula or cask.
type VerifyResult struct {
	Passed        bool     `json:"passed"`
	HardFailure   bool     `json:"hard_failure"`
	Checks        []string `json:"checks,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
	FailureReason string   `json:"failure_reason,omitempty"`
}

// VerifyMachOFile inspects a binary via pure-Go debug/macho and verifies that every non-system
// dynamic library dependency exists on disk.
// Non-Mach-O files (e.g. shell or Python wrapper scripts) are skipped cleanly.
// System dyld shared cache libraries (/usr/lib/*, /System/Library/*) are skipped because macOS 11+
// stores them only in the dyld shared cache, not as standalone files on disk.
func VerifyMachOFile(path string) (missing []string, isMachO bool, err error) {
	ok, err := hasMachOMagic(path)
	if err != nil || !ok {
		return nil, false, err
	}

	var libs []string
	if fat, ferr := macho.OpenFat(path); ferr == nil {
		defer fat.Close()
		for _, arch := range fat.Arches {
			if al, lerr := arch.ImportedLibraries(); lerr == nil {
				libs = append(libs, al...)
			}
		}
	} else {
		f, merr := macho.Open(path)
		if merr != nil {
			return nil, true, fmt.Errorf("corrupt Mach-O binary %s: %w", filepath.Base(path), merr)
		}
		defer f.Close()
		libs, err = f.ImportedLibraries()
		if err != nil {
			return nil, true, fmt.Errorf("read Mach-O imports %s: %w", filepath.Base(path), err)
		}
	}

	binDir := filepath.Dir(path)
	seen := make(map[string]bool, len(libs))
	for _, lib := range libs {
		lib = strings.TrimSpace(lib)
		if lib == "" || seen[lib] {
			continue
		}
		seen[lib] = true

		// Skip macOS dyld shared cache libraries (do not exist on filesystem on macOS 11+).
		if strings.HasPrefix(lib, "/usr/lib/") || strings.HasPrefix(lib, "/System/Library/") {
			continue
		}
		// Skip unresolved @rpath (requires runtime LC_RPATH chain resolution).
		if strings.HasPrefix(lib, "@rpath/") {
			continue
		}
		checkPath := lib
		if strings.HasPrefix(lib, "@loader_path/") {
			checkPath = filepath.Join(binDir, strings.TrimPrefix(lib, "@loader_path/"))
		} else if strings.HasPrefix(lib, "@executable_path/") {
			checkPath = filepath.Join(binDir, strings.TrimPrefix(lib, "@executable_path/"))
		}
		if !filepath.IsAbs(checkPath) {
			continue
		}
		if _, serr := os.Stat(checkPath); serr != nil {
			missing = append(missing, lib)
		}
	}
	return missing, true, nil
}

func hasMachOMagic(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var hdr [4]byte
	n, err := f.Read(hdr[:])
	if err != nil || n < 4 {
		return false, nil
	}
	be := binary.BigEndian.Uint32(hdr[:])
	le := binary.LittleEndian.Uint32(hdr[:])
	switch {
	case be == macho.Magic32 || be == macho.Magic64 || be == macho.MagicFat:
		return true, nil
	case le == macho.Magic32 || le == macho.Magic64 || le == macho.MagicFat:
		return true, nil
	default:
		return false, nil
	}
}

var dyldCrashPatterns = []string{
	"dyld:",
	"library not loaded",
	"symbol not found",
	"bad cpu type in executable",
	"code signature invalid",
	"reason: tried:",
}

// SmokeTestCLI runs `<binPath> --version` with a 3s timeout.
// ONLY crash signals (SIGABRT/SIGKILL/SIGSEGV/SIGBUS/SIGILL) or dyld/ABI loader errors
// count as hard failures; ordinary non-zero exits (e.g. tools expecting `-V`) are benign.
func SmokeTestCLI(ctx context.Context, r runner.Runner, binPath string) (hardFail bool, detail string) {
	if r == nil || strings.TrimSpace(binPath) == "" {
		return false, ""
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    binPath,
		Args:    []string{"--version"},
		Timeout: 3 * time.Second,
	})
	if res.TimedOut {
		return false, "smoke timed out (ignored)"
	}

	// Check for fatal POSIX signals (SIGABRT=6, SIGILL=4, SIGBUS=10, SIGSEGV=11, SIGKILL=9).
	if res.Err != nil {
		var exitErr *exec.ExitError
		if errors.As(res.Err, &exitErr) {
			if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				sig := ws.Signal()
				if isFatalCrashSignal(sig) {
					return true, fmt.Sprintf("%s crashed with signal %s", filepath.Base(binPath), sig)
				}
			}
		}
	}
	if res.ExitCode >= 128 {
		sig := syscall.Signal(res.ExitCode - 128)
		if isFatalCrashSignal(sig) {
			return true, fmt.Sprintf("%s crashed with signal %s (exit %d)", filepath.Base(binPath), sig, res.ExitCode)
		}
	}

	low := strings.ToLower(res.Output)
	for _, pat := range dyldCrashPatterns {
		if strings.Contains(low, pat) {
			return true, fmt.Sprintf("%s dyld error: %s", filepath.Base(binPath), firstLineShort(res.Output))
		}
	}
	return false, "ok"
}

func isFatalCrashSignal(sig syscall.Signal) bool {
	switch sig {
	case syscall.SIGABRT, syscall.SIGKILL, syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGILL, syscall.SIGTRAP:
		return true
	default:
		return false
	}
}

// VerifyFormula runs post-apply health gates on an upgraded Homebrew formula keg:
// 1. Pure-Go debug/macho non-system dylib verification on <keg>/bin/*
// 2. Non-mutating CLI smoke check on primary executables (crash/dyld-only hard failure)
// 3. Targeted `brew linkage --test <name>` when the keg ships shared libraries in lib/
func VerifyFormula(ctx context.Context, r runner.Runner, brewPrefix, brewBin, name, newVer string) VerifyResult {
	res := VerifyResult{Passed: true}
	kegDir := filepath.Join(brewPrefix, "Cellar", name, newVer)
	if _, err := os.Stat(kegDir); err != nil {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("upgraded keg missing: %s", kegDir)
		return res
	}

	binDir := filepath.Join(kegDir, "bin")
	if entries, err := os.ReadDir(binDir); err == nil {
		var smokeTargets []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			full := filepath.Join(binDir, e.Name())
			missing, isMachO, merr := VerifyMachOFile(full)
			if merr != nil {
				res.Passed = false
				res.HardFailure = true
				res.FailureReason = merr.Error()
				return res
			}
			if len(missing) > 0 {
				res.Passed = false
				res.HardFailure = true
				res.FailureReason = fmt.Sprintf("%s missing dylib(s): %s", e.Name(), strings.Join(missing, ", "))
				return res
			}
			if isMachO {
				res.Checks = append(res.Checks, "macho:"+e.Name())
			}
			if strings.EqualFold(e.Name(), name) {
				smokeTargets = append([]string{full}, smokeTargets...)
			} else if len(smokeTargets) < 3 {
				smokeTargets = append(smokeTargets, full)
			}
		}
		if len(smokeTargets) > 3 {
			smokeTargets = smokeTargets[:3]
		}
		for _, bin := range smokeTargets {
			if hardFail, detail := SmokeTestCLI(ctx, r, bin); hardFail {
				res.Passed = false
				res.HardFailure = true
				res.FailureReason = detail
				return res
			}
			res.Checks = append(res.Checks, "smoke:"+filepath.Base(bin))
		}
	}

	// Targeted linkage check only when the keg provides shared libraries.
	if hasSharedLibs(filepath.Join(kegDir, "lib")) && r != nil && brewBin != "" {
		lr := r.Run(ctx, runner.CmdSpec{
			Name:    brewBin,
			Args:    []string{"linkage", "--test", name},
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 15 * time.Second,
		})
		res.Checks = append(res.Checks, "brew-linkage")
		low := strings.ToLower(lr.Output)
		if lr.ExitCode != 0 && (strings.Contains(low, "broken dependencies") || strings.Contains(low, "missing libraries")) {
			res.Passed = false
			res.HardFailure = true
			res.FailureReason = "brew linkage broken: " + firstLineShort(lr.Output)
			return res
		}
	}

	return res
}

func hasSharedLibs(libDir string) bool {
	entries, err := os.ReadDir(libDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".dylib") {
			return true
		}
	}
	return false
}

// CheckCodesignValid checks whether an existing .app bundle has a valid macOS code signature
// before upgrade (non-strict, fast), so VerifyCask only fails on signature regressions.
func CheckCodesignValid(ctx context.Context, r runner.Runner, appPath string) bool {
	if r == nil || strings.TrimSpace(appPath) == "" {
		return false
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "codesign",
		Args:    []string{"--verify", appPath},
		Timeout: 8 * time.Second,
	})
	return res.ExitCode == 0
}

// VerifyCask runs post-apply health gates on an upgraded pure-.app macOS cask:
// 1. Info.plist parses cleanly via pure-Go internal/plist (zero plutil fork)
// 2. Main bundle executable exists and passes Mach-O non-system dylib verification
// 3. `codesign --verify` passes when pre-upgrade bundle had a valid signature
func VerifyCask(ctx context.Context, r runner.Runner, appPath string, hadValidSig bool) VerifyResult {
	res := VerifyResult{Passed: true}
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	dict, ok := plist.ParseFile(plistPath, "CFBundleExecutable", "CFBundleIdentifier", "CFBundleShortVersionString")
	if !ok {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("invalid or missing Info.plist in %s", filepath.Base(appPath))
		return res
	}
	res.Checks = append(res.Checks, "info-plist")

	execName := plist.String(dict, "CFBundleExecutable")
	if execName == "" {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("CFBundleExecutable missing in %s", filepath.Base(appPath))
		return res
	}
	execPath := filepath.Join(appPath, "Contents", "MacOS", execName)
	if _, err := os.Stat(execPath); err != nil {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("bundle executable missing: %s", execName)
		return res
	}

	missing, _, merr := VerifyMachOFile(execPath)
	if merr != nil {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = merr.Error()
		return res
	}
	if len(missing) > 0 {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("%s missing dylib(s): %s", execName, strings.Join(missing, ", "))
		return res
	}
	res.Checks = append(res.Checks, "macho:"+execName)

	if r != nil {
		cs := r.Run(ctx, runner.CmdSpec{
			Name:    "codesign",
			Args:    []string{"--verify", appPath},
			Timeout: 10 * time.Second,
		})
		res.Checks = append(res.Checks, "codesign")
		if cs.ExitCode != 0 {
			if hadValidSig {
				res.Passed = false
				res.HardFailure = true
				res.FailureReason = fmt.Sprintf("codesign verification failed on %s: %s", filepath.Base(appPath), firstLineShort(cs.Output))
				return res
			}
			res.Warnings = append(res.Warnings, "codesign unverified (pre-existing)")
		}
	}

	return res
}

func firstLineShort(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			if len(t) > 120 {
				return t[:120]
			}
			return t
		}
	}
	return ""
}

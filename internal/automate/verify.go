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
	defer func() {
		if r := recover(); r != nil {
			missing = nil
			isMachO = true
			err = fmt.Errorf("corrupt Mach-O binary %s (parser panic: %v)", filepath.Base(path), r)
		}
	}()

	const maxMachOBytes = 512 * 1024 * 1024
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("not a regular file: %s", filepath.Base(path))
	}
	if st.Size() < 4 || st.Size() > maxMachOBytes {
		return nil, false, nil
	}
	var hdr [4]byte
	if n, rerr := f.ReadAt(hdr[:], 0); rerr != nil || n < 4 {
		return nil, false, nil
	}
	be := binary.BigEndian.Uint32(hdr[:])
	le := binary.LittleEndian.Uint32(hdr[:])
	if be != macho.Magic32 && be != macho.Magic64 && be != macho.MagicFat &&
		le != macho.Magic32 && le != macho.Magic64 && le != macho.MagicFat {
		return nil, false, nil
	}

	var libs []string
	if fat, ferr := macho.NewFatFile(f); ferr == nil {
		defer fat.Close()
		for _, arch := range fat.Arches {
			al, lerr := arch.ImportedLibraries()
			if lerr != nil {
				return nil, true, fmt.Errorf("corrupt universal Mach-O %s: %w", filepath.Base(path), lerr)
			}
			libs = append(libs, al...)
		}
	} else {
		mf, merr := macho.NewFile(f)
		if merr != nil {
			return nil, true, fmt.Errorf("corrupt Mach-O binary %s: %w", filepath.Base(path), merr)
		}
		defer mf.Close()
		libs, err = mf.ImportedLibraries()
		if err != nil {
			return nil, true, fmt.Errorf("read Mach-O imports %s: %w", filepath.Base(path), err)
		}
	}

	realPath := path
	if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil && resolved != "" {
		realPath = resolved
	}
	binDir := filepath.Dir(realPath)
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
		Dir:     os.TempDir(),
		Env:     []string{"SUDO_ASKPASS=/usr/bin/false", "NO_COLOR=1"},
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
	if !isSafePathComponent(name) || !isSafePathComponent(newVer) {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("invalid formula verification path (%q / %q)", name, newVer)
		return res
	}
	kegDir := filepath.Join(brewPrefix, "Cellar", name, newVer)
	realKegDir, err := filepath.EvalSymlinks(kegDir)
	if err != nil {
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
			realBin, rerr := filepath.EvalSymlinks(full)
			if rerr != nil || !isPathInsideDir(realBin, realKegDir) {
				continue
			}
			st, serr := os.Stat(realBin)
			if serr != nil || !st.Mode().IsRegular() {
				continue
			}
			missing, isMachO, merr := VerifyMachOFile(realBin)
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
			if st.Mode()&0o111 == 0 {
				continue
			}
			if strings.EqualFold(e.Name(), name) {
				smokeTargets = append([]string{realBin}, smokeTargets...)
			} else if len(smokeTargets) < 3 {
				smokeTargets = append(smokeTargets, realBin)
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
			Args:    []string{"linkage", "--test", "--", name},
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
		Name:    "/usr/bin/codesign",
		Args:    []string{"--verify", "--", appPath},
		Timeout: 8 * time.Second,
	})
	// Fail-closed on timeout: treat pre-existing large signed bundles as signed rather than bypassing VerifyCask.
	return res.ExitCode == 0 || res.TimedOut
}

// VerifyCask runs post-apply health gates on an upgraded pure-.app macOS cask:
// 1. Info.plist parses cleanly via pure-Go internal/plist (zero plutil fork)
// 2. Main bundle executable exists inside the bundle, is a regular file, and passes Mach-O dylib verification
// 3. `/usr/bin/codesign --verify` passes when pre-upgrade bundle had a valid signature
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
	if !isSafePathComponent(execName) {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("CFBundleExecutable invalid or missing in %s", filepath.Base(appPath))
		return res
	}
	execPath := filepath.Join(appPath, "Contents", "MacOS", execName)
	realExec, err := filepath.EvalSymlinks(execPath)
	if err != nil || !isPathInsideDir(realExec, appPath) {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("bundle executable missing or outside bundle: %s", execName)
		return res
	}
	st, err := os.Stat(realExec)
	if err != nil || !st.Mode().IsRegular() {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("bundle executable is not a regular file: %s", execName)
		return res
	}

	missing, _, merr := VerifyMachOFile(realExec)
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
			Name:    "/usr/bin/codesign",
			Args:    []string{"--verify", "--", appPath},
			Timeout: 10 * time.Second,
		})
		res.Checks = append(res.Checks, "codesign")
		if cs.ExitCode != 0 {
			if hadValidSig || cs.TimedOut {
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
		if t := strings.TrimSpace(runner.RedactSecrets(ln)); t != "" {
			if runes := []rune(t); len(runes) > 120 {
				return string(runes[:120])
			}
			return t
		}
	}
	return ""
}

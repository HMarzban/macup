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

// AppSigInfo captures TCC-free macOS bundle code-signing, Gatekeeper, and Bundle ID identity.
type AppSigInfo struct {
	Valid        bool   `json:"valid"`
	GatekeeperOK bool   `json:"gatekeeper_ok,omitempty"`
	TeamID       string `json:"team_id,omitempty"`
	Authority    string `json:"authority,omitempty"`
	BundleID     string `json:"bundle_id,omitempty"`
}

// VerifyResult reports the outcome of post-apply health gates for a formula or cask.
type VerifyResult struct {
	Passed         bool       `json:"passed"`
	HardFailure    bool       `json:"hard_failure"`
	TeamIDMismatch bool       `json:"team_id_mismatch,omitempty"`
	BeforeSig      AppSigInfo `json:"before_sig,omitempty"`
	AfterSig       AppSigInfo `json:"after_sig,omitempty"`
	Checks         []string   `json:"checks,omitempty"`
	Warnings       []string   `json:"warnings,omitempty"`
	FailureReason  string     `json:"failure_reason,omitempty"`
}

const machoLoadCmdRpath = 0x8000001c

// extractMachORPaths extracts LC_RPATH (0x8000001c) search paths from a Mach-O file in pure Go.
func extractMachORPaths(mf *macho.File) []string {
	if mf == nil {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, l := range mf.Loads {
		raw := l.Raw()
		if len(raw) < 12 {
			continue
		}
		cmd := mf.ByteOrder.Uint32(raw[0:4])
		if cmd != machoLoadCmdRpath {
			continue
		}
		off := mf.ByteOrder.Uint32(raw[8:12])
		if int(off) < 12 || int(off) >= len(raw) {
			continue
		}
		tail := raw[off:]
		if nul := indexByteSlice(tail, 0); nul >= 0 {
			tail = tail[:nul]
		}
		p := strings.TrimSpace(string(tail))
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func indexByteSlice(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

func expandMachOPath(raw, binDir string) string {
	switch {
	case raw == "@loader_path" || raw == "@executable_path":
		return binDir
	case strings.HasPrefix(raw, "@loader_path/"):
		return filepath.Join(binDir, strings.TrimPrefix(raw, "@loader_path/"))
	case strings.HasPrefix(raw, "@executable_path/"):
		return filepath.Join(binDir, strings.TrimPrefix(raw, "@executable_path/"))
	default:
		return raw
	}
}

func resolveRPathLib(lib, binDir string, rpaths []string) bool {
	suffix := strings.TrimPrefix(lib, "@rpath/")
	if suffix == "" || len(rpaths) == 0 {
		// No LC_RPATH entries embedded in binary (e.g. framework-injected rpath): skip cleanly.
		return true
	}
	for _, rp := range rpaths {
		expanded := filepath.Clean(expandMachOPath(rp, binDir))
		if expanded == "/System/Library" || strings.HasPrefix(expanded, "/System/Library/") {
			return true
		}
		if expanded == "/usr/lib" || strings.HasPrefix(expanded, "/usr/lib/") {
			// Only exempt /usr/lib/swift for Apple Swift runtime libraries so private app @rpath dylibs stay verified.
			if strings.HasPrefix(expanded, "/usr/lib/swift") && !strings.HasPrefix(filepath.Base(suffix), "libswift") {
				continue
			}
			return true
		}
		if !filepath.IsAbs(expanded) {
			continue
		}
		cand := filepath.Join(expanded, suffix)
		if _, err := os.Stat(cand); err == nil {
			return true
		}
	}
	return false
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
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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

	type archImports struct {
		libs   []string
		rpaths []string
	}
	var arches []archImports
	if fat, ferr := macho.NewFatFile(f); ferr == nil {
		defer fat.Close()
		for _, arch := range fat.Arches {
			al, lerr := arch.ImportedLibraries()
			if lerr != nil {
				return nil, true, fmt.Errorf("corrupt universal Mach-O %s: %w", filepath.Base(path), lerr)
			}
			arches = append(arches, archImports{libs: al, rpaths: extractMachORPaths(arch.File)})
		}
	} else {
		mf, merr := macho.NewFile(f)
		if merr != nil {
			return nil, true, fmt.Errorf("corrupt Mach-O binary %s: %w", filepath.Base(path), merr)
		}
		defer mf.Close()
		libs, err := mf.ImportedLibraries()
		if err != nil {
			return nil, true, fmt.Errorf("read Mach-O imports %s: %w", filepath.Base(path), err)
		}
		arches = append(arches, archImports{libs: libs, rpaths: extractMachORPaths(mf)})
	}

	realPath := path
	if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil && resolved != "" {
		realPath = resolved
	}
	binDir := filepath.Dir(realPath)
	seenMissing := make(map[string]bool)
	for _, a := range arches {
		seen := make(map[string]bool, len(a.libs))
		for _, lib := range a.libs {
			lib = strings.TrimSpace(lib)
			if lib == "" || seen[lib] {
				continue
			}
			seen[lib] = true

			// Skip macOS dyld shared cache libraries (do not exist on filesystem on macOS 11+).
			if strings.HasPrefix(lib, "/usr/lib/") || strings.HasPrefix(lib, "/System/Library/") {
				continue
			}
			if strings.HasPrefix(lib, "@rpath/") {
				if !resolveRPathLib(lib, binDir, a.rpaths) && !seenMissing[lib] {
					seenMissing[lib] = true
					missing = append(missing, lib)
				}
				continue
			}
			checkPath := expandMachOPath(lib, binDir)
			if !filepath.IsAbs(checkPath) {
				continue
			}
			if _, serr := os.Stat(checkPath); serr != nil && !seenMissing[lib] {
				seenMissing[lib] = true
				missing = append(missing, lib)
			}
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
	if res.TimedOut || ctx.Err() != nil {
		return false, "smoke timed out or cancelled (ignored)"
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
	if hasSharedLibs(filepath.Join(kegDir, "lib")) && r != nil && brewBin != "" && ctx.Err() == nil {
		lr := r.Run(ctx, runner.CmdSpec{
			Name:    brewBin,
			Args:    []string{"linkage", "--test", "--", name},
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 15 * time.Second,
		})
		res.Checks = append(res.Checks, "brew-linkage")
		if ctx.Err() != nil || lr.TimedOut {
			res.Warnings = append(res.Warnings, "brew linkage check interrupted")
			return res
		}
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

// ParseCodesignDetail extracts TeamIdentifier and primary Authority from `/usr/bin/codesign -dv --verbose=2`.
func ParseCodesignDetail(output string) (teamID, authority string) {
	for _, ln := range strings.Split(output, "\n") {
		trim := strings.TrimSpace(ln)
		if val, ok := strings.CutPrefix(trim, "TeamIdentifier="); ok {
			val = strings.TrimSpace(val)
			if val != "" && !strings.EqualFold(val, "not set") {
				teamID = val
			}
		} else if authority == "" {
			if val, ok := strings.CutPrefix(trim, "Authority="); ok {
				authority = strings.TrimSpace(val)
			}
		}
	}
	return teamID, authority
}

func assessGatekeeper(ctx context.Context, r runner.Runner, appPath string) (ok bool, timedOut bool, detail string) {
	if r == nil || !filepath.IsAbs(appPath) {
		return false, false, ""
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/sbin/spctl",
		Args:    []string{"--assess", "--type", "execute", "--", appPath},
		Timeout: 8 * time.Second,
	})
	if res.TimedOut {
		return false, true, "timed out"
	}
	return res.ExitCode == 0, false, firstLineShort(res.Output)
}

// InspectAppSignature inspects an .app bundle's code signature, Gatekeeper assessment,
// TeamIdentifier, Authority, and CFBundleIdentifier using SIP-pinned Apple tools + pure-Go plist (100% TCC-free).
func InspectAppSignature(ctx context.Context, r runner.Runner, appPath string) AppSigInfo {
	var info AppSigInfo
	if strings.TrimSpace(appPath) == "" {
		return info
	}
	if dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleIdentifier"); ok {
		info.BundleID = strings.TrimSpace(plist.String(dict, "CFBundleIdentifier"))
	}
	if r == nil {
		return info
	}
	ver := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/bin/codesign",
		Args:    []string{"--verify", "--", appPath},
		Timeout: 12 * time.Second,
	})
	info.Valid = ver.ExitCode == 0 || ver.TimedOut
	if ver.ExitCode == 0 {
		if gkOK, gkTimeout, _ := assessGatekeeper(ctx, r, appPath); gkOK && !gkTimeout {
			info.GatekeeperOK = true
		}
	}

	det := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/bin/codesign",
		Args:    []string{"-dv", "--verbose=2", "--", appPath},
		Timeout: 8 * time.Second,
	})
	if det.ExitCode == 0 || det.Output != "" {
		info.TeamID, info.Authority = ParseCodesignDetail(det.Output)
	}
	return info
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

// IsAppBundleIntact checks for a real app directory and a declared executable inside it.
func IsAppBundleIntact(appPath string) bool {
	if strings.TrimSpace(appPath) == "" {
		return false
	}
	info, err := os.Lstat(appPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	dict, ok := plist.ParseFile(plistPath, "CFBundleExecutable")
	if !ok {
		return false
	}
	_, err = bundleExecutable(appPath, plist.String(dict, "CFBundleExecutable"))
	return err == nil
}

// Backups, interrupted upgrades and newly installed bundles share this check.
func bundleExecutable(appPath, name string) (string, error) {
	if !isSafePathComponent(name) {
		return "", fmt.Errorf("CFBundleExecutable invalid or missing in %s", filepath.Base(appPath))
	}
	path, err := filepath.EvalSymlinks(filepath.Join(appPath, "Contents", "MacOS", name))
	if err != nil || !isPathInsideDir(path, appPath) {
		return "", fmt.Errorf("bundle executable missing or outside bundle: %s", name)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("bundle executable must be a nonempty executable file: %s", name)
	}
	return path, nil
}

// VerifyCask runs post-apply health gates on an upgraded pure-.app macOS cask.
func VerifyCask(ctx context.Context, r runner.Runner, appPath string, hadValidSig bool) VerifyResult {
	return VerifyCaskWithIdentity(ctx, r, appPath, AppSigInfo{Valid: hadValidSig})
}

// VerifyCaskWithIdentity runs post-apply health gates on an upgraded pure-.app macOS cask:
// 1. Info.plist parses cleanly via pure-Go internal/plist (zero plutil fork)
// 2. Main bundle executable exists inside the bundle, is a regular file, and passes Mach-O + LC_RPATH checks
// 3. `/usr/bin/codesign --verify` passes when pre-upgrade bundle had a valid signature
// 4. TCC-free Apple Developer TeamIdentifier & CFBundleIdentifier ownership-change guard
func VerifyCaskWithIdentity(ctx context.Context, r runner.Runner, appPath string, before AppSigInfo) VerifyResult {
	res := VerifyResult{Passed: true, BeforeSig: before}
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	dict, ok := plist.ParseFile(plistPath, "CFBundleExecutable", "CFBundleIdentifier", "CFBundleShortVersionString")
	if !ok {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = fmt.Sprintf("invalid or missing Info.plist in %s", filepath.Base(appPath))
		return res
	}
	res.Checks = append(res.Checks, "info-plist")
	afterBundleID := strings.TrimSpace(plist.String(dict, "CFBundleIdentifier"))
	res.AfterSig.BundleID = afterBundleID

	execName := plist.String(dict, "CFBundleExecutable")
	realExec, err := bundleExecutable(appPath, execName)
	if err != nil {
		res.Passed = false
		res.HardFailure = true
		res.FailureReason = err.Error()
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

	// Bundle ID change (or complete removal) breaks macOS TCC permissions (Accessibility, Screen Recording, FDA).
	if before.BundleID != "" && !strings.EqualFold(before.BundleID, afterBundleID) {
		res.Passed = false
		res.HardFailure = true
		res.TeamIDMismatch = true
		afterDisp := afterBundleID
		if afterDisp == "" {
			afterDisp = "(missing)"
		}
		res.FailureReason = fmt.Sprintf("App BundleID changed (%s -> %s); protects macOS TCC permissions", before.BundleID, afterDisp)
		return res
	}

	if r != nil && ctx.Err() == nil {
		cs := r.Run(ctx, runner.CmdSpec{
			Name:    "/usr/bin/codesign",
			Args:    []string{"--verify", "--", appPath},
			Timeout: 25 * time.Second,
		})
		res.Checks = append(res.Checks, "codesign")
		if ctx.Err() != nil {
			res.Warnings = append(res.Warnings, "codesign verification interrupted")
			return res
		}
		res.AfterSig.Valid = cs.ExitCode == 0
		if cs.TimedOut {
			// Do not falsely roll back healthy >500 MB bundles while syspolicyd/XProtect are scanning.
			res.Warnings = append(res.Warnings, "codesign verification timed out")
		} else if cs.ExitCode != 0 {
			if before.Valid {
				res.Passed = false
				res.HardFailure = true
				res.FailureReason = fmt.Sprintf("codesign verification failed on %s: %s", filepath.Base(appPath), firstLineShort(cs.Output))
				return res
			}
			res.Warnings = append(res.Warnings, "codesign unverified (pre-existing)")
		} else {
			// Regression-only Gatekeeper check: fail closed when a previously trusted bundle
			// is rejected by macOS Gatekeeper (prevents "Move to Trash" prompts).
			gkOK, gkTimeout, gkDetail := assessGatekeeper(ctx, r, appPath)
			res.Checks = append(res.Checks, "spctl")
			if ctx.Err() != nil {
				res.Warnings = append(res.Warnings, "Gatekeeper assessment interrupted")
				return res
			}
			switch {
			case gkTimeout:
				res.Warnings = append(res.Warnings, "Gatekeeper assessment timed out")
			case gkOK:
				res.AfterSig.GatekeeperOK = true
			case before.GatekeeperOK:
				res.Passed = false
				res.HardFailure = true
				if gkDetail == "" {
					gkDetail = "rejected"
				}
				res.FailureReason = fmt.Sprintf("Gatekeeper rejected %s (previously trusted): %s", filepath.Base(appPath), gkDetail)
				return res
			default:
				res.Warnings = append(res.Warnings, "Gatekeeper rejected (pre-existing or unnotarized)")
			}
		}

		if before.TeamID != "" && ctx.Err() == nil {
			det := r.Run(ctx, runner.CmdSpec{
				Name:    "/usr/bin/codesign",
				Args:    []string{"-dv", "--verbose=2", "--", appPath},
				Timeout: 8 * time.Second,
			})
			if det.TimedOut || ctx.Err() != nil {
				res.Warnings = append(res.Warnings, "codesign identity check timed out or interrupted")
				return res
			}
			afterTeam, afterAuth := ParseCodesignDetail(det.Output)
			res.AfterSig.TeamID = afterTeam
			res.AfterSig.Authority = afterAuth
			res.Checks = append(res.Checks, "team-id")
			if afterTeam == "" {
				res.Passed = false
				res.HardFailure = true
				res.TeamIDMismatch = true
				res.FailureReason = fmt.Sprintf("Code signature downgraded (TeamID %s -> ad-hoc/unsigned); protects macOS TCC permissions", before.TeamID)
				return res
			}
			if !strings.EqualFold(before.TeamID, afterTeam) {
				res.Passed = false
				res.HardFailure = true
				res.TeamIDMismatch = true
				res.FailureReason = fmt.Sprintf("Developer Team ID changed (%s -> %s); possible ownership transfer or TCC breakage", before.TeamID, afterTeam)
				return res
			}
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

package providers

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/HMarzban/macup/internal/runner"
)

// systemSIPPrefixes lists Apple SIP / Xcode / CLT path prefixes that developer
// ecosystem updaters must never mutate or blindly execute as package managers
// (avoiding SIP EACCES errors and blocking macOS CLT/JDK GUI dialogs).
var systemSIPPrefixes = []string{
	"/System/",
	"/usr/bin/",
	"/usr/sbin/",
	"/bin/",
	"/sbin/",
	"/Library/Apple/",
	"/Library/Developer/CommandLineTools/",
	"/Applications/Xcode.app/",
}

func hasPathPrefix(p, prefix string) bool {
	if p == "" || prefix == "" {
		return false
	}
	cleanP := filepath.Clean(p)
	cleanPre := filepath.Clean(prefix)
	if cleanP == cleanPre {
		return true
	}
	if !strings.HasSuffix(cleanPre, "/") {
		cleanPre += "/"
	}
	return strings.HasPrefix(cleanP, cleanPre)
}

func resolvedAndRawPaths(p string) []string {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	clean := filepath.Clean(p)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		resClean := filepath.Clean(resolved)
		if resClean != clean {
			out = append(out, resClean)
		}
	}
	return out
}

// isSystemOrSIPPath reports whether binPath (or its symlink target) belongs to
// macOS SIP, Apple system directories, Xcode, or Command Line Tools.
func isSystemOrSIPPath(binPath string) bool {
	for _, p := range resolvedAndRawPaths(binPath) {
		for _, pre := range systemSIPPrefixes {
			if hasPathPrefix(p, pre) {
				return true
			}
		}
	}
	return false
}

// isBrewManagedBinary reports whether binPath (or its symlink target) lives inside
// a Homebrew or Workbrew prefix, Cellar, opt, or Caskroom, or matches any supplied
// Homebrew Cask token installed in <brew.Prefix>/Caskroom/<token>.
func isBrewManagedBinary(binPath string, brew *BrewEnv, caskTokens ...string) bool {
	var prefixes []string
	if brew != nil && strings.TrimSpace(brew.Prefix) != "" {
		prefixes = append(prefixes, resolvedAndRawPaths(brew.Prefix)...)
	}
	prefixes = append(prefixes,
		"/opt/homebrew",
		"/opt/workbrew",
		"/usr/local/Cellar",
		"/usr/local/Caskroom",
		"/usr/local/opt",
	)
	for _, p := range resolvedAndRawPaths(binPath) {
		for _, pre := range prefixes {
			if hasPathPrefix(p, pre) {
				return true
			}
		}
	}
	if brew != nil && strings.TrimSpace(brew.Prefix) != "" {
		for _, tok := range caskTokens {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			if st, err := os.Stat(filepath.Join(brew.Prefix, "Caskroom", tok)); err == nil && st.IsDir() {
				return true
			}
		}
	}
	return false
}

func hasAnyResolvedPrefix(binPaths []string, dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) == "/" {
		return false
	}
	for _, envPath := range resolvedAndRawPaths(dir) {
		for _, p := range binPaths {
			if hasPathPrefix(p, envPath) {
				return true
			}
		}
	}
	return false
}

// isManagedByToolWrapper reports whether binPath (or its symlink target) is owned
// by another tool manager (pipx, uv tool, SDKMAN!, mise, asdf, Cargo, Nix, MacPorts,
// proto, Pixi envs, pyenv) so standalone self-updaters never fight the parent manager.
func isManagedByToolWrapper(binPath string) bool {
	if isMiseManagedBinary(binPath) {
		return true
	}
	binPaths := resolvedAndRawPaths(binPath)
	if len(binPaths) == 0 {
		return false
	}
	markers := []string{
		"/pipx/venvs/",
		"/.local/pipx/",
		"/.local/share/uv/tools/",
		"/uv/tools/",
		"/.sdkman/",
		"/.asdf/",
		"/.cargo/bin/",
		"/nix/store/",
		"/.nix-profile/",
		"/opt/local/",
		"/.proto/shims/",
		"/.proto/tools/",
		"/.pixi/envs/",
		"/.pyenv/",
	}
	for _, envVar := range []string{"SDKMAN_DIR", "UV_TOOL_DIR", "PIPX_HOME", "ASDF_DATA_DIR", "CARGO_HOME", "PYENV_ROOT"} {
		if hasAnyResolvedPrefix(binPaths, os.Getenv(envVar)) {
			return true
		}
	}
	if pixiHome := strings.TrimSpace(os.Getenv("PIXI_HOME")); pixiHome != "" && filepath.IsAbs(pixiHome) && filepath.Clean(pixiHome) != "/" {
		if hasAnyResolvedPrefix(binPaths, filepath.Join(filepath.Clean(pixiHome), "envs")) {
			return true
		}
	}
	if protoHome := strings.TrimSpace(os.Getenv("PROTO_HOME")); protoHome != "" && filepath.IsAbs(protoHome) && filepath.Clean(protoHome) != "/" {
		for _, sub := range []string{"shims", "tools"} {
			if hasAnyResolvedPrefix(binPaths, filepath.Join(filepath.Clean(protoHome), sub)) {
				return true
			}
		}
	}
	for _, p := range binPaths {
		for _, m := range markers {
			if strings.Contains(p, m) {
				return true
			}
		}
	}
	return false
}

func inCurrentGroups(gid uint32) bool {
	if curGid := os.Getgid(); curGid >= 0 && gid == uint32(curGid) {
		return true
	}
	groups, err := os.Getgroups()
	if err != nil {
		return false
	}
	for _, g := range groups {
		if g >= 0 && uint32(g) == gid {
			return true
		}
	}
	return false
}

// isUserWritableDir reports whether dir exists, is a directory outside Apple SIP
// paths, and is writable by the current user (protecting root/MDM-owned trees).
func isUserWritableDir(dir string) bool {
	if strings.TrimSpace(dir) == "" || !filepath.IsAbs(dir) {
		return false
	}
	if isSystemOrSIPPath(dir) {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	uid := os.Getuid()
	if uid == 0 {
		return true
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return st.Mode().Perm()&0o200 != 0
	}
	perm := st.Mode().Perm()
	if uid >= 0 && raw.Uid == uint32(uid) {
		return perm&0o200 != 0
	}
	// Reject world-writable directories owned by root or other users (e.g. /tmp, /Users/Shared).
	if perm&0o002 != 0 {
		return false
	}
	if perm&0o020 != 0 {
		// Reject root:wheel group-writable dirs and require verified group membership otherwise.
		if raw.Uid == 0 && raw.Gid == 0 {
			return false
		}
		return inCurrentGroups(raw.Gid)
	}
	return false
}

// isSafeOwnedPath verifies path is an existing non-symlink file or directory, not
// group/world-writable, optionally executable, and owned by one of allowedUIDs.
func isSafeOwnedPath(path string, wantDir, requireExec bool, allowedUIDs ...uint32) bool {
	if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return false
	}
	if wantDir && filepath.Clean(path) == "/" {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if wantDir {
		if !info.IsDir() {
			return false
		}
	} else if !info.Mode().IsRegular() || (requireExec && info.Mode()&0o111 == 0) {
		return false
	}
	if info.Mode().Perm()&0o022 != 0 {
		return false
	}
	if len(allowedUIDs) == 0 {
		return true
	}
	raw, ok := info.Sys().(*syscall.Stat_t)
	return ok && slices.Contains(allowedUIDs, raw.Uid)
}

// isSafeUserScript verifies path is an existing non-symlink regular file owned by
// the current user and not group/world-writable.
func isSafeUserScript(path string) bool {
	uid := os.Getuid()
	return uid >= 0 && isSafeOwnedPath(path, false, false, uint32(uid))
}

// resolveSafeNVMScript validates nvm.sh before sourcing. In addition to a direct
// user-owned regular file, it permits a user-owned symlink inside a safe user
// directory (common when installing nvm via Homebrew: ~/.nvm/nvm.sh ->
// /opt/homebrew/opt/nvm/libexec/nvm.sh) as long as the resolved target is a
// non-group/world-writable regular file owned by the current user or root inside
// a trusted Homebrew/Workbrew Cellar or NVM_DIR itself.
func resolveSafeNVMScript(path, nvmDir string) (string, bool) {
	return resolveSafeNVMScriptWithCellars(path, nvmDir,
		"/opt/homebrew/Cellar",
		"/usr/local/Cellar",
		"/opt/workbrew/Cellar",
	)
}

func resolveSafeNVMScriptWithCellars(path, nvmDir string, trustedCellars ...string) (string, bool) {
	if isSafeUserScript(path) {
		return path, true
	}
	if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return "", false
	}
	linkInfo, err := os.Lstat(path)
	if err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	uid := os.Getuid()
	if uid < 0 {
		return "", false
	}
	if raw, ok := linkInfo.Sys().(*syscall.Stat_t); ok && raw.Uid != uint32(uid) {
		return "", false
	}
	if !isSafeUserDir(filepath.Dir(path)) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !isSafeOwnedPath(resolved, false, false, uint32(uid), 0) || !isSafeOwnedPath(filepath.Dir(resolved), true, false, uint32(uid), 0) {
		return "", false
	}
	allowedRoots := make([]string, 0, len(trustedCellars)+1)
	for _, root := range trustedCellars {
		if strings.TrimSpace(root) == "" || !filepath.IsAbs(root) {
			continue
		}
		if realRoot, err := filepath.EvalSymlinks(root); err == nil {
			allowedRoots = append(allowedRoots, realRoot)
		} else {
			allowedRoots = append(allowedRoots, filepath.Clean(root))
		}
	}
	if nvmDir != "" && isSafeUserDir(nvmDir) {
		if realNVM, err := filepath.EvalSymlinks(nvmDir); err == nil {
			allowedRoots = append(allowedRoots, realNVM)
		} else {
			allowedRoots = append(allowedRoots, filepath.Clean(nvmDir))
		}
	}
	cleanResolved := filepath.Clean(resolved)
	for _, root := range allowedRoots {
		cleanRoot := filepath.Clean(root)
		if strings.HasPrefix(cleanResolved, cleanRoot+string(filepath.Separator)) {
			return cleanResolved, true
		}
	}
	return "", false
}

// resolveUserToolBin locates a CLI binary via r.LookPath first, falling back to
// canonical home-relative locations (essential for launchd Autopilot where PATH
// is minimal). Apple SIP paths (e.g. /usr/bin/gem) are never returned.
func resolveUserToolBin(r runner.Runner, bin string, homeRelPaths ...string) (string, bool) {
	if r != nil {
		if p, err := r.LookPath(bin); err == nil && p != "" && !isSystemOrSIPPath(p) {
			return p, true
		}
	}
	if home := userHomeDir(); home != "" && filepath.IsAbs(home) {
		for _, rel := range homeRelPaths {
			rel = strings.TrimSpace(rel)
			if rel == "" {
				continue
			}
			cand := rel
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(home, filepath.FromSlash(rel))
			}
			if isExecutableRegularFile(cand) && !isSystemOrSIPPath(cand) {
				return cand, true
			}
		}
	}
	return "", false
}

// resolveSafeToolCmd returns bin when LookPath resolves it to the non-SIP binary
// (keeping ExecRunner PATH resolution and clean CmdSpec names), else its absolute user path.
func resolveSafeToolCmd(r runner.Runner, bin string, homeRelPaths ...string) (cmdName, resolvedPath string, ok bool) {
	if r != nil {
		if p, err := r.LookPath(bin); err == nil && p != "" && !isSystemOrSIPPath(p) {
			return bin, p, true
		}
	}
	if p, found := resolveUserToolBin(nil, bin, homeRelPaths...); found {
		return p, p, true
	}
	return "", "", false
}

// hasAnyRegularFile reports whether dir contains at least one non-hidden regular file or symlink.
func hasAnyRegularFile(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") && !e.IsDir() {
			return true
		}
	}
	return false
}

// hasFileWithSuffix reports whether dir contains a non-hidden file ending with suffix.
func hasFileWithSuffix(dir, suffix string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), suffix) {
			return true
		}
	}
	return false
}

// sanitizeVersion strips ANSI/control sequences and whitespace from a parsed version string.
func sanitizeVersion(raw string) string {
	return strings.TrimSpace(runner.CleanActivityLine(firstLine(raw)))
}

// isValidToolName validates package, plugin, extension, or candidate names against a strict allowlist.
func isValidToolName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 128 || strings.HasPrefix(s, "-") {
		return false
	}
	if strings.Contains(s, "..") || strings.Contains(s, "//") {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '.', r == '_', r == '-', r == '/', r == '@', r == '+', r == ':':
		default:
			return false
		}
	}
	return true
}

// nonInteractiveEnv builds a safe non-interactive subprocess environment overlay.
func nonInteractiveEnv(extra ...string) []string {
	env := make([]string, 0, 3+len(extra))
	env = append(env,
		"NO_COLOR=1",
		"SUDO_ASKPASS=/usr/bin/false",
		"GIT_TERMINAL_PROMPT=0",
	)
	env = append(env, extra...)
	return env
}

// isSafeUserDir verifies dir is an existing non-symlink directory owned by the
// current user and not group/world-writable.
func isSafeUserDir(dir string) bool {
	uid := os.Getuid()
	return uid >= 0 && isSafeOwnedPath(dir, true, false, uint32(uid))
}

// isSafeUserDirTree verifies required directories and any existing optional directories pass isSafeUserDir.
func isSafeUserDirTree(required []string, optional []string) bool {
	for _, d := range required {
		if !isSafeUserDir(d) {
			return false
		}
	}
	for _, d := range optional {
		if _, err := os.Lstat(d); err == nil && !isSafeUserDir(d) {
			return false
		}
	}
	return true
}

// isRootOwnedSafeBinary verifies binPath (and all supplied ancestor directories) are
// non-symlink, owned by uid 0 (root), and not group/world-writable before sudo execution.
func isRootOwnedSafeBinary(binPath string, ancestorDirs ...string) bool {
	for _, dir := range ancestorDirs {
		if !isSafeOwnedPath(dir, true, false, 0) {
			return false
		}
	}
	return isSafeOwnedPath(binPath, false, true, 0)
}

// hasUsableGit checks that git is available without triggering the macOS Xcode CLT
// GUI install popup when /usr/bin/git is an unfulfilled Apple stub.
func hasUsableGit(r runner.Runner) bool {
	if r == nil {
		return false
	}
	p, err := r.LookPath("git")
	if err != nil || p == "" {
		return false
	}
	if filepath.Clean(p) != "/usr/bin/git" {
		return true
	}
	for _, cltGit := range []string{
		"/Library/Developer/CommandLineTools/usr/bin/git",
		"/Applications/Xcode.app/Contents/Developer/usr/bin/git",
	} {
		if isExecutableRegularFile(cltGit) {
			return true
		}
	}
	return false
}

// isValidNPMPackageName enforces strict npm package grammar (@scope/pkg or pkg)
// preventing git/file/URL/version spec injection in npm/volta updates.
func isValidNPMPackageName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 214 || strings.HasPrefix(s, "-") || strings.HasPrefix(s, ".") || strings.Contains(s, "..") {
		return false
	}
	parts := []string{s}
	if strings.HasPrefix(s, "@") {
		scope, pkg, ok := strings.Cut(s[1:], "/")
		if !ok || scope == "" || pkg == "" || strings.Contains(pkg, "/") {
			return false
		}
		parts = []string{scope, pkg}
	} else if strings.Contains(s, "/") {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "-") || strings.HasPrefix(part, "_") {
			return false
		}
		for _, r := range part {
			switch {
			case r >= 'a' && r <= 'z',
				r >= '0' && r <= '9',
				r == '.', r == '_', r == '-':
			default:
				return false
			}
		}
	}
	return true
}

// isValidSDKManCandidate strictly validates SDKMAN candidate names (lowercase identifier).
func isValidSDKManCandidate(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 32 {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if r < 'a' || r > 'z' {
				return false
			}
			continue
		}
		switch {
		case r >= 'a' && r <= 'z',
			r >= '0' && r <= '9',
			r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// withPrependPath returns a nonInteractiveEnv overlay whose PATH prepends validated
// absolute directories (rejecting PATH list separators) ahead of r.BaseEnv() / os.Getenv("PATH").
func withPrependPath(r runner.Runner, dirs ...string) []string {
	var clean []string
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" || !filepath.IsAbs(d) || strings.ContainsRune(d, os.PathListSeparator) || strings.ContainsAny(d, "\r\n\x00") {
			continue
		}
		d = filepath.Clean(d)
		if !seen[d] {
			seen[d] = true
			clean = append(clean, d)
		}
	}
	curPath := ""
	if r != nil {
		for _, kv := range r.BaseEnv() {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				curPath = v
				break
			}
		}
	}
	if curPath == "" {
		curPath = os.Getenv("PATH")
	}
	if len(clean) == 0 {
		return nonInteractiveEnv()
	}
	newPath := strings.Join(clean, string(os.PathListSeparator))
	if curPath != "" {
		newPath += string(os.PathListSeparator) + curPath
	}
	return nonInteractiveEnv("PATH=" + newPath)
}

// isMiseManagedBinary reports whether binPath resolves inside mise's data/shims tree.
func isMiseManagedBinary(binPath string) bool {
	binPaths := resolvedAndRawPaths(binPath)
	if len(binPaths) == 0 {
		return false
	}
	for _, p := range binPaths {
		if strings.Contains(p, "/.local/share/mise/") {
			return true
		}
	}
	if hasAnyResolvedPrefix(binPaths, os.Getenv("MISE_DATA_DIR")) {
		return true
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" && filepath.IsAbs(xdg) && filepath.Clean(xdg) != "/" {
		if hasAnyResolvedPrefix(binPaths, filepath.Join(xdg, "mise")) {
			return true
		}
	}
	if home := userHomeDir(); home != "" && filepath.IsAbs(home) {
		return hasAnyResolvedPrefix(binPaths, filepath.Join(home, ".local", "share", "mise"))
	}
	return false
}

// readBoundedRegularFile safely reads up to maxBytes from a regular non-FIFO file.
func readBoundedRegularFile(path string, maxBytes int64) ([]byte, bool) {
	if strings.TrimSpace(path) == "" || maxBytes <= 0 {
		return nil, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, false
	}
	return data, true
}

func userToolchainPathDirs() []string {
	var parts []string
	if home := userHomeDir(); home != "" && filepath.IsAbs(home) {
		parts = append(parts,
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".local", "bin"),
		)
	}
	if st, err := os.Stat("/usr/local/go/bin"); err == nil && st.IsDir() {
		parts = append(parts, "/usr/local/go/bin")
	}
	return parts
}

// DefaultUserBaseEnv builds a deterministic non-interactive base environment even on
// Homebrew-less Macs (prepending canonical user toolchain bin dirs onto PATH).
func DefaultUserBaseEnv() []string {
	pathParts := userToolchainPathDirs()
	if origPath := strings.TrimSpace(os.Getenv("PATH")); origPath != "" {
		pathParts = append(pathParts, origPath)
	}
	newPath := strings.Join(pathParts, string(os.PathListSeparator))
	var env []string
	seenPath := false
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PATH=") {
			env = append(env, "PATH="+newPath)
			seenPath = true
			continue
		}
		env = append(env, kv)
	}
	if !seenPath && newPath != "" {
		env = append(env, "PATH="+newPath)
	}
	return env
}

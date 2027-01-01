package providers

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/engine"
)

// reBlockedScript matches one package line of npm 12's blocked-script warning.
var reBlockedScript = regexp.MustCompile(`^npm warn install-scripts {3}((?:@[^/@ ]+/)?[^/@ ]+)@([0-9A-Za-z.+-]+) \(`)

// blockedScriptPackages returns the packages (name to version) whose install
// scripts npm says it did not run.
func blockedScriptPackages(out string) map[string]string {
	pkgs := map[string]string{}
	for line := range strings.Lines(ansi.Strip(out)) {
		if m := reBlockedScript.FindStringSubmatch(line); m != nil && isValidNPMPackageName(m[1]) {
			pkgs[m[1]] = m[2]
		}
	}
	return pkgs
}

// owningGlobalPackage returns the global package that contains name: name itself,
// or the global package that depends on it.
func owningGlobalPackage(nodeModulesDir, name string) (string, string) {
	if ver := readPackageJSONVersion(filepath.Join(nodeModulesDir, name, "package.json")); ver != "" {
		return name, ver
	}
	owner, version := "", ""
	walkNPMGlobalPackages(nodeModulesDir, false, func(pkg, dir string) bool {
		if readPackageJSONVersion(filepath.Join(dir, "node_modules", name, "package.json")) == "" {
			return true
		}
		owner, version = pkg, readPackageJSONVersion(filepath.Join(dir, "package.json"))
		return false
	})
	return owner, version
}

// warnBlockedScripts reports install scripts npm 12 refused to run. npm exits 0
// in that case and the package can be left unusable. It warns, with the command
// that allows exactly those scripts, for global packages this run installed;
// npm also names untouched ones, which only get a note.
func warnBlockedScripts(sc *engine.StepContext, out, npmCmd, nodeModulesDir string, installed func(string) bool) {
	var warned, untouched []string
	owners := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(blockedScriptPackages(out))) {
		owner, version := owningGlobalPackage(nodeModulesDir, name)
		if owner == "" || !installed(owner) || !IsValidNodeVersion("v"+version) {
			untouched = append(untouched, name)
			continue
		}
		warned = append(warned, name)
		owners[owner+"@"+version] = true
	}
	if len(untouched) > 0 {
		sc.Note("npm is blocking install scripts for packages this run did not change: " + strings.Join(untouched, ", "))
	}
	if len(warned) == 0 {
		return
	}
	sc.Warn(fmt.Sprintf("npm blocked the install script of %s, so it may not work", strings.Join(warned, ", ")))
	sc.AddFix(fmt.Sprintf("%s install -g --allow-scripts=%s %s",
		npmCmd, strings.Join(warned, ","), strings.Join(slices.Sorted(maps.Keys(owners)), " ")))
}

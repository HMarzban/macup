package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// holdsMajors reports whether this run must not cross a major version: an
// unattended apply with schedule.auto_apply_major off.
func holdsMajors(sc *engine.StepContext) bool {
	return sc.SafeMode && (sc.Config == nil || !sc.Config.Schedule.AutoApplyMajor)
}

// reVendorVersion splits a mise-style "temurin-21.0.2" into vendor and number.
var reVendorVersion = regexp.MustCompile(`^([A-Za-z]\S*?-)?v?(\d\S*)$`)

// crossesMajor reports whether going from oldV to newV may be a major upgrade.
// Versions that cannot be compared count as one, so they are held.
func crossesMajor(oldV, newV string) bool {
	o := reVendorVersion.FindStringSubmatch(strings.TrimSpace(oldV))
	n := reVendorVersion.FindStringSubmatch(strings.TrimSpace(newV))
	if o == nil || n == nil || o[1] != n[1] {
		return true
	}
	if state.ClassifyVersionBump(o[2], n[2]) != state.BumpUnknown {
		return state.IsMajorBump(o[2], n[2])
	}
	oldLead, _, _ := strings.Cut(o[2], ".")
	newLead, _, _ := strings.Cut(n[2], ".")
	return oldLead != newLead
}

func noteHeldMajors(sc *engine.StepContext, what, command string, held []string) {
	sc.Note(fmt.Sprintf("Held major %s upgrades: %s. To apply: %s", what, strings.Join(held, ", "), command))
}

func noteUncheckedMajors(sc *engine.StepContext, what, command string) {
	sc.Note(fmt.Sprintf("Skipped %s upgrades: could not check for major versions. To apply: %s", what, command))
}

var (
	reUVOutdated = regexp.MustCompile(`(?m)^([A-Za-z0-9]\S*) v(\S+).*\[latest: ([^\]\s]+)\]`)
	reUVTool     = regexp.MustCompile(`(?m)^([A-Za-z0-9]\S*) v\d`)
)

// uvUpgradeArgs returns the upgrade command for this run, or nil when nothing
// may be upgraded.
func uvUpgradeArgs(ctx context.Context, sc *engine.StepContext) []string {
	all := []string{"tool", "upgrade", "--all"}
	if !holdsMajors(sc) {
		return all
	}
	list := func(extra ...string) (string, bool) {
		res := sc.Runner.Run(ctx, runner.CmdSpec{Name: "uv", Args: append([]string{"tool", "list"}, extra...), Timeout: 60 * time.Second})
		return res.Output, probeSucceeded(res)
	}
	outdated, ok := list("--outdated")
	installed, listed := list()
	if !ok || !listed {
		noteUncheckedMajors(sc, "uv tool", "uv tool upgrade --all")
		return nil
	}
	major := map[string]string{}
	for _, m := range reUVOutdated.FindAllStringSubmatch(outdated, -1) {
		if crossesMajor(m[2], m[3]) {
			major[m[1]] = fmt.Sprintf("%s %s -> %s", m[1], m[2], m[3])
		}
	}
	if len(major) == 0 {
		return all
	}
	noteHeldMajors(sc, "uv tool", "uv tool upgrade "+strings.Join(slices.Sorted(maps.Keys(major)), " "), slices.Sorted(maps.Values(major)))
	args := []string{"tool", "upgrade"}
	for _, m := range reUVTool.FindAllStringSubmatch(installed, -1) {
		if major[m[1]] == "" {
			args = append(args, m[1])
		}
	}
	if len(args) == 2 {
		return nil
	}
	return args
}

var reToolName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// pipxUpgradeCommands returns the pipx commands allowed in this run.
func pipxUpgradeCommands(ctx context.Context, sc *engine.StepContext) [][]string {
	all := [][]string{{"upgrade-all"}}
	if !holdsMajors(sc) {
		return all
	}
	res := sc.Runner.Run(ctx, runner.CmdSpec{Name: "pipx", Args: []string{"list", "--outdated", "--json"}, Timeout: 90 * time.Second, SeparateStreams: true})
	var doc struct {
		Data *struct {
			Packages []struct {
				Environment string `json:"environment"`
				Version     string `json:"version"`
				Latest      string `json:"latest_version"`
			} `json:"packages"`
			Skipped []struct {
				Environment string `json:"environment"`
			} `json:"skipped"`
		} `json:"data"`
		Errors []struct {
			Environment string `json:"environment"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(res.Stdout), &doc) != nil || doc.Data == nil {
		noteUncheckedMajors(sc, "pipx", "pipx upgrade-all")
		return nil
	}
	var major, unchecked []string
	var allowed [][]string
	for _, p := range doc.Data.Packages {
		if crossesMajor(p.Version, p.Latest) {
			major = append(major, fmt.Sprintf("%s %s -> %s", p.Environment, p.Version, p.Latest))
		} else if reToolName.MatchString(p.Environment) {
			allowed = append(allowed, []string{"upgrade", p.Environment})
		}
	}
	for _, p := range doc.Data.Skipped {
		unchecked = append(unchecked, p.Environment)
	}
	for _, p := range doc.Errors {
		unchecked = append(unchecked, p.Environment)
	}
	if len(major) == 0 && len(unchecked) == 0 {
		return all
	}
	if len(major) > 0 {
		noteHeldMajors(sc, "pipx", "pipx upgrade <name>", major)
	}
	if len(unchecked) > 0 {
		noteUncheckedMajors(sc, strings.Join(unchecked, ", "), "pipx upgrade <name>")
	}
	return allowed
}

// miseUpgradeArgs returns the upgrade command for this run, or nil when nothing
// may be upgraded.
func miseUpgradeArgs(ctx context.Context, sc *engine.StepContext, mise string) []string {
	all := []string{"upgrade"}
	if !holdsMajors(sc) {
		return all
	}
	res := sc.Runner.Run(ctx, runner.CmdSpec{Name: mise, Args: []string{"outdated", "--json"}, Env: nonInteractiveEnv(), Timeout: 90 * time.Second, SeparateStreams: true})
	var doc map[string]struct {
		Name    string `json:"name"`
		Current string `json:"current"`
		Latest  string `json:"latest"`
	}
	if !probeSucceeded(res) || json.Unmarshal([]byte(res.Stdout), &doc) != nil {
		noteUncheckedMajors(sc, "mise tool", "mise upgrade")
		return nil
	}
	var major []string
	args := []string{"upgrade"}
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		t := doc[key]
		if strings.HasPrefix(key, "skill:") || strings.HasPrefix(key, "plugin:") || t.Current == "" {
			continue
		}
		if crossesMajor(t.Current, t.Latest) {
			major = append(major, fmt.Sprintf("%s %s -> %s", t.Name, t.Current, t.Latest))
		} else if t.Name != "" && !strings.HasPrefix(t.Name, "-") {
			args = append(args, t.Name)
		}
	}
	if len(major) == 0 {
		return all
	}
	noteHeldMajors(sc, "mise tool", "mise upgrade <name>", major)
	if len(args) == 1 {
		return nil
	}
	return args
}

var (
	reGHExtUpgrade = regexp.MustCompile(`(?m)^\[\s*([^\]]+)\]: would have upgraded from (\S+) to (\S+)`)
	// gh shows git extensions as short commit hashes, which carry no major version.
	reShortSHA = regexp.MustCompile(`^[0-9a-f]{8}$`)
)

// ghExtensionCommands returns the extension upgrades allowed in this run. ok is
// false when the dry run that finds major upgrades failed.
func ghExtensionCommands(ctx context.Context, sc *engine.StepContext) (cmds [][]string, dry runner.Result, ok bool) {
	all := [][]string{{"extension", "upgrade", "--all"}}
	if !holdsMajors(sc) {
		return all, dry, true
	}
	dry = sc.Runner.Run(ctx, runner.CmdSpec{Name: "gh", Args: []string{"extension", "upgrade", "--all", "--dry-run"}, Env: nonInteractiveEnv(), Timeout: 90 * time.Second})
	if !probeSucceeded(dry) {
		return nil, dry, false
	}
	var major []string
	for _, m := range reGHExtUpgrade.FindAllStringSubmatch(dry.Output, -1) {
		name, from, to := strings.TrimSpace(m[1]), m[2], m[3]
		if !(reShortSHA.MatchString(from) && reShortSHA.MatchString(to)) && crossesMajor(from, to) {
			major = append(major, fmt.Sprintf("%s %s -> %s", name, from, to))
		} else if reToolName.MatchString(name) {
			cmds = append(cmds, []string{"extension", "upgrade", name})
		}
	}
	if len(major) == 0 {
		return all, dry, true
	}
	noteHeldMajors(sc, "gh extension", "gh extension upgrade <name>", major)
	return cmds, dry, true
}

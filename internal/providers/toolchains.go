package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type rustupState int

const (
	rustupUnknown rustupState = iota
	rustupCurrent
	rustupOutdated
)

// checkRustup reads `rustup check`. 1.29 prints lower-case status words and
// exits 100 when something is outdated; 1.28 capitalises them and exits 0.
func checkRustup(res runner.Result) rustupState {
	if res.TimedOut || res.Stalled || res.ExitCode != 0 && res.ExitCode != 100 {
		return rustupUnknown
	}
	out := strings.ToLower(res.Output)
	switch {
	case res.ExitCode == 100 || strings.Contains(out, "update available"):
		return rustupOutdated
	case strings.Contains(out, "cannot identify"):
		return rustupUnknown
	default:
		return rustupCurrent
	}
}

func rustStep() *engine.Step {
	return &engine.Step{
		ID:        "rust",
		Name:      "Rust & Cargo crates",
		ShortName: "Rust",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateRust {
				sc.CheckedEmpty()
				sc.Note("Skipped (update_rust = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("rustup"); err != nil {
				sc.CheckedEmpty()
				sc.Note("rustup not installed")
				sc.SetHeadline("not installed")
				return
			}
			rustcVer := func() string {
				res := sc.Runner.Run(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"run", "stable", "rustc", "--version"}, Timeout: 10 * time.Second})
				if fields := strings.Fields(firstLine(res.Output)); len(fields) >= 2 {
					return fields[1]
				}
				res = sc.Runner.Run(ctx, runner.CmdSpec{Name: "rustc", Args: []string{"--version"}, Timeout: 10 * time.Second})
				if fields := strings.Fields(firstLine(res.Output)); len(fields) >= 2 {
					return fields[1]
				}
				return ""
			}
			before := rustcVer()
			if sc.DryRun {
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"check"}, Timeout: 30 * time.Second})
				switch checkRustup(res) {
				case rustupOutdated:
					sc.AddPendingUpdates(1)
					sc.OK("rustup update available (on " + fallbackStr(before, "?") + ")")
					sc.SetHeadline("update available (dry-run)")
				case rustupCurrent:
					sc.OK("rustc " + fallbackStr(before, "?") + " up to date")
					sc.SetHeadline("rustc " + fallbackStr(before, "?"))
				default:
					sc.MarkIncomplete()
					sc.Warn("rustup check failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("rustup check")
					sc.SetHeadline("not checked")
				}
				return
			}

			var hl string
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"update"}, Timeout: 300 * time.Second, DisableStall: true})
			after := rustcVer()
			if res.ExitCode == 0 {
				sc.OK("rustc " + fallbackStr(after, "?"))
				if before != "" && after != "" && before != after {
					sc.AddChange(state.Change{Group: "Rust", Name: "rustc", Old: before, New: after})
					hl = fmt.Sprintf("rustc %s -> %s", before, after)
				} else {
					sc.AddCurrent("rustc", fallbackStr(after, before))
					hl = "rustc " + fallbackStr(after, before)
				}
			} else {
				sc.Warn("rustup update failed: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("rustup update")
				hl = "rustup update failed"
			}

			if _, err := sc.Runner.LookPath("cargo-install-update"); err == nil {
				cres := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "cargo", Args: []string{"install-update", "-a"}, Timeout: 600 * time.Second, DisableStall: true})
				if cres.ExitCode == 0 {
					ups := ParseCargoUpdates(cres.Output)
					for _, u := range ups {
						sc.AddChange(u)
					}
					sc.OK(fmt.Sprintf("cargo crates: %d updated", len(ups)))
					if len(ups) == 0 {
						sc.AddCurrent("cargo crates", "all current")
						hl += " · crates current"
					} else {
						hl += " · " + plural(len(ups), "crate", "crates") + " updated"
					}
				} else {
					sc.Warn("cargo install-update failed: " + firstErrorLine(cres.Output, cres.ExitCode))
					sc.AddFix("cargo install-update -a")
					hl += " · crate update failed"
				}
			} else if n := countCargoInstalledCrates(); n > 0 {
				sc.Note(fmt.Sprintf("%s installed; run 'cargo install cargo-update' to auto-update them", plural(n, "global cargo crate", "global cargo crates")))
			}
			sc.SetHeadline(hl)
		},
	}
}

func cargoHomeDir() string { return envOrHomeDir("CARGO_HOME", ".cargo") }

func countCargoInstalledCrates() int {
	ch := cargoHomeDir()
	if ch == "" {
		return 0
	}
	data, ok := readBoundedRegularFile(filepath.Join(ch, ".crates2.json"), 1024*1024)
	if !ok {
		return 0
	}
	var doc struct {
		Installs map[string]json.RawMessage `json:"installs"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return 0
	}
	return len(doc.Installs)
}

// ParseCargoUpdates parses `cargo install-update -a` status table lines ending with "Yes".
func ParseCargoUpdates(out string) []state.Change {
	var changes []state.Change
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[len(f)-1] == "Yes" {
			if seen[f[0]] {
				continue
			}
			seen[f[0]] = true
			oldV := strings.TrimPrefix(f[1], "v")
			newV := strings.TrimPrefix(f[2], "v")
			changes = append(changes, state.Change{
				Group: "Cargo crates",
				Name:  f[0],
				Old:   oldV,
				New:   newV,
			})
		}
	}
	return changes
}

func uvStep() *engine.Step {
	return &engine.Step{
		ID:              "uv",
		Name:            "uv tools",
		ShortName:       "uv tools",
		Lane:            state.LaneToolchains,
		DependsOn:       []string{"uv-python"},
		WaitForFormulae: []string{"uv"},
		Autonomy:        engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateUVTools {
				sc.CheckedEmpty()
				sc.Note("Skipped (update_uv_tools = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("uv"); err != nil {
				sc.CheckedEmpty()
				sc.Note("uv not installed")
				sc.SetHeadline("not installed")
				return
			}
			if sc.DryRun {
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "uv", Args: []string{"tool", "list"}, Timeout: 15 * time.Second})
				if !probeSucceeded(res) {
					sc.MarkIncomplete()
					sc.Warn("Could not list the installed uv tools: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("uv tool list")
					sc.SetHeadline("check failed (dry-run)")
					return
				}
				sc.NotChecked()
				sc.SetHeadline(plural(countNonIndented(res.Output), "uv tool", "uv tools") + " installed")
				return
			}
			args := uvUpgradeArgs(ctx, sc)
			if args == nil {
				sc.SetHeadline("upgrades held")
				return
			}
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "uv", Args: args, Timeout: 300 * time.Second})
			if res.ExitCode != 0 {
				// A held major leaves a narrower command; do not suggest --all then.
				command := "uv " + strings.Join(args, " ")
				sc.Warn(command + " failed: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix(command)
				sc.SetHeadline("upgrade failed")
				return
			}
			sc.OK("uv tools upgraded")
			changes, tools := ParseUVChanges(res.Output)
			for _, ch := range changes {
				sc.AddChange(ch)
			}
			if len(changes) == 0 {
				sc.AddCurrent("uv tools", "all current")
				sc.SetHeadline("all tools current")
			} else {
				sc.SetHeadline(fmt.Sprintf("%s in %s", plural(len(changes), "change", "changes"), strings.Join(tools, ", ")))
			}
		},
	}
}

var (
	reUVUpdated  = regexp.MustCompile(`^Updated (\S+) v?(\S+) -> v?(\S+)`)
	reUVModified = regexp.MustCompile(`^Modified (\S+) environment`)
	reUVDepDel   = regexp.MustCompile(`^ - ([^ =]+)==(\S+)`)
	reUVDepAdd   = regexp.MustCompile(`^ \+ ([^ =]+)==(\S+)`)
)

// ParseUVChanges parses `uv tool upgrade --all` output including transitive environment upgrades.
func ParseUVChanges(out string) ([]state.Change, []string) {
	var changes []state.Change
	toolSeen := make(map[string]bool)
	var tools []string
	addTool := func(t string) {
		if !toolSeen[t] {
			toolSeen[t] = true
			tools = append(tools, t)
		}
	}

	env := ""
	oldDeps := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		if m := reUVUpdated.FindStringSubmatch(line); len(m) == 4 {
			env = ""
			addTool(m[1])
			changes = append(changes, state.Change{Group: "uv tools", Name: m[1], Old: m[2], New: m[3]})
			continue
		}
		if m := reUVModified.FindStringSubmatch(line); len(m) == 2 {
			env = m[1]
			oldDeps = make(map[string]string)
			continue
		}
		if env != "" {
			if m := reUVDepDel.FindStringSubmatch(line); len(m) == 3 {
				oldDeps[m[1]] = m[2]
				continue
			}
			if m := reUVDepAdd.FindStringSubmatch(line); len(m) == 3 {
				oldV := oldDeps[m[1]]
				if oldV == "" {
					oldV = "?"
				}
				addTool(env)
				changes = append(changes, state.Change{
					Group:   "uv tools",
					Name:    env + ": " + m[1],
					Old:     oldV,
					New:     m[2],
					Display: fmt.Sprintf("%s: %s %s -> %s", env, m[1], oldV, m[2]),
				})
			}
		}
	}
	return changes, tools
}

func pipxStep() *engine.Step {
	return &engine.Step{
		ID:              "pipx",
		Name:            "pipx packages",
		ShortName:       "pipx",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"pipx", "python@"},
		Autonomy:        engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdatePipx {
				sc.CheckedEmpty()
				sc.Note("Skipped (update_pipx = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("pipx"); err != nil {
				sc.CheckedEmpty()
				sc.Note("pipx not installed")
				sc.SetHeadline("not installed")
				return
			}
			before, listed := pipxVersions(ctx, sc.Runner)
			if !listed {
				sc.MarkIncomplete()
				sc.Warn("Could not list the installed pipx packages")
				sc.AddFix("pipx list")
				sc.SetHeadline("check failed")
				return
			}
			if len(before) == 0 {
				sc.OK("No pipx packages installed")
				sc.SetHeadline("none installed")
				return
			}
			if sc.DryRun {
				sc.NotChecked()
				sc.SetHeadline(fmt.Sprintf("%d installed (dry-run)", len(before)))
				return
			}
			cmds := pipxUpgradeCommands(ctx, sc)
			if len(cmds) == 0 {
				sc.SetHeadline("upgrades held")
				return
			}
			for _, args := range cmds {
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "pipx", Args: args, Timeout: 300 * time.Second})
				if res.ExitCode != 0 {
					sc.Warn("pipx " + strings.Join(args, " ") + " failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("pipx " + strings.Join(args, " "))
					sc.SetHeadline("upgrade failed")
					return
				}
			}
			after, listed := pipxVersions(ctx, sc.Runner)
			if !listed {
				sc.MarkIncomplete()
				sc.Warn("Could not verify the pipx package versions after the upgrade")
				sc.AddFix("pipx list")
				sc.SetHeadline("upgrade unverified")
				return
			}
			var updated []string
			for name, newV := range after {
				oldV := before[name]
				if oldV != "" && oldV != newV {
					sc.AddChange(state.Change{Group: "pipx", Name: name, Old: oldV, New: newV})
					updated = append(updated, fmt.Sprintf("%s %s -> %s", name, oldV, newV))
				} else {
					sc.AddCurrent(name, newV)
				}
			}
			sort.Strings(updated)
			sc.OK("pipx packages checked")
			if len(updated) > 0 {
				sc.SetHeadline("updated: " + strings.Join(updated, ", "))
			} else {
				sc.SetHeadline(fmt.Sprintf("%d current", len(after)))
			}
		},
	}
}

// pipxVersions returns the installed packages; ok is false when pipx did not
// say, which is not the same as having none.
func pipxVersions(ctx context.Context, r runner.Runner) (map[string]string, bool) {
	res := r.Run(ctx, runner.CmdSpec{Name: "pipx", Args: []string{"list", "--json"}, Timeout: 15 * time.Second, SeparateStreams: true})
	start := strings.IndexByte(res.Stdout, '{')
	if start < 0 {
		return nil, false
	}
	var parsed struct {
		Venvs map[string]struct {
			Metadata struct {
				MainPackage struct {
					PackageVersion string `json:"package_version"`
				} `json:"main_package"`
			} `json:"metadata"`
		} `json:"venvs"`
	}
	if json.Unmarshal([]byte(res.Stdout[start:]), &parsed) != nil {
		return nil, false
	}
	out := make(map[string]string, len(parsed.Venvs))
	for k, v := range parsed.Venvs {
		out[k] = v.Metadata.MainPackage.PackageVersion
	}
	// pipx exits non-zero for a broken environment but still lists the rest.
	return out, len(out) > 0 || probeSucceeded(res)
}

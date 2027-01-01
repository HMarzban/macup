package automate

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// Captured from Homebrew's `upgrade --formula --dry-run -- <names>` stdout.
const planDependents = `==> Would upgrade 1 requested outdated package
lab/toys/toyuv    1.0.0  -> 1.0.1
==> Would upgrade 3 dependents
lab/toys/toyman   1.0.0  -> 1.0.1
lab/toys/toynode  22.0.0 -> 24.0.0
lab/toys/toysnz   1.0.0  -> 1.0.1
==> 1 Pinned formula
lab/toys/toypin   1.0.0  -> 1.0.1
`

const planDependency = `==> Would upgrade 1 dependency:
lab/toys/toyuv   1.0.0 -> 1.0.1
==> Would install 2 dependencies:
brotli   1.1.0
c-ares   1.34.5 (512KB)
==> Would upgrade 1 requested outdated package
openssl@3  3.4.0_1 -> 3.5.0 (12.3MB)
Warning: Your Homebrew's prefix is not /opt/homebrew.
`

func TestParseBrewUpgradePlan(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      []FormulaTarget
	}{
		{"dependents, pinned excluded", planDependents, []FormulaTarget{
			{Name: "lab/toys/toyuv", OldVer: "1.0.0", NewVer: "1.0.1"},
			{Name: "lab/toys/toyman", OldVer: "1.0.0", NewVer: "1.0.1", Dependent: true},
			{Name: "lab/toys/toynode", OldVer: "22.0.0", NewVer: "24.0.0", Dependent: true},
			{Name: "lab/toys/toysnz", OldVer: "1.0.0", NewVer: "1.0.1", Dependent: true},
		}},
		{"dependencies, new installs excluded", planDependency, []FormulaTarget{
			{Name: "lab/toys/toyuv", OldVer: "1.0.0", NewVer: "1.0.1"},
			{Name: "openssl@3", OldVer: "3.4.0_1", NewVer: "3.5.0"},
		}},
		{"unlinked keg has no old version", "==> Would upgrade 1 outdated package\njq 1.8\n", []FormulaTarget{{Name: "jq", NewVer: "1.8"}}},
		{"warnings only", "Warning: something\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseBrewUpgradePlan(tc.out); !slices.Equal(got, tc.want) {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestBrewDryRunPlanParsesStdoutOnly(t *testing.T) {
	var got runner.CmdSpec
	r := &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		got = spec
		return runner.Result{Stdout: planDependency, Stderr: "==> Would upgrade 1 dependent\nbogus 1 -> 2\n"}
	}}
	plan, err := BrewDryRunPlan(r, "/fake/brew", "/tmp", []string{"A=1"})(t.Context(), []string{"openssl@3"})
	if err != nil || len(plan) != 2 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	want := []string{"upgrade", "--formula", "--dry-run", "--", "openssl@3"}
	if !slices.Equal(got.Args, want) || !got.SeparateStreams || !slices.Contains(got.Env, "A=1") {
		t.Fatalf("spec = %+v", got)
	}
	r.runFn = func(context.Context, runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1} }
	if _, err := BrewDryRunPlan(r, "/fake/brew", "/tmp", nil)(t.Context(), []string{"x"}); err == nil {
		t.Fatal("expected an error for a failed dry run")
	}
}

// fakePlanner mimics Homebrew: upgrading a name also upgrades its linked packages.
type fakePlanner struct {
	t        *testing.T
	tx       *TxManager
	next     map[string]string   // name -> new version
	also     map[string][]string // name -> names Homebrew upgrades with it
	upgraded [][]string
}

func (f *fakePlanner) closure(names []string) []FormulaTarget {
	var out []FormulaTarget
	seen := map[string]bool{}
	var add func(string)
	add = func(n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		out = append(out, FormulaTarget{Name: n, OldVer: "1.0", NewVer: f.next[n]})
		for _, o := range f.also[n] {
			add(o)
		}
	}
	for _, n := range names {
		add(n)
	}
	return out
}

func (f *fakePlanner) plan(_ context.Context, names []string) ([]FormulaTarget, error) {
	return f.closure(names), nil
}

func (f *fakePlanner) brew(_ context.Context, args, _ []string) (string, int, bool) {
	names := args[slices.Index(args, "--")+1:]
	f.upgraded = append(f.upgraded, slices.Clone(names))
	for _, p := range f.closure(names) {
		installTestKeg(f.t, f.tx, p.Name, p.NewVer)
	}
	return "", 0, false
}

func TestUpgradeFormulaeDropsTargetsThatWouldMoveHeldPackages(t *testing.T) {
	for _, batch := range []bool{true, false} {
		tx := newFormulaTx(t, "lib", "other", "leaf", "heldnode")
		f := &fakePlanner{t: t, tx: tx,
			next: map[string]string{"lib": "2.0", "other": "2.0", "leaf": "2.0", "heldnode": "24.0"},
			also: map[string][]string{"lib": {"heldnode"}, "leaf": {"lib"}},
		}
		res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
			Targets: []FormulaTarget{
				{Name: "lib", OldVer: "1.0", NewVer: "2.0"},
				{Name: "other", OldVer: "1.0", NewVer: "2.0"},
				{Name: "leaf", OldVer: "1.0", NewVer: "2.0"},
			},
			Batch:     batch,
			Held:      map[string]string{"heldnode": "major version"},
			QueryPlan: f.plan,
			BrewExec:  f.brew,
		})
		if len(f.upgraded) != 1 || !slices.Equal(f.upgraded[0], []string{"other"}) {
			t.Fatalf("batch=%v brew upgraded %v, want only other", batch, f.upgraded)
		}
		for name, want := range map[string]string{"lib": "1.0", "leaf": "1.0", "heldnode": "1.0", "other": "2.0"} {
			if got := DetectCurrentFormulaVersion(tx.BrewPrefix, name); got != want {
				t.Errorf("batch=%v %s = %s, want %s", batch, name, got, want)
			}
		}
		var dropped []string
		for _, d := range res.Dropped {
			dropped = append(dropped, d.Name)
			if !strings.Contains(d.Reason, "heldnode") || !strings.Contains(d.Reason, "major version") {
				t.Errorf("reason does not name the held package: %q", d.Reason)
			}
		}
		if !slices.Equal(dropped, []string{"lib", "leaf"}) {
			t.Fatalf("dropped = %v", dropped)
		}
		if recs := tx.Store.ListRollbacks(); len(recs) != 1 || recs[0].Name != "other" {
			t.Fatalf("records = %+v", recs)
		}
	}
}

func TestUpgradeFormulaeFailsClosedWithoutAPlan(t *testing.T) {
	tx := newFormulaTx(t, "lib")
	calls := 0
	res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "lib", OldVer: "1.0", NewVer: "2.0"}},
		Held:    map[string]string{"heldnode": "snoozed"},
		QueryPlan: func(context.Context, []string) ([]FormulaTarget, error) {
			return nil, errors.New("dry run failed")
		},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) { calls++; return "", 0, false },
	})
	if calls != 0 || len(res.Dropped) != 1 || len(res.Outcomes) != 0 {
		t.Fatalf("calls=%d result=%+v", calls, res)
	}
}

// Every package Homebrew changes gets a record and a health check, not just the named one.
func TestUpgradeFormulaeVerifiesEveryPlannedChange(t *testing.T) {
	for _, batch := range []bool{true, false} {
		tx := newFormulaTx(t, "lib", "app", "tool")
		tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			if strings.Contains(spec.Name, "/Cellar/app/2.0/") {
				return runner.Result{ExitCode: 134, Output: "dyld: Library not loaded"}
			}
			return runner.Result{}
		}}
		f := &fakePlanner{t: t, tx: tx,
			next: map[string]string{"lib": "2.0", "app": "2.0", "tool": "2.0"},
			also: map[string][]string{"lib": {"app", "tool"}},
		}
		brew := func(ctx context.Context, args, env []string) (string, int, bool) {
			out, code, to := f.brew(ctx, args, env)
			writeSmokeBin(t, tx, "app", "2.0")
			return out, code, to
		}
		res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
			Targets:   []FormulaTarget{{Name: "lib", OldVer: "1.0", NewVer: "2.0"}},
			Batch:     batch,
			QueryPlan: f.plan,
			BrewExec:  brew,
		})
		got := map[string]FormulaOutcome{}
		for _, o := range res.Outcomes {
			got[o.Name] = o
		}
		if !got["lib"].Upgraded || !got["tool"].Upgraded || !got["tool"].Extra || !got["app"].RolledBack || !got["app"].Extra {
			t.Fatalf("batch=%v outcomes = %+v", batch, res.Outcomes)
		}
		if v := DetectCurrentFormulaVersion(tx.BrewPrefix, "app"); v != "1.0" {
			t.Fatalf("app = %s after rollback", v)
		}
		status := map[string]string{}
		for _, r := range tx.Store.ListRollbacks() {
			status[r.Name] = r.Status
		}
		if status["lib"] != "active" || status["tool"] != "active" || status["app"] != "rolled_back" {
			t.Fatalf("records = %v", status)
		}
	}
}

// writeSmokeBin gives a toy keg one executable so VerifyFormula has something to run.
func writeSmokeBin(t *testing.T, tx *TxManager, name, version string) {
	t.Helper()
	dir := filepath.Join(tx.BrewPrefix, "Cellar", name, version, "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Homebrew upgrades a dependency along with its dependent without touching the
// dependency's other dependents, so a skipped formula can still be changed.
func TestUpgradeFormulaeDoesNotCallAChangedFormulaSkipped(t *testing.T) {
	tx := newFormulaTx(t, "lib", "app", "held")
	plans := map[string][]string{"lib": {"lib", "held"}, "app": {"app", "lib"}, "app lib": {"app", "lib", "held"}, "lib app": {"lib", "held", "app"}}
	res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "lib", OldVer: "1.0", NewVer: "2.0"}, {Name: "app", OldVer: "1.0", NewVer: "2.0"}},
		Held:    map[string]string{"held": "snoozed"},
		QueryPlan: func(_ context.Context, names []string) (out []FormulaTarget, _ error) {
			for _, n := range plans[strings.Join(names, " ")] {
				out = append(out, FormulaTarget{Name: n, OldVer: "1.0", NewVer: "2.0"})
			}
			return out, nil
		},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			installTestKeg(t, tx, "app", "2.0")
			installTestKeg(t, tx, "lib", "2.0")
			return "", 0, false
		},
	})
	if len(res.Dropped) != 0 {
		t.Fatalf("an upgraded formula is listed as skipped: %+v", res.Dropped)
	}
	changed := map[string]bool{}
	for _, o := range res.Outcomes {
		changed[o.Name] = o.Upgraded
	}
	if !changed["app"] || !changed["lib"] {
		t.Fatalf("outcomes = %+v", res.Outcomes)
	}
}

// brewGraph mimics `brew upgrade`, with every formula in needs installed at 1.0
// and outdated. The dry run expands the dependencies of the named formulae and
// lists their dependents without expanding those. The real run does.
type brewGraph struct {
	t        *testing.T
	tx       *TxManager
	needs    map[string][]string // name -> direct dependencies
	upgraded [][]string
}

func (g *brewGraph) closure(names []string) []string {
	var out []string
	var add func(string)
	add = func(n string) {
		if !slices.Contains(out, n) {
			out = append(out, n)
			for _, d := range g.needs[n] {
				add(d)
			}
		}
	}
	for _, n := range names {
		add(n)
	}
	return out
}

func (g *brewGraph) dependents(upgrading []string) (out []string) {
	for _, n := range slices.Sorted(maps.Keys(g.needs)) {
		if !slices.Contains(upgrading, n) && slices.ContainsFunc(g.needs[n], func(d string) bool { return slices.Contains(upgrading, d) }) {
			out = append(out, n)
		}
	}
	return out
}

func (g *brewGraph) dryRun(names []string) string {
	var b strings.Builder
	section := func(title string, list []string) {
		if len(list) == 0 {
			return
		}
		b.WriteString("==> Would upgrade " + title + "\n")
		for _, n := range list {
			b.WriteString(n + "  1.0 -> 2.0\n")
		}
	}
	all := g.closure(names)
	var deps []string
	for _, n := range all {
		if !slices.Contains(names, n) {
			deps = append(deps, n)
		}
	}
	section("1 dependency:", deps)
	section("1 requested outdated package", names)
	section("1 dependent", g.dependents(all))
	return b.String()
}

func (g *brewGraph) plan() FormulaPlanFunc {
	return BrewDryRunPlan(&txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		return runner.Result{Stdout: g.dryRun(spec.Args[slices.Index(spec.Args, "--")+1:])}
	}}, "/fake/brew", "/tmp", nil)
}

func (g *brewGraph) brew(_ context.Context, args, _ []string) (string, int, bool) {
	names := args[slices.Index(args, "--")+1:]
	g.upgraded = append(g.upgraded, slices.Clone(names))
	all := g.closure(names)
	for _, n := range g.closure(append(all, g.dependents(all)...)) {
		installTestKeg(g.t, g.tx, n, "2.0")
	}
	return "", 0, false
}

func heldThroughDependent(t *testing.T) (*TxManager, *brewGraph) {
	tx := newFormulaTx(t, "tee", "dee", "held")
	return tx, &brewGraph{t: t, tx: tx, needs: map[string][]string{"tee": nil, "held": nil, "dee": {"tee", "held"}}}
}

func TestUpgradeFormulaeHoldsBackWhatADependentWouldDragIn(t *testing.T) {
	for _, selected := range [][]string{{"tee", "dee"}, {"tee"}} {
		for _, batch := range []bool{true, false} {
			tx, g := heldThroughDependent(t)
			var targets []FormulaTarget
			for _, n := range selected {
				targets = append(targets, FormulaTarget{Name: n, OldVer: "1.0", NewVer: "2.0"})
			}
			res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
				Targets:   targets,
				Batch:     batch,
				Held:      map[string]string{"held": "major version bump"},
				QueryPlan: g.plan(),
				BrewExec:  g.brew,
			})
			if len(g.upgraded) != 0 || len(res.Outcomes) != 0 {
				t.Fatalf("%v batch=%v brew upgraded %v, outcomes %+v", selected, batch, g.upgraded, res.Outcomes)
			}
			var dropped []string
			for _, d := range res.Dropped {
				dropped = append(dropped, d.Name)
				if !strings.Contains(d.Reason, "held (major version bump)") {
					t.Errorf("reason does not name the held package: %q", d.Reason)
				}
			}
			if !slices.Equal(dropped, selected) {
				t.Fatalf("batch=%v dropped = %v, want %v", batch, dropped, selected)
			}
			if recs := tx.Store.ListRollbacks(); len(recs) != 0 {
				t.Fatalf("records = %+v", recs)
			}
		}
	}
}

// With nothing held, what a dependent drags in is still recorded and checked.
func TestUpgradeFormulaeVerifiesWhatADependentDragsIn(t *testing.T) {
	tx, g := heldThroughDependent(t)
	res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets:   []FormulaTarget{{Name: "tee", OldVer: "1.0", NewVer: "2.0"}},
		QueryPlan: g.plan(),
		BrewExec:  g.brew,
	})
	got := map[string]FormulaOutcome{}
	for _, o := range res.Outcomes {
		got[o.Name] = o
	}
	if !got["tee"].Upgraded || !got["dee"].Upgraded || !got["held"].Upgraded || !got["held"].Extra {
		t.Fatalf("outcomes = %+v", res.Outcomes)
	}
	if recs := tx.Store.ListRollbacks(); len(recs) != 3 {
		t.Fatalf("records = %+v", recs)
	}
}

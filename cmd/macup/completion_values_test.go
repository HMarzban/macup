package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

var settingsValues = map[string][]string{
	"theme":   ui.ThemeNames,
	"brand":   ui.BrandIconNames,
	"density": ui.DensityNames,
	"icons":   {"auto", "nerd", "unicode", "ascii"},
}

func TestCompletionOffersSettingsValues(t *testing.T) {
	for name, want := range settingsValues {
		got := bashReplies(t, `settings `+name+` ''`)
		if !slices.Equal(got, want) {
			t.Errorf("bash settings %s offers %q, want %q", name, got, want)
		}
		got = runShellCompletion(t, zshCompletionScript, `macup() { :; }
compdef() { }
_describe() { print -r -- subcommands }
_values() { shift; print -rl -- "$@" }
_arguments() { state=args; words=(settings `+name+` ''); CURRENT=3 }
source "$1"
_macup || true`, "/bin/zsh", "-f")
		if !slices.Equal(got, want) {
			t.Errorf("zsh settings %s offers %q, want %q", name, got, want)
		}
		line := `__fish_seen_subcommand_from settings; and __fish_seen_subcommand_from ` + name + `" -a "` + strings.Join(want, " ") + `"`
		if !strings.Contains(fishCompletionScript, line) {
			t.Errorf("fish lacks %q", line)
		}
	}
	if got := bashReplies(t, `settings ''`); !slices.Contains(got, "theme") || !slices.Contains(got, "brand") {
		t.Errorf("bash lost the settings actions: %q", got)
	}
}

// --only refuses a group whose tools are not here, so completion asks macup.
func TestCompletionTakesStepGroupsFromMacup(t *testing.T) {
	stub := `macup() { [ "$*" = "list --complete" ] && printf 'brew\nbrew-update\n'; }
`
	got := runShellCompletion(t, bashCompletionScript, stub+`source "$1"
COMP_WORDS=(macup --only ''); COMP_CWORD=2
_macup_complete
printf '%s\n' "${COMPREPLY[@]}"`, "/bin/bash", "--norc", "--noprofile")
	if !slices.Equal(got, []string{"brew", "brew-update"}) {
		t.Errorf("bash --only offers %q", got)
	}
	got = runShellCompletion(t, zshCompletionScript, stub+`compdef() { }
_values() { shift 3; print -rl -- "$@" }
source "$1"
_macup_only_steps`, "/bin/zsh", "-f")
	if !slices.Equal(got, []string{"brew", "brew-update"}) {
		t.Errorf("zsh --only offers %q", got)
	}
	if !strings.Contains(fishCompletionScript, `-l only -d "Run only matching steps or groups" -xa "(macup list --complete 2>/dev/null)"`) {
		t.Error("fish --only does not ask macup")
	}
}

func TestListCompleteNamesOnlyGroupsThatRun(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-update", Lane: state.LaneBrew},
		{ID: "apps-audit", Lane: state.LaneSystem},
	}
	_, out := captureStdout(t, func() int {
		return listCompletions(steps, nil)
	})
	got := strings.Fields(out)
	for _, want := range []string{"brew", "apps", "brew-update", "apps-audit"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, refused := range []string{"go", "python", "rust", "k8s", "docker", "jvm"} {
		if slices.Contains(got, refused) {
			t.Errorf("offers %q, which --only refuses here: %q", refused, got)
		}
	}
}

func TestRollbackCompleteNamesSavedPackages(t *testing.T) {
	_, store := scheduleFixture(t)
	for _, rec := range []*state.RollbackRecord{
		{ID: "a", Kind: "formula", Name: "user/tap/jq", OldVer: "1", NewVer: "2", Status: "active"},
		{ID: "b", Kind: "cask", Name: "rectangle", OldVer: "1", NewVer: "2", Status: "active"},
		{ID: "c", Kind: "formula", Name: "wget", OldVer: "1", NewVer: "2", Status: "rolled_back"},
	} {
		rec.Timestamp, rec.ExpiresAt = time.Now(), time.Now().Add(time.Hour)
		if err := store.SaveRollback(rec); err != nil {
			t.Fatal(err)
		}
	}
	code, out := captureStdout(t, func() int {
		return rollbackCompletions(store)
	})
	got := strings.Fields(out)
	slices.Sort(got)
	if code != 0 || !slices.Equal(got, []string{"jq", "rectangle"}) {
		t.Fatalf("code=%d names=%q", code, got)
	}
}

func TestCompletionAsksForRollbackNames(t *testing.T) {
	stub := `macup() { [ "$*" = "rollback --complete" ] && printf 'jq\nrectangle\n'; }
`
	got := runShellCompletion(t, bashCompletionScript, stub+`source "$1"
COMP_WORDS=(macup rollback ''); COMP_CWORD=2
_macup_complete
printf '%s\n' "${COMPREPLY[@]}"`, "/bin/bash", "--norc", "--noprofile")
	if !slices.Equal(got, []string{"jq", "rectangle"}) {
		t.Errorf("bash rollback offers %q", got)
	}
	for _, script := range []string{zshCompletionScript, fishCompletionScript} {
		if !strings.Contains(script, "macup rollback --complete") {
			t.Error("a script does not ask for rollback names")
		}
	}
	for _, args := range []string{"rollback --complete", "list --complete", "adopt --complete"} {
		if _, err := parseFlags(strings.Fields(args)); err != nil {
			t.Errorf("parseFlags(%q) = %v", args, err)
		}
	}
}

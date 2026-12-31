package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// runShellCompletion sources script in a clean shell. Each probe defines
// macup as a function, so no binary can run.
func runShellCompletion(t *testing.T, script, probe string, shell ...string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "completion")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell[0], append(shell[1:], "-c", probe, "probe", path)...)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func bashReplies(t *testing.T, words string) []string {
	t.Helper()
	return runShellCompletion(t, bashCompletionScript, `macup() { :; }
source "$1"
COMP_WORDS=(macup `+words+`); COMP_CWORD=$((${#COMP_WORDS[@]} - 1))
_macup_complete
printf '%s\n' "${COMPREPLY[@]}"`, "/bin/bash", "--norc", "--noprofile")
}

// zshOptions lists the options _arguments is given for sub, "" being a bare macup.
func zshOptions(t *testing.T, sub string) []string {
	t.Helper()
	specs := runShellCompletion(t, zshCompletionScript, `macup() { :; }
compdef() { }
_describe() { }
_arguments() {
  if [[ $1 == -C && -n "`+sub+`" ]]; then state=args; words=(`+sub+`); return; fi
  print -rl -- "$@"
}
source "$1"
_macup || true`, "/bin/zsh", "-f")
	option := regexp.MustCompile(`^(?:\([^)]*\))?(-{1,2}[a-z][a-z-]*)`)
	var out []string
	for _, spec := range specs {
		if m := option.FindStringSubmatch(spec); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

// fishOptions applies each completion's condition to a line holding sub.
func fishOptions(t *testing.T, sub string) []string {
	t.Helper()
	shared := map[string]string{}
	for _, m := range regexp.MustCompile(`set -l (\w+) -c macup -n "([^"]*)"`).FindAllStringSubmatch(fishCompletionScript, -1) {
		shared["complete $"+m[1]] = m[2]
	}
	variable := regexp.MustCompile(`^complete \$\w+`)
	condition := regexp.MustCompile(` -n "([^"]*)"`)
	flag := regexp.MustCompile(` -([ls]) ([a-z-]+)`)
	holds := func(cond string) bool {
		for _, part := range strings.Split(cond, "; and ") {
			part, negated := strings.CutPrefix(part, "not ")
			got := sub == "" && part == "__fish_use_subcommand"
			if list, ok := strings.CutPrefix(part, "__fish_seen_subcommand_from "); ok {
				got = slices.Contains(strings.Fields(list), sub)
			} else if part != "__fish_use_subcommand" {
				t.Fatalf("unknown fish condition %q", part)
			}
			if got == negated {
				return false
			}
		}
		return true
	}
	var out []string
	for _, line := range strings.Split(fishCompletionScript, "\n") {
		if !strings.HasPrefix(line, "complete ") {
			continue
		}
		cond := ""
		if name := variable.FindString(line); name != "" {
			cond = shared[name]
		} else if m := condition.FindStringSubmatch(line); m != nil {
			cond = m[1]
		}
		if cond != "" && !holds(cond) {
			continue
		}
		// Descriptions mention flags too, so stop before them.
		spec, _, _ := strings.Cut(line, ` -d "`)
		for _, m := range flag.FindAllStringSubmatch(spec, -1) {
			dash := map[string]string{"l": "--", "s": "-"}[m[1]]
			out = append(out, dash+m[2])
		}
	}
	return out
}

// A run or check refuses another command's flag, so completion must not offer
// one. The accepted flags come from the list the parser checks.
func TestCompletionOffersOnlyFlagsARunAccepts(t *testing.T) {
	// These show something else instead of starting a run, so they are accepted too.
	accepted := slices.Concat(runFlags, []string{"--list", "--last", "--version", "-h", "--help"})
	check := func(name string, offered []string, extra ...string) {
		t.Helper()
		for _, f := range offered {
			if !slices.Contains(accepted, f) && !slices.Contains(extra, f) {
				t.Errorf("%s offers %s, which macup refuses", name, f)
			}
		}
	}
	complete := func(name string, offered []string) {
		t.Helper()
		check(name, offered)
		for _, f := range runFlags {
			if !slices.Contains(offered, f) {
				t.Errorf("%s does not offer %s", name, f)
			}
		}
	}

	for name, words := range map[string]string{"bare": `-`, "after a flag": `--dry-run -`, "run": `run -`, "flag then run": `--plain run -`} {
		complete("bash "+name, bashReplies(t, words))
	}
	check("bash check", bashReplies(t, `check -`), "--exit-code")
	if got := bashReplies(t, `--plain status -`); !slices.Contains(got, "--prompt") {
		t.Errorf("bash lost the status flags after a leading flag: %q", got)
	}

	complete("zsh bare", zshOptions(t, ""))
	check("zsh run", zshOptions(t, "run"))
	check("zsh check", zshOptions(t, "check"), "--exit-code")

	complete("fish bare", fishOptions(t, ""))
	complete("fish run", fishOptions(t, "run"))
	check("fish check", fishOptions(t, "check"), "--exit-code")
	// The owning commands still get their own flags.
	for flag, sub := range map[string]string{"--since": "diff", "--deep": "audit", "--prompt": "status",
		"--greeting": "status", "--explain": "daemon", "--prune": "rollback", "--unquarantine": "rollback",
		"--enable": "touchid", "--disable": "touchid", "--all": "adopt"} {
		if !slices.Contains(fishOptions(t, sub), flag) {
			t.Errorf("fish %s lost %s", sub, flag)
		}
	}
}

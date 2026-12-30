package providers

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func assertEnvContains(t *testing.T, env []string, substr string) {
	t.Helper()
	for _, kv := range env {
		if strings.Contains(kv, substr) {
			return
		}
	}
	t.Errorf("expected env to contain %q, got %v", substr, env)
}

func makeFakeGitRepo(t *testing.T, dir, headSHA string) string {
	t.Helper()
	mkFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n", 0o644)
	refPath := filepath.Join(dir, ".git", "refs", "heads", "main")
	mkFile(t, refPath, headSHA+"\n", 0o644)
	return refPath
}

type providerRunCase struct {
	id            string
	setup         func(t *testing.T, home string) (paths map[string]string, brew *BrewEnv, dryFn, okFn, failFn func(runner.CmdSpec) runner.Result, isMutating func(runner.CmdSpec) bool)
	wantDrySubstr string
	wantOK        func(t *testing.T, sr state.StepRecord, specs []runner.CmdSpec)
	wantFailFix   string
}

func versionBumpRunCase(
	id, binName, binRel string,
	updateArgs []string,
	beforeOut, afterOut, wantDry, wantDisplay, wantFix string,
	extraSetup func(t *testing.T, home string),
) providerRunCase {
	return providerRunCase{
		id: id,
		setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
			bin := filepath.Join(home, filepath.FromSlash(binRel))
			mkExec(t, bin)
			if extraSetup != nil {
				extraSetup(t, home)
			}
			upgraded := false
			isUpdate := func(spec runner.CmdSpec) bool { return reflect.DeepEqual(spec.Args, updateArgs) }
			return map[string]string{binName: bin}, nil,
				func(runner.CmdSpec) runner.Result { return runner.Result{Output: beforeOut} },
				func(spec runner.CmdSpec) runner.Result {
					if isUpdate(spec) {
						upgraded = true
						return runner.Result{}
					}
					if upgraded {
						return runner.Result{Output: afterOut}
					}
					return runner.Result{Output: beforeOut}
				},
				func(spec runner.CmdSpec) runner.Result {
					if isUpdate(spec) {
						return runner.Result{Output: "error: update failed\n", ExitCode: 1}
					}
					return runner.Result{Output: beforeOut}
				},
				isUpdate
		},
		wantDrySubstr: wantDry,
		wantOK: func(t *testing.T, sr state.StepRecord, specs []runner.CmdSpec) {
			if len(sr.Changes) != 1 || sr.Changes[0].Display != wantDisplay {
				t.Errorf("%s changes = %+v, want %s", id, sr.Changes, wantDisplay)
			}
			if len(specs) != 3 || !reflect.DeepEqual(specs[1].Args, updateArgs) || !specs[1].DisableStall {
				t.Errorf("%s specs = %+v", id, specs)
			}
		},
		wantFailFix: wantFix,
	}
}

func TestEcosystemProvidersDryRunSuccessFailAndNeutralDir(t *testing.T) {
	cases := []providerRunCase{
		versionBumpRunCase(
			"poetry", "poetry", ".local/bin/poetry",
			[]string{"self", "update", "--no-interaction"},
			"Poetry (version 1.8.3)\n", "Poetry (version 1.8.4)\n",
			"1.8.3 (dry-run)", "1.8.3 -> 1.8.4", "poetry self update", nil,
		),
		{
			id: "pixi",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				bin := filepath.Join(home, ".pixi", "bin", "pixi")
				mkExec(t, bin)
				mkDir(t, filepath.Join(home, ".pixi", "envs", "ripgrep"))
				upgraded := false
				return map[string]string{"pixi": bin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "pixi 0.35.0\n"} },
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) >= 1 && spec.Args[0] == "self-update" {
							upgraded = true
							return runner.Result{}
						}
						if len(spec.Args) >= 2 && spec.Args[0] == "global" && spec.Args[1] == "update" {
							return runner.Result{Output: "Updated ripgrep\n"}
						}
						if upgraded {
							return runner.Result{Output: "pixi 0.36.0\n"}
						}
						return runner.Result{Output: "pixi 0.35.0\n"}
					},
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) >= 1 && (spec.Args[0] == "self-update" || spec.Args[0] == "global") {
							return runner.Result{Output: "error: offline\n", ExitCode: 1}
						}
						return runner.Result{Output: "pixi 0.35.0\n"}
					},
					func(spec runner.CmdSpec) bool {
						return len(spec.Args) >= 1 && (spec.Args[0] == "self-update" || spec.Args[0] == "global")
					}
			},
			wantDrySubstr: "global envs present (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != "0.35.0 -> 0.36.0" || !strings.Contains(sr.Summary, "globals updated") {
					t.Errorf("pixi result: summary=%q changes=%+v", sr.Summary, sr.Changes)
				}
			},
			wantFailFix: "pixi global update",
		},
		{
			id: "conda",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				prefix := filepath.Join(home, "miniconda3")
				bin := filepath.Join(prefix, "bin", "conda")
				mkExec(t, bin)
				mkDir(t, filepath.Join(prefix, "conda-meta"))
				upgraded := false
				return map[string]string{"conda": bin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "conda 24.9.0\n"} },
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) >= 1 && spec.Args[0] == "update" {
							upgraded = true
							return runner.Result{}
						}
						if upgraded {
							return runner.Result{Output: "conda 24.11.0\n"}
						}
						return runner.Result{Output: "conda 24.9.0\n"}
					},
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) >= 1 && spec.Args[0] == "update" {
							return runner.Result{Output: "error: solver failed\n", ExitCode: 1}
						}
						return runner.Result{Output: "conda 24.9.0\n"}
					},
					func(spec runner.CmdSpec) bool { return len(spec.Args) >= 1 && spec.Args[0] == "update" }
			},
			wantDrySubstr: "conda 24.9.0 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, specs []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != "conda 24.9.0 -> 24.11.0" {
					t.Errorf("conda changes = %+v", sr.Changes)
				}
				assertEnvContains(t, specs[1].Env, "CONDA_ALWAYS_YES=true")
				assertEnvContains(t, specs[1].Env, "MAMBA_ROOT_PREFIX=")
			},
			wantFailFix: "conda update --name base --yes --quiet conda",
		},
		{
			id: "pyenv",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				gitBin := filepath.Join(home, "bin", "git")
				mkExec(t, gitBin)
				ref := makeFakeGitRepo(t, filepath.Join(home, ".pyenv"), "1111111aaaaaaa")
				return map[string]string{"git": gitBin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{} },
					func(spec runner.CmdSpec) runner.Result {
						mkFile(t, ref, "2222222bbbbbbb\n", 0o644)
						return runner.Result{}
					},
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "fatal: unable to access repo\n", ExitCode: 128}
					},
					func(spec runner.CmdSpec) bool { return spec.Name == "git" }
			},
			wantDrySubstr: "1 repo (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != ".pyenv 1111111 -> 2222222" {
					t.Errorf("pyenv changes = %+v", sr.Changes)
				}
			},
			wantFailFix: "pull --ff-only",
		},
		{
			id: "coursier",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				csDir := filepath.Join(home, "Library", "Application Support", "Coursier", "bin")
				csBin := filepath.Join(csDir, "cs")
				mkExec(t, csBin)
				mkExec(t, filepath.Join(csDir, "scala-cli"))
				return map[string]string{"cs": csBin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "2.1.14\n"} },
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "Updated /Users/test/bin/scala-cli (1.5.0 -> 1.5.4)\n"}
					},
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "error: download failed\n", ExitCode: 1}
					},
					func(spec runner.CmdSpec) bool { return len(spec.Args) == 1 && spec.Args[0] == "update" }
			},
			wantDrySubstr: "2.1.14 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != "scala-cli updated" {
					t.Errorf("coursier changes = %+v", sr.Changes)
				}
			},
			wantFailFix: "cs update",
		},
		versionBumpRunCase(
			"jbang", "jbang", ".jbang/bin/jbang",
			[]string{"version", "--update"},
			"0.119.0\n", "0.120.0\n",
			"0.119.0 (dry-run)", "0.119.0 -> 0.120.0", "jbang version --update",
			func(t *testing.T, home string) { mkDir(t, filepath.Join(home, ".jbang", "currentjdk")) },
		),
		{
			id: "rbenv",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				gitBin := filepath.Join(home, "bin", "git")
				mkExec(t, gitBin)
				ref1 := makeFakeGitRepo(t, filepath.Join(home, ".rbenv"), "aaaaaaa1111111")
				makeFakeGitRepo(t, filepath.Join(home, ".rbenv", "plugins", "ruby-build"), "ccccccc3333333")
				return map[string]string{"git": gitBin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{} },
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) >= 2 && spec.Args[1] == filepath.Join(home, ".rbenv") {
							mkFile(t, ref1, "bbbbbbb2222222\n", 0o644)
						}
						return runner.Result{}
					},
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "fatal: could not read from remote\n", ExitCode: 128}
					},
					func(spec runner.CmdSpec) bool { return spec.Name == "git" }
			},
			wantDrySubstr: "2 repos (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != ".rbenv aaaaaaa -> bbbbbbb" {
					t.Errorf("rbenv changes = %+v", sr.Changes)
				}
			},
			wantFailFix: "pull --ff-only",
		},
		{
			id: "elixir-mix",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				mixBin := filepath.Join(home, "bin", "mix")
				mkExec(t, mixBin)
				mkFile(t, filepath.Join(home, ".mix", "archives", "hex-2.1.1.ez"), "zip", 0o644)
				return map[string]string{"mix": mixBin}, nil,
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "Erlang/OTP 27\n\nMix 1.17.3 (compiled with Erlang/OTP 27)\n"}
					},
					func(runner.CmdSpec) runner.Result { return runner.Result{} },
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) > 0 && spec.Args[0] == "local.hex" {
							return runner.Result{Output: "error: hex unreachable\n", ExitCode: 1}
						}
						return runner.Result{}
					},
					func(spec runner.CmdSpec) bool {
						return len(spec.Args) > 0 && (spec.Args[0] == "local.hex" || spec.Args[0] == "local.rebar")
					}
			},
			wantDrySubstr: "Mix 1.17.3 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, specs []runner.CmdSpec) {
				if sr.Summary != "hex + rebar current" || len(specs) != 2 {
					t.Errorf("elixir-mix summary=%q specs=%+v", sr.Summary, specs)
				}
			},
			wantFailFix: "mix local.hex --force",
		},
		versionBumpRunCase(
			"ghcup", "ghcup", ".ghcup/bin/ghcup",
			[]string{"upgrade"},
			"0.1.30.0\n", "0.1.40.0\n",
			"0.1.30.0 (dry-run)", "0.1.30.0 -> 0.1.40.0", "ghcup upgrade", nil,
		),
		{
			id: "juliaup",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				bin := filepath.Join(home, ".juliaup", "bin", "juliaup")
				mkExec(t, bin)
				mkFile(t, filepath.Join(home, ".julia", "juliaup", "juliaup.json"), `{}`, 0o644)
				upgraded := false
				return map[string]string{"juliaup": bin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "Juliaup 1.17.9\n"} },
					func(spec runner.CmdSpec) runner.Result {
						if reflect.DeepEqual(spec.Args, []string{"self", "update"}) {
							upgraded = true
							return runner.Result{}
						}
						if reflect.DeepEqual(spec.Args, []string{"update"}) {
							return runner.Result{Output: "Updating channel release\n"}
						}
						if upgraded {
							return runner.Result{Output: "1.17.13\n"}
						}
						return runner.Result{Output: "1.17.9\n"}
					},
					func(spec runner.CmdSpec) runner.Result {
						if reflect.DeepEqual(spec.Args, []string{"update"}) {
							return runner.Result{Output: "error: mirror failed\n", ExitCode: 1}
						}
						return runner.Result{Output: "1.17.9\n"}
					},
					func(spec runner.CmdSpec) bool {
						return reflect.DeepEqual(spec.Args, []string{"self", "update"}) || reflect.DeepEqual(spec.Args, []string{"update"})
					}
			},
			wantDrySubstr: "Juliaup 1.17.9 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != "1.17.9 -> 1.17.13" || !strings.Contains(sr.Summary, "channels updated") {
					t.Errorf("juliaup summary=%q changes=%+v", sr.Summary, sr.Changes)
				}
			},
			wantFailFix: "juliaup update",
		},
		{
			id: "opam",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				bin := filepath.Join(home, "bin", "opam")
				mkExec(t, bin)
				mkDir(t, filepath.Join(home, ".opam", "default"))
				return map[string]string{"opam": bin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "2.3.0\n"} },
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) > 0 && spec.Args[0] == "upgrade" {
							return runner.Result{Output: "Upgraded dune to 3.17.0\n"}
						}
						return runner.Result{}
					},
					func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) > 0 && spec.Args[0] == "upgrade" {
							return runner.Result{Output: "error: solver conflict\n", ExitCode: 1}
						}
						return runner.Result{}
					},
					func(spec runner.CmdSpec) bool {
						return len(spec.Args) > 0 && (spec.Args[0] == "update" || spec.Args[0] == "upgrade")
					}
			},
			wantDrySubstr: "2.3.0 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, specs []runner.CmdSpec) {
				if len(specs) != 2 || !reflect.DeepEqual(specs[1].Args, []string{"upgrade", "--yes", "--no-depexts"}) || !specs[1].DisableStall {
					t.Errorf("opam must run upgrade --yes --no-depexts with DisableStall, got %+v", specs)
				}
				assertEnvContains(t, specs[1].Env, "OPAMYES=1")
				if sr.Summary != "packages upgraded" {
					t.Errorf("opam summary = %q, want packages upgraded", sr.Summary)
				}
			},
			wantFailFix: "opam update && opam upgrade --no-depexts",
		},
		{
			id: "elan",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				bin := filepath.Join(home, ".elan", "bin", "elan")
				mkExec(t, bin)
				mkDir(t, filepath.Join(home, ".elan", "toolchains", "leanprover--lean4---v4.13.0"))
				showOut := "active toolchain\n----------------\nleanprover/lean4:v4.13.0 (default)\nLean (version 4.13.0, aarch64-apple-darwin)\n"
				updated := false
				return map[string]string{"elan": bin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: showOut} },
					func(spec runner.CmdSpec) runner.Result {
						switch {
						case reflect.DeepEqual(spec.Args, []string{"self", "update"}):
							updated = true
							return runner.Result{}
						case reflect.DeepEqual(spec.Args, []string{"--version"}):
							if updated {
								return runner.Result{Output: "elan 4.1.2\n"}
							}
							return runner.Result{Output: "elan 3.1.1\n"}
						case reflect.DeepEqual(spec.Args, []string{"update"}):
							return runner.Result{Output: "error: unrecognized subcommand 'update'\n", ExitCode: 2}
						default:
							return runner.Result{Output: showOut}
						}
					},
					func(spec runner.CmdSpec) runner.Result {
						if reflect.DeepEqual(spec.Args, []string{"self", "update"}) {
							return runner.Result{Output: "error: github 503\n", ExitCode: 1}
						}
						return runner.Result{Output: showOut}
					},
					func(spec runner.CmdSpec) bool {
						return reflect.DeepEqual(spec.Args, []string{"self", "update"}) || reflect.DeepEqual(spec.Args, []string{"update"})
					}
			},
			wantDrySubstr: "4.13.0 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != "elan 3.1.1 -> 4.1.2" {
					t.Errorf("elan changes = %+v", sr.Changes)
				}
			},
			wantFailFix: "elan self update",
		},
		versionBumpRunCase(
			"zvm", "zvm", ".zvm/self/zvm",
			[]string{"upgrade"},
			"0.8.0\n", "0.8.5\n",
			"0.8.0 (dry-run)", "0.8.0 -> 0.8.5", "zvm upgrade", nil,
		),
		versionBumpRunCase(
			"proto", "proto", ".proto/bin/proto",
			[]string{"upgrade"},
			"0.42.0\n", "0.43.0\n",
			"0.42.0 (dry-run)", "0.42.0 -> 0.43.0", "proto upgrade", nil,
		),
		{
			id: "krew",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				kBin := filepath.Join(home, "bin", "kubectl")
				mkExec(t, kBin)
				mkExec(t, filepath.Join(home, ".krew", "bin", "kubectl-krew"))
				return map[string]string{"kubectl": kBin}, nil,
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "PLUGIN  VERSION\nctx     v0.9.5\nns      v0.9.5\n"}
					},
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "Upgraded plugin: ctx\n"} },
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "error: index sync failed\n", ExitCode: 1}
					},
					func(spec runner.CmdSpec) bool { return reflect.DeepEqual(spec.Args, []string{"krew", "upgrade"}) }
			},
			wantDrySubstr: "2 plugins (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, specs []runner.CmdSpec) {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != "ctx upgraded" {
					t.Errorf("krew changes = %+v", sr.Changes)
				}
				assertEnvContains(t, specs[0].Env, ".krew/bin")
			},
			wantFailFix: "kubectl krew upgrade",
		},
		{
			id: "cocoapods",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				podBin := filepath.Join(home, "bin", "pod")
				mkExec(t, podBin)
				mkDir(t, filepath.Join(home, ".cocoapods", "repos", "trunk"))
				return map[string]string{"pod": podBin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "1.16.2\n"} },
					func(runner.CmdSpec) runner.Result { return runner.Result{} },
					func(runner.CmdSpec) runner.Result {
						return runner.Result{Output: "error: CDN unreachable\n", ExitCode: 1}
					},
					func(spec runner.CmdSpec) bool {
						return reflect.DeepEqual(spec.Args, []string{"repo", "update", "--silent"})
					}
			},
			wantDrySubstr: "1.16.2 (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if sr.Summary != "specs repos updated" {
					t.Errorf("cocoapods summary = %q, want specs repos updated", sr.Summary)
				}
			},
			wantFailFix: "pod repo update",
		},
		{
			id: "tldr",
			setup: func(t *testing.T, home string) (map[string]string, *BrewEnv, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) runner.Result, func(runner.CmdSpec) bool) {
				tldrBin := filepath.Join(home, "bin", "tldr")
				mkExec(t, tldrBin)
				mkDir(t, filepath.Join(home, ".cache", "tldr"))
				return map[string]string{"tldr": tldrBin}, nil,
					func(runner.CmdSpec) runner.Result { return runner.Result{} },
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "Successfully updated cache.\n"} },
					func(runner.CmdSpec) runner.Result { return runner.Result{Output: "error: HTTP 503\n", ExitCode: 1} },
					func(spec runner.CmdSpec) bool { return reflect.DeepEqual(spec.Args, []string{"--update"}) }
			},
			wantDrySubstr: "cache ready (dry-run)",
			wantOK: func(t *testing.T, sr state.StepRecord, _ []runner.CmdSpec) {
				if sr.Summary != "cache updated" {
					t.Errorf("tldr summary = %q, want cache updated", sr.Summary)
				}
			},
			wantFailFix: "tldr --update",
		},
	}

	// A dry run asks these tools nothing about updates.
	notQueried := map[string]bool{}
	for _, id := range strings.Fields("poetry pixi conda pyenv coursier jbang rbenv elixir-mix ghcup juliaup opam elan zvm tldr proto krew cocoapods") {
		notQueried[id] = true
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			home := isolateEcosystemEnv(t)
			neutralDir := t.TempDir()
			paths, brew, dryFn, okFn, failFn, isMutating := tc.setup(t, home)
			st := findStepByID(t, optionalEcosystemSteps(brew), tc.id)

			// 1. Dry-run
			dryR := &ecoMockRunner{paths: paths, runFn: dryFn}
			drySR := execStepWithNeutralDir(t, st, nil, dryR, true, neutralDir)
			want, wantSubstr := state.StatusOK, tc.wantDrySubstr
			if notQueried[tc.id] {
				want, wantSubstr = state.StatusSkip, strings.TrimSuffix(wantSubstr, " (dry-run)")
			}
			if drySR.Status != want || drySR.NotChecked != notQueried[tc.id] || !strings.Contains(drySR.Summary, wantSubstr) {
				t.Fatalf("%s dry-run failed: status=%s summary=%q wantSubstr=%q", tc.id, drySR.Status, drySR.Summary, tc.wantDrySubstr)
			}

			// 2. Live success + neutral Dir propagation
			okR := &ecoMockRunner{paths: paths, runFn: okFn}
			okSR := execStepWithNeutralDir(t, st, nil, okR, false, neutralDir)
			if okSR.Status != state.StatusOK {
				t.Fatalf("%s live success failed: status=%s summary=%q problems=%+v", tc.id, okSR.Status, okSR.Summary, okSR.Problems)
			}
			okSpecs := okR.recordedSpecs()
			mutated := 0
			for _, sp := range okSpecs {
				if isMutating(sp) {
					mutated++
					if sp.Dir != neutralDir {
						t.Errorf("%s mutating command %s %v got Dir=%q, want neutralDir %q", tc.id, sp.Name, sp.Args, sp.Dir, neutralDir)
					}
				}
			}
			if mutated == 0 {
				t.Errorf("%s live run executed 0 mutating commands; specs=%+v", tc.id, okSpecs)
			}
			if tc.wantOK != nil {
				tc.wantOK(t, okSR, okSpecs)
			}

			// 3. Live failure
			failR := &ecoMockRunner{paths: paths, runFn: failFn}
			failSR := execStepWithNeutralDir(t, st, nil, failR, false, neutralDir)
			if failSR.Status != state.StatusWarn || !strings.Contains(strings.Join(failSR.FixHints, "\n"), tc.wantFailFix) {
				t.Fatalf("%s live failure handling broken: status=%s fixes=%v wantFix=%q", tc.id, failSR.Status, failSR.FixHints, tc.wantFailFix)
			}
		})
	}
}

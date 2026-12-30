package providers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var reReclaimed = regexp.MustCompile(`(?i)(?:(?:reclaimed space|total):|(?:reclaimed|freed)\s*:?)\s*([0-9.]+)\s*([TGMK]?i?B)`)

// ParseReclaimedKiB extracts reclaimed bytes in KiB from Docker / BuildKit / pnpm output.
func ParseReclaimedKiB(out string) int64 {
	m := reReclaimed.FindStringSubmatch(out)
	if len(m) != 3 {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	unit := strings.ToUpper(m[2])
	var mult float64 = 1
	switch {
	case strings.HasPrefix(unit, "T"):
		mult = 1e12
	case strings.HasPrefix(unit, "G"):
		mult = 1e9
	case strings.HasPrefix(unit, "M"):
		mult = 1e6
	case strings.HasPrefix(unit, "K"):
		mult = 1e3
	}
	return int64(v * mult / 1024.0)
}

func FormatKiB(kib int64) string {
	if kib <= 0 {
		return "0 MB"
	}
	gb := float64(kib) / 1048576.0
	if gb >= 100 {
		return fmt.Sprintf("%.0f GB", gb)
	}
	if gb >= 0.95 {
		return fmt.Sprintf("%.1f GB", gb)
	}
	mb := (kib + 512) / 1024
	if mb < 1 {
		return "<1 MB"
	}
	return fmt.Sprintf("%d MB", mb)
}

const (
	goCacheMinCleanKiB   = 1024 * 1024 // 1 GiB: keep warm build caches below threshold
	npmCacheMinCleanKiB  = 256 * 1024  // 256 MiB: keep warm npm cache below threshold
	bunCacheMinCleanKiB  = 256 * 1024  // 256 MiB: keep warm bun cache below threshold
	yarnCacheMinCleanKiB = 256 * 1024  // 256 MiB: keep warm Yarn v1 cache below threshold
	npxMaxAge            = 14 * 24 * time.Hour
)

func cleanSizedCache(
	ctx context.Context,
	sc *engine.StepContext,
	cacheDir string,
	minKiB int64,
	warmLabel, thresholdLabel, failNote string,
	preCheck func() bool,
	spec runner.CmdSpec,
) (bool, int64, string) {
	before := dirSizeKiB(cacheDir)
	if before < minKiB {
		return false, 0, fmt.Sprintf("%s %s (<%s, kept warm)", warmLabel, FormatKiB(before), thresholdLabel)
	}
	if preCheck != nil && !preCheck() {
		return false, 0, ""
	}
	res := sc.RunCmd(ctx, spec)
	after := dirSizeKiB(cacheDir)
	if res.ExitCode != 0 {
		return false, 0, failNote
	}
	return true, max64(0, before-after), ""
}

func housekeepingStep(brew *BrewEnv, allUpDeps []string) *engine.Step {
	return &engine.Step{
		ID:        "housekeeping",
		Name:      "Housekeeping (parallel)",
		ShortName: "Housekeeping",
		Lane:      state.LaneWrapup,
		DependsOn: allUpDeps,
		LocalOnly: true,
		Autonomy:  engine.AutonomyInteractiveOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.DryRun {
				sc.OK("Would clean stale caches (npm/bun/yarn v1 >=256MB, npx >14d, pnpm, uv, conda, go >=1GB, nvm, docker/podman >7d, backups)")
				sc.SetHeadline("skipped (dry-run)")
				return
			}

			type cleanJob struct {
				name string
				run  func(ctx context.Context) (ok bool, reclaimedKiB int64, note string)
			}

			home, homeErr := os.UserHomeDir()
			hasHome := homeErr == nil && filepath.IsAbs(home)
			var jobs []cleanJob

			if hasHome {
				npmBin, hasNPM := resolveNPMBin(sc.Runner, sc.Config, brew)
				if !hasNPM && brew != nil && brew.NPM != "" {
					if _, err := os.Stat(brew.NPM); err == nil {
						npmBin, hasNPM = brew.NPM, true
					}
				}
				if !hasNPM {
					if p, ok := resolveUserToolBin(sc.Runner, "npm", ".volta/bin/npm"); ok {
						npmBin, hasNPM = p, true
					}
				}
				if hasNPM {
					jobs = append(jobs, cleanJob{
						name: "npm",
						run: func(ctx context.Context) (bool, int64, string) {
							return cleanSizedCache(ctx, sc, filepath.Join(home, ".npm", "_cacache"),
								npmCacheMinCleanKiB, "npm cache", "256 MB", "npm cache clean failed", nil,
								runner.CmdSpec{
									Name:    npmBin,
									Args:    []string{"cache", "clean", "--force"},
									Env:     withPrependPath(sc.Runner, filepath.Dir(npmBin)),
									Timeout: 60 * time.Second,
								})
						},
					})
				}
			}

			if hasHome {
				npmRoot := filepath.Join(home, ".npm")
				npxDir := filepath.Join(npmRoot, "_npx")
				if npmInfo, err := os.Lstat(npmRoot); err == nil && npmInfo.Mode()&os.ModeSymlink == 0 && npmInfo.IsDir() {
					if npxInfo, err := os.Lstat(npxDir); err == nil && npxInfo.Mode()&os.ModeSymlink == 0 && npxInfo.IsDir() {
						jobs = append(jobs, cleanJob{
							name: "npx",
							run: func(ctx context.Context) (bool, int64, string) {
								// Long-lived tools keep running from their npx entry.
								ps := sc.Runner.Run(ctx, runner.CmdSpec{Name: "/bin/ps", Args: []string{"-axww", "-o", "command="}, Timeout: 10 * time.Second})
								if !probeSucceeded(ps) {
									return false, 0, ""
								}
								inUse := func(entry string) bool { return strings.Contains(ps.Output, "/_npx/"+entry+"/") }
								freed, removed := pruneAgedSubdirs(npxDir, time.Now().Add(-npxMaxAge), inUse)
								if removed == 0 {
									return false, 0, ""
								}
								return true, freed, ""
							},
						})
					}
				}
			}

			if _, err := sc.Runner.LookPath("pnpm"); err == nil {
				if findPNPMStoreDir(home) != "" {
					jobs = append(jobs, cleanJob{
						name: "pnpm store",
						run: func(ctx context.Context) (bool, int64, string) {
							res := sc.RunCmd(ctx, runner.CmdSpec{
								Name:    "pnpm",
								Args:    []string{"store", "prune"},
								Env:     nonInteractiveEnv(),
								Timeout: 60 * time.Second,
							})
							if res.ExitCode != 0 {
								return false, 0, "pnpm store prune failed (harmless)"
							}
							return true, ParseReclaimedKiB(res.Output), ""
						},
					})
				}
			}

			if bunDir := bunInstallDir(); bunDir != "" {
				if bunBin, ok := resolveUserToolBin(sc.Runner, "bun", filepath.Join(bunDir, "bin", "bun")); ok {
					cacheDir := filepath.Join(bunDir, "install", "cache")
					if st, err := os.Stat(cacheDir); err == nil && st.IsDir() {
						jobs = append(jobs, cleanJob{
							name: "bun cache",
							run: func(ctx context.Context) (bool, int64, string) {
								return cleanSizedCache(ctx, sc, cacheDir,
									bunCacheMinCleanKiB, "bun cache", "256 MB", "bun cache clean failed (harmless)", nil,
									runner.CmdSpec{
										Name:    bunBin,
										Args:    []string{"pm", "cache", "rm"},
										Env:     nonInteractiveEnv(),
										Timeout: 60 * time.Second,
									})
							},
						})
					}
				}
			}

			if hasHome {
				if yarnBin, ok := resolveUserToolBin(sc.Runner, "yarn"); ok {
					cacheDir := filepath.Join(home, "Library", "Caches", "Yarn")
					if st, err := os.Stat(cacheDir); err == nil && st.IsDir() {
						jobs = append(jobs, cleanJob{
							name: "Yarn v1 cache",
							run: func(ctx context.Context) (bool, int64, string) {
								return cleanSizedCache(ctx, sc, cacheDir,
									yarnCacheMinCleanKiB, "Yarn cache", "256 MB", "yarn cache clean failed (harmless)",
									func() bool {
										return strings.HasPrefix(probeToolVersion(ctx, sc.Runner, yarnBin, nil), "1.")
									},
									runner.CmdSpec{
										Name:    yarnBin,
										Args:    []string{"cache", "clean"},
										Env:     nonInteractiveEnv(),
										Timeout: 60 * time.Second,
									})
							},
						})
					}
				}
			}

			if _, err := sc.Runner.LookPath("uv"); err == nil {
				jobs = append(jobs, cleanJob{
					name: "uv",
					run: func(ctx context.Context) (bool, int64, string) {
						if sc.Runner.Run(ctx, runner.CmdSpec{Name: "/usr/bin/pgrep", Args: []string{"-xq", "uv"}, Timeout: 3 * time.Second}).ExitCode == 0 {
							return false, 0, "uv cache not pruned: uv is in use by another program (harmless, skipped)"
						}
						res := sc.RunCmd(ctx, runner.CmdSpec{
							Name:    "uv",
							Args:    []string{"cache", "prune"},
							Timeout: time.Duration(sc.Config.UVPruneTimeoutSec) * time.Second,
						})
						if res.ExitCode == 0 {
							return true, 0, ""
						}
						if res.TimedOut {
							return false, 0, fmt.Sprintf("uv cache prune timed out after %ds (harmless)", sc.Config.UVPruneTimeoutSec)
						}
						return false, 0, fmt.Sprintf("uv cache prune failed (exit %d); harmless", res.ExitCode)
					},
				})
			}

			if inst, ok := detectCondaInstall(sc.Runner, brew, true); ok {
				jobs = append(jobs, cleanJob{
					name: "conda tarballs",
					run: func(ctx context.Context) (bool, int64, string) {
						before := dirSizeKiB(inst.pkgsDir)
						env := nonInteractiveEnv("CONDA_ALWAYS_YES=true", "MAMBA_ROOT_PREFIX="+inst.prefix)
						res := sc.RunCmd(ctx, runner.CmdSpec{
							Name:    inst.binPath,
							Args:    []string{"clean", "--tarballs", "--yes", "--quiet"},
							Env:     env,
							Timeout: 60 * time.Second,
						})
						if res.ExitCode != 0 {
							return false, 0, "conda clean failed (harmless)"
						}
						return true, max64(0, before-dirSizeKiB(inst.pkgsDir)), ""
					},
				})
			}

			if goBin, ok := resolveUserToolBin(sc.Runner, "go", "/usr/local/go/bin/go"); ok {
				jobs = append(jobs, cleanJob{
					name: "Go build",
					run: func(ctx context.Context) (bool, int64, string) {
						cacheDir := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: goBin, Args: []string{"env", "GOCACHE"}, Timeout: 5 * time.Second}).Output)
						return cleanSizedCache(ctx, sc, cacheDir,
							goCacheMinCleanKiB, "Go build cache", "1 GB", "", nil,
							runner.CmdSpec{Name: goBin, Args: []string{"clean", "-cache"}, Timeout: 60 * time.Second})
					},
				})
			}

			nvmSh := filepath.Join(sc.Config.NVMDir, "nvm.sh")
			if safeNvmSh, ok := resolveSafeNVMScript(nvmSh, sc.Config.NVMDir); ok {
				jobs = append(jobs, cleanJob{
					name: "nvm",
					run: func(ctx context.Context) (bool, int64, string) {
						cacheDir := filepath.Join(sc.Config.NVMDir, ".cache")
						before := dirSizeKiB(cacheDir)
						res := sc.RunCmd(ctx, nvmCmdSpec(sc.Config.NVMDir, safeNvmSh, "nvm cache clear", 30*time.Second))
						after := dirSizeKiB(cacheDir)
						return res.ExitCode == 0, max64(0, before-after), ""
					},
				})
			}

			dockerCLI := effectiveContainerCLI(sc.Runner)
			useDocker := false
			if _, err := sc.Runner.LookPath(dockerCLI); err == nil && !sc.Config.SkipDocker {
				if ep := resolveContainerEndpoint(ctx, sc.Runner, dockerCLI); !ep.Local {
					sc.Note(fmt.Sprintf("Image and build cache prune skipped: %s points at %s, not this Mac", dockerCLI, ep.Describe()))
				} else {
					useDocker = sc.Shared.IsDockerUp() || dockerUp(ctx, sc.Runner)
				}
			}
			if useDocker {
				cli := dockerCLI
				label := "Docker"
				if cli == "podman" {
					label = "Podman"
				}
				jobs = append(jobs, cleanJob{
					name: label + " images (>7d)",
					run: func(ctx context.Context) (bool, int64, string) {
						res := sc.RunCmd(ctx, runner.CmdSpec{Name: cli, Args: []string{"image", "prune", "-f", "--filter", "until=168h"}, Timeout: 60 * time.Second})
						return res.ExitCode == 0, ParseReclaimedKiB(res.Output), ""
					},
				})
				if cli != "podman" {
					jobs = append(jobs, cleanJob{
						name: label + " build (>7d)",
						run: func(ctx context.Context) (bool, int64, string) {
							res := sc.RunCmd(ctx, runner.CmdSpec{Name: cli, Args: []string{"builder", "prune", "-f", "--filter", "until=168h"}, Timeout: 120 * time.Second})
							return res.ExitCode == 0, ParseReclaimedKiB(res.Output), ""
						},
					})
				}
			}

			if sc.Config.AutoRemoveOrphans && brew != nil {
				jobs = append(jobs, cleanJob{
					name: "brew orphans",
					run: func(ctx context.Context) (bool, int64, string) {
						res := sc.RunCmd(ctx, runner.CmdSpec{
							Name:    brew.Bin,
							Args:    []string{"autoremove"},
							Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
							Timeout: 60 * time.Second,
						})
						if res.ExitCode != 0 {
							return false, 0, "brew autoremove failed (harmless)"
						}
						return true, 0, ""
					},
				})
			}

			jobs = append(jobs, cleanJob{
				name: "old backups",
				run: func(ctx context.Context) (bool, int64, string) {
					freed := pruneOldBackups(sc.Config.BackupDir, sc.Config.BackupsKeep)
					return true, freed, ""
				},
			})

			diskBefore := state.FreeDiskKiB()
			type cleanRes struct {
				idx  int
				name string
				ok   bool
				kib  int64
				note string
			}
			results := make([]cleanRes, len(jobs))
			var wg sync.WaitGroup
			for i, j := range jobs {
				wg.Add(1)
				go func(idx int, job cleanJob) {
					defer wg.Done()
					ok, kib, note := job.run(ctx)
					results[idx] = cleanRes{idx: idx, name: job.name, ok: ok, kib: kib, note: note}
				}(i, j)
			}
			wg.Wait()
			diskAfter := state.FreeDiskKiB()

			var cleaned []cleanRes
			var sumKiB int64
			for _, r := range results {
				if r.note != "" {
					if strings.Contains(r.note, "failed") && !strings.Contains(r.note, "harmless") {
						sc.Warn(r.note)
					} else {
						sc.Note(r.note)
					}
				}
				if r.ok {
					cleaned = append(cleaned, r)
					sumKiB += r.kib
				}
			}

			sort.Slice(cleaned, func(i, j int) bool {
				if cleaned[i].kib != cleaned[j].kib {
					return cleaned[i].kib > cleaned[j].kib
				}
				return cleaned[i].idx < cleaned[j].idx
			})

			var fullList, top []string
			for i, c := range cleaned {
				item := c.name
				if c.kib >= 1024 {
					item += " ~" + FormatKiB(c.kib)
				}
				fullList = append(fullList, item)
				if i < 3 {
					top = append(top, c.name)
				}
			}
			topStr := strings.Join(top, ", ")
			if len(cleaned) > 3 {
				topStr += fmt.Sprintf(" +%d more", len(cleaned)-3)
			}
			if topStr == "" {
				topStr = "nothing"
			}

			sc.AddDetail("Cleaned: " + fallbackStr(strings.Join(fullList, ", "), "nothing"))

			// Use the larger of APFS free-space delta or summed reclaimed space so VM-reclaimed
			// Docker space never contradicts "(nothing measurable to free)" (fixes v3.1 quirk!).
			apfsDelta := max64(0, diskAfter-diskBefore)
			freedKiB := max64(apfsDelta, sumKiB)
			if freedKiB >= 1024 {
				freedStr := "~" + FormatKiB(freedKiB)
				sc.OK(fmt.Sprintf("Cleaned %s: freed %s", strings.Join(fullList, ", "), freedStr))
				sc.AddHealth("freed", freedStr)
				sc.SetHeadline(fmt.Sprintf("freed %s · %s", freedStr, topStr))
			} else {
				sc.OK(fmt.Sprintf("Cleaned %s (nothing measurable to free)", fallbackStr(strings.Join(fullList, ", "), "nothing")))
				sc.SetHeadline("nothing measurable to free · " + topStr)
			}
		},
	}
}

func pruneOldBackups(dir string, keep int) int64 {
	if keep < 1 {
		keep = 3
	}
	if rootInfo, err := os.Lstat(dir); err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type fileAge struct {
		path string
		mod  time.Time
		size int64
	}
	var macupBaks []fileAge
	var freedBytes int64
	cutoff := time.Now().Add(-60 * 24 * time.Hour)

	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, name)
		if strings.HasPrefix(name, "macup.bak-") {
			macupBaks = append(macupBaks, fileAge{path: full, mod: info.ModTime(), size: info.Size()})
		} else if (strings.HasPrefix(name, "zshrc.bak-") || strings.HasPrefix(name, "zprofile.bak-") || strings.HasPrefix(name, "docker-inuse-")) && info.ModTime().Before(cutoff) {
			if os.Remove(full) == nil {
				freedBytes += info.Size()
			}
		}
	}
	sort.Slice(macupBaks, func(i, j int) bool { return macupBaks[i].mod.After(macupBaks[j].mod) })
	for i := keep; i < len(macupBaks); i++ {
		if os.Remove(macupBaks[i].path) == nil {
			freedBytes += macupBaks[i].size
		}
	}
	return freedBytes / 1024
}

func dirSizeKiB(root string) int64 {
	if root == "" {
		return 0
	}
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total / 1024
}

func pruneAgedSubdirs(root string, cutoff time.Time, inUse func(name string) bool) (freedKiB int64, removed int) {
	if rootInfo, err := os.Lstat(root); err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return 0, 0
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) || (inUse != nil && inUse(e.Name())) {
			continue
		}
		full := filepath.Join(root, e.Name())
		var sz int64
		if e.IsDir() {
			sz = dirSizeKiB(full)
		} else {
			sz = info.Size() / 1024
		}
		if os.RemoveAll(full) == nil {
			freedKiB += sz
			removed++
		}
	}
	return freedKiB, removed
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func findPNPMStoreDir(home string) string {
	var dirs []string
	if sd := strings.TrimSpace(os.Getenv("PNPM_STORE_DIR")); sd != "" && filepath.IsAbs(sd) {
		dirs = append(dirs, filepath.Clean(sd))
	}
	if ph := strings.TrimSpace(os.Getenv("PNPM_HOME")); ph != "" && filepath.IsAbs(ph) {
		dirs = append(dirs, filepath.Join(filepath.Clean(ph), "store"))
	}
	if home != "" && filepath.IsAbs(home) {
		dirs = append(dirs,
			filepath.Join(home, "Library", "pnpm", "store"),
			filepath.Join(home, ".local", "share", "pnpm", "store"),
			filepath.Join(home, ".pnpm-store"),
		)
	}
	for _, d := range dirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	return ""
}

package state

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PackageDiff represents the coalesced version progression of a single package across one or more runs.
type PackageDiff struct {
	Group   string `json:"group"`
	Name    string `json:"name"`
	Old     string `json:"old,omitempty"`
	New     string `json:"new,omitempty"`
	Display string `json:"display"`
	Runs    int    `json:"runs"`
}

// RunDiff summarizes every coalesced change and metric delta across a window of runs.
type RunDiff struct {
	FromRun       int                      `json:"from_run"` // newest run index (1-based)
	ToRun         int                      `json:"to_run"`   // oldest run index (1-based)
	FromTime      time.Time                `json:"from_time"`
	ToTime        time.Time                `json:"to_time"`
	RunCount      int                      `json:"run_count"`
	TotalUpdates  int                      `json:"total_updates"`
	UniqueItems   int                      `json:"unique_items"`
	NetDiskKiB    int64                    `json:"net_disk_kib"`
	TotalWarnings int                      `json:"total_warnings"`
	TotalFailures int                      `json:"total_failures"`
	Groups        []string                 `json:"groups"`
	ByGroup       map[string][]PackageDiff `json:"by_group"`
}

// ComputeRunDiff coalesces changes across runs ordered newest-first (as returned by LoadRecentRuns).
// fromIdx and toIdx are 1-based inclusive run numbers (e.g. fromIdx=1, toIdx=4).
func ComputeRunDiff(runsNewestFirst []*RunRecord, fromIdx, toIdx int) RunDiff {
	d := RunDiff{
		FromRun: fromIdx,
		ToRun:   toIdx,
		Groups:  []string{}, // [] rather than null in --json
		ByGroup: make(map[string][]PackageDiff),
	}
	if len(runsNewestFirst) == 0 {
		return d
	}
	if fromIdx < 1 {
		fromIdx = 1
	}
	if toIdx < 1 {
		toIdx = 1
	}
	if toIdx < fromIdx {
		fromIdx, toIdx = toIdx, fromIdx
	}
	if fromIdx > len(runsNewestFirst) {
		return d
	}
	if toIdx > len(runsNewestFirst) {
		toIdx = len(runsNewestFirst)
	}
	d.FromRun = fromIdx
	d.ToRun = toIdx

	window := runsNewestFirst[fromIdx-1 : toIdx]
	d.RunCount = len(window)
	d.ToTime = window[0].Start
	d.FromTime = window[len(window)-1].Start

	// Walk chronologically (oldest -> newest) so Old comes from the earliest update and New from the latest!
	type key struct {
		group string
		name  string
	}
	byKey := make(map[key]*PackageDiff)
	groupOrder := []string{}
	groupSeen := make(map[string]bool)
	keyOrder := make(map[string][]key)

	for i := len(window) - 1; i >= 0; i-- {
		rec := window[i]
		if rec.DryRun {
			continue
		}
		if rec.DiskBeforeKiB > 0 && rec.DiskAfterKiB > 0 {
			d.NetDiskKiB += rec.DiskAfterKiB - rec.DiskBeforeKiB
		}
		d.TotalWarnings += len(rec.Warnings)
		d.TotalFailures += len(rec.Failures)

		for _, st := range rec.Steps {
			for _, ch := range st.Changes {
				if ch.RolledBack {
					continue
				}
				d.TotalUpdates++
				grp := ch.Group
				if grp == "" {
					grp = st.ShortName
				}
				if !groupSeen[grp] {
					groupSeen[grp] = true
					groupOrder = append(groupOrder, grp)
				}
				name, oldV, newV := parseChangeTriple(ch)
				k := key{group: grp, name: strings.ToLower(name)}
				if existing, ok := byKey[k]; ok {
					if newV != "" {
						existing.New = newV
					}
					existing.Runs++
					if existing.Old != "" && existing.New != "" {
						if existing.Name != "" {
							existing.Display = fmt.Sprintf("%s %s -> %s", existing.Name, existing.Old, existing.New)
						} else {
							existing.Display = fmt.Sprintf("%s -> %s", existing.Old, existing.New)
						}
					} else {
						existing.Display = ch.Display
					}
				} else {
					disp := ch.Display
					if oldV != "" && newV != "" {
						if name != "" {
							disp = fmt.Sprintf("%s %s -> %s", name, oldV, newV)
						} else {
							disp = fmt.Sprintf("%s -> %s", oldV, newV)
						}
					}
					byKey[k] = &PackageDiff{
						Group:   grp,
						Name:    name,
						Old:     oldV,
						New:     newV,
						Display: disp,
						Runs:    1,
					}
					keyOrder[grp] = append(keyOrder[grp], k)
				}
			}
		}
	}

	d.Groups = groupOrder
	for _, g := range groupOrder {
		items := make([]PackageDiff, 0, len(keyOrder[g]))
		for _, k := range keyOrder[g] {
			items = append(items, *byKey[k])
		}
		sort.SliceStable(items, func(i, j int) bool {
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
		d.ByGroup[g] = items
		d.UniqueItems += len(items)
	}
	return d
}

// ComputeRunDiffSince builds a RunDiff covering all runs whose Start >= now - dur.
func ComputeRunDiffSince(runsNewestFirst []*RunRecord, since time.Duration, now time.Time) RunDiff {
	cutoff := now.Add(-since)
	lastIdx := 0
	for i, rec := range runsNewestFirst {
		if !rec.Start.Before(cutoff) {
			lastIdx = i + 1
		}
	}
	if lastIdx == 0 {
		return RunDiff{Groups: []string{}, ByGroup: make(map[string][]PackageDiff)}
	}
	return ComputeRunDiff(runsNewestFirst, 1, lastIdx)
}

// ParseSinceDuration parses human durations like "7d", "2w", "24h", "30m".
func ParseSinceDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 || n > 100000 {
			return 0, fmt.Errorf("invalid day duration %q", raw)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	if strings.HasSuffix(s, "w") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "w"))
		if err != nil || n <= 0 || n > 14000 {
			return 0, fmt.Errorf("invalid week duration %q", raw)
		}
		return time.Duration(n) * 7 * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid duration %q (examples: 7d, 2w, 24h)", raw)
	}
	return d, nil
}

func parseChangeTriple(ch Change) (name, oldV, newV string) {
	if ch.Old != "" || ch.New != "" {
		return ch.Name, ch.Old, ch.New
	}
	disp := strings.TrimSpace(strings.ReplaceAll(ch.Display, "→", "->"))
	if left, right, ok := strings.Cut(disp, "->"); ok {
		left = strings.TrimSpace(left)
		rightFields := strings.Fields(strings.TrimSpace(right))
		if len(rightFields) > 0 {
			fields := strings.Fields(left)
			if len(fields) >= 2 {
				return strings.Join(fields[:len(fields)-1], " "), fields[len(fields)-1], rightFields[0]
			}
			if len(fields) == 1 {
				return "", fields[0], rightFields[0]
			}
		}
	}
	if ch.Name != "" {
		return ch.Name, ch.Old, ch.New
	}
	return disp, "", ""
}

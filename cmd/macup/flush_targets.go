package main

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// collectCachedTargetsFromStore lists the downloaded updates a batch apply may
// offer, with their versions and risks. Pinned, blocked and quarantined
// packages are dropped, and the user's rules apply as they do in the report.
func collectCachedTargetsFromStore(store *state.Store, brew *providers.BrewEnv) []ui.CachedUpgradeTarget {
	if store == nil {
		return nil
	}
	var cat *providers.Brew7Catalog
	byKey := make(map[string]ui.CachedUpgradeTarget)
	dropped := make(map[string]bool)
	add := func(kind, name, app string) {
		k := strings.ToLower(strings.TrimSpace(kind))
		if k != "formula" && k != "cask" {
			return
		}
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		if k == "cask" && app == "" && brew != nil {
			if cat == nil {
				cat = providers.LoadBrew7Catalog()
			}
			app = strings.TrimSuffix(providers.FirstCaskAppName(cat, brew, n), ".app")
		}
		key := state.RuleKey(k, n)
		cur, exists := byKey[key]
		if !exists {
			byKey[key] = ui.CachedUpgradeTarget{Kind: k, Name: n, AppName: app}
		} else if cur.AppName == "" && app != "" {
			cur.AppName = app
			byKey[key] = cur
		}
	}
	fill := func(kind, name, oldVer, newVer string) {
		key := state.RuleKey(kind, name)
		t, ok := byKey[key]
		if !ok {
			return
		}
		if oldVer != "" {
			t.OldVer = oldVer
		}
		if newVer != "" {
			t.NewVer = newVer
		}
		byKey[key] = t
	}

	plan, _ := store.LoadPlan()
	pending, _ := store.LoadPending()
	ds, _ := store.LoadDaemonState()
	if plan != nil {
		for rawKey, ok := range plan.Fetched {
			if kind, name, found := strings.Cut(rawKey, ":"); ok && found {
				if goneSince(pending, kind, name, plan.GeneratedAt) {
					dropped[state.RuleKey(kind, name)] = true
				}
				add(kind, name, "")
			}
		}
	}
	if ds != nil {
		for _, sc := range ds.StagedCasks {
			if goneSince(pending, "cask", sc.Token, sc.StagedAt) {
				dropped[state.RuleKey("cask", sc.Token)] = true
			}
			add("cask", sc.Token, automate.TrimAppSuffix(sc.AppName))
			fill("cask", sc.Token, sc.OldVer, sc.NewVer)
		}
	}

	// Versions come from the download plan, then from the newest scan.
	listed := make(map[string]bool)
	if plan != nil && len(plan.BrewOutdated) > 0 {
		if out, err := providers.ParseBrewOutdatedJSON(string(plan.BrewOutdated)); err == nil && out != nil {
			note := func(kind, name string, installed []string, current string, pinned bool) {
				key := state.RuleKey(kind, name)
				listed[key] = true
				if pinned {
					dropped[key] = true
				}
				old := ""
				if len(installed) > 0 {
					old = installed[len(installed)-1]
				}
				fill(kind, name, old, current)
			}
			for _, f := range out.Formulae {
				note("formula", f.Name, f.InstalledVersions, f.CurrentVersion, f.Pinned)
			}
			for _, c := range out.Casks {
				note("cask", c.Name, c.InstalledVersions, c.CurrentVersion, c.Pinned)
			}
		}
	}
	if pending != nil {
		for _, e := range pending.Entries {
			key := state.RuleKey(e.Kind, e.Name)
			t, ok := byKey[key]
			if !ok {
				continue
			}
			listed[key] = true
			if e.Pinned || e.AdvisoryOnly || !e.Installable {
				dropped[key] = true
			}
			t.Running, t.NeedsSudo, t.Dependents = e.Running, t.NeedsSudo || e.NeedsSudo, e.DependentsCount
			for _, tag := range e.RiskTags {
				t.Running = t.Running || tag == state.TagRunningApp
				t.NeedsSudo = t.NeedsSudo || tag == state.TagNeedsSudo
			}
			byKey[key] = t
			fill(e.Kind, e.Name, e.OldVer, e.Version)
		}
	}

	var cands []ui.CachedUpgradeTarget
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := byKey[k]
		// A download that no scan lists as outdated has already been applied.
		if dropped[k] || (len(listed) > 0 && !listed[k] && t.NewVer == "") {
			continue
		}
		if ds != nil && ds.IsQuarantined(k, t.NewVer) {
			continue
		}
		cands = append(cands, t)
	}
	rules, _ := store.LoadRules()
	return ui.ReviewTargets(cands, rules, time.Now())
}

// goneSince reports that a check made after a download no longer lists the
// package, so it was upgraded or removed in the meantime.
func goneSince(p *state.PendingStatus, kind, name string, downloaded time.Time) bool {
	if p == nil {
		return false
	}
	src := p.Sources[state.SourceHomebrew]
	if src.State != state.SourceOK || !src.CheckedAt.After(downloaded) {
		return false
	}
	key := state.RuleKey(kind, name)
	return !slices.ContainsFunc(p.Entries, func(e state.PendingEntry) bool {
		return state.RuleKey(e.Kind, e.Name) == key
	})
}

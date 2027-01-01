package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// The report is an explicit allowlist. Never embed host inventory, cached entries,
// raw errors, account names, installation paths, or a system-generated device ID.
type fleetReport struct {
	Incomplete    bool      `json:"incomplete"`
	Schema        int       `json:"schema_version"`
	Device        string    `json:"device"`
	CheckedAt     time.Time `json:"checked_at"`
	Mode          string    `json:"mode"`
	ChecksEnabled bool      `json:"security_checks_enabled"`
	// CheckIncomplete is left out of a healthy report, so older collectors
	// still accept it and reject one they would misread.
	CheckIncomplete  bool     `json:"security_check_incomplete,omitempty"`
	Pending          int      `json:"pending"`
	Snoozed          int      `json:"snoozed"`
	SecurityFindings int      `json:"security_findings"`
	Review           []string `json:"review"`
}

var fleetAlias = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,47}$`)

func (r *fleetReport) evaluate(policy config.TeamPolicy, now time.Time) {
	// Always recalculate at the collection time, with the collector's policy.
	r.Review = []string{}
	if reason := policy.CheckAgeReason(r.CheckedAt, now); reason != "" {
		r.Review = append(r.Review, reason)
	}
	if r.Incomplete {
		r.Review = append(r.Review, "partial check")
	}
	if !r.ChecksEnabled {
		r.Review = append(r.Review, "security checks disabled or unconfirmed")
	}
	if r.CheckIncomplete {
		r.Review = append(r.Review, "security check did not complete")
	}
	if r.SecurityFindings > policy.MaxSecurityFindings {
		r.Review = append(r.Review, "security threshold exceeded")
	}
	if policy.CheckMode(r.Mode) != nil {
		r.Review = append(r.Review, "smart-apply restricted")
	}
}

func localFleetReport(alias string, cfg *config.Config, p *state.PendingStatus, proj *triage.Projection) fleetReport {
	return fleetReport{
		Incomplete:       proj.Incomplete,
		Schema:           1,
		Device:           alias,
		CheckedAt:        p.CheckedAt.UTC(),
		Mode:             cfg.Team.EffectiveMode(cfg.Schedule.Mode),
		ChecksEnabled:    p.SecurityChecksEnabled && cfg.SecurityChecksEnabled(),
		CheckIncomplete:  proj.SecurityUnverified(),
		Pending:          len(proj.Actionable()),
		Snoozed:          len(proj.Snoozed()),
		SecurityFindings: proj.FleetSecurityFindings(),
	}
}

// Reject duplicate and missing keys before a count can be replaced or defaulted
// to zero. The result names the offending field, or is "" when the report is good.
func decodeFleetReport(raw []byte, r *fleetReport) string {
	fields := map[string]any{
		"schema_version": &r.Schema, "incomplete": &r.Incomplete,
		"device": &r.Device, "checked_at": &r.CheckedAt, "mode": &r.Mode,
		"security_checks_enabled": &r.ChecksEnabled, "pending": &r.Pending,
		"snoozed": &r.Snoozed, "security_findings": &r.SecurityFindings, "review": &r.Review,
		"security_check_incomplete": &r.CheckIncomplete,
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return "not a report object"
	}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil {
			return "unknown or repeated field" + fleetFieldName(name)
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || string(value) == "null" || json.Unmarshal(value, fields[name]) != nil {
			return "invalid field" + fleetFieldName(name)
		}
		delete(fields, name)
	}
	if last, err := dec.Token(); err != nil || last != json.Delim('}') {
		return "not a report object"
	}
	delete(fields, "security_check_incomplete") // optional
	if len(fields) > 0 {
		return "missing field" + fleetFieldName(slices.Sorted(maps.Keys(fields))[0])
	}
	return ""
}

var fleetField = regexp.MustCompile(`^[a-z_]{1,32}$`)

// fleetFieldName quotes a key from a report only when it is safe to print.
func fleetFieldName(name string) string {
	if !fleetField.MatchString(name) {
		return ""
	}
	return fmt.Sprintf(" %q", name)
}

func invalidFleetField(r *fleetReport) string {
	count := func(n int) bool { return n < 0 || n > 1000000 }
	for _, f := range []struct {
		name string
		bad  bool
	}{
		{"schema_version", r.Schema != 1},
		{"device", !fleetAlias.MatchString(r.Device)},
		{"mode", r.Mode != config.NormalizeScheduleMode(r.Mode)},
		{"pending", count(r.Pending)},
		{"snoozed", count(r.Snoozed)},
		{"security_findings", count(r.SecurityFindings)},
	} {
		if f.bad {
			return "invalid field" + fleetFieldName(f.name)
		}
	}
	return ""
}

// Accept concatenated JSON documents (including pretty-printed reports), not
// filenames. Valid reports are returned even when others are rejected; the
// error names every rejected one.
func readFleetReports(in io.Reader) ([]fleetReport, error) {
	const maxBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(in, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, fmt.Errorf("cannot read reports or input exceeds 8 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	seen := make(map[string]bool)
	var reports []fleetReport
	var rejected []error
	for n := 1; ; n++ {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil || n > 10000 {
			rejected = append(rejected, fmt.Errorf("report %d: malformed or oversized fleet input; nothing after it was read", n))
			break
		}
		var r fleetReport
		reason := "oversized report"
		if len(raw) <= 4096 {
			reason = decodeFleetReport(raw, &r)
		}
		if reason == "" {
			reason = invalidFleetField(&r)
		}
		key := strings.ToLower(r.Device)
		if reason == "" && seen[key] {
			reason = "duplicate device alias"
		}
		if reason != "" {
			label := fmt.Sprintf("report %d", n)
			if fleetAlias.MatchString(r.Device) {
				label += " (" + r.Device + ")"
			}
			rejected = append(rejected, fmt.Errorf("%s: %s", label, reason))
			continue
		}
		seen[key] = true
		reports = append(reports, r)
	}
	if len(reports) == 0 && len(rejected) == 0 {
		return nil, fmt.Errorf("provide at least one fleet report on stdin")
	}
	sort.Slice(reports, func(i, j int) bool { return reports[i].Device < reports[j].Device })
	return reports, errors.Join(rejected...)
}

func cmdFleet(cfg *config.Config, store *state.Store, fl cliFlags, in io.Reader) int {
	now := time.Now()
	args := fl.subArgs
	var reports []fleetReport
	summary := len(args) == 1 && args[0] == "summary"
	var rejected []string
	switch {
	case summary:
		if in == nil {
			fmt.Fprintln(os.Stderr, "macup fleet: provide reports on stdin")
			return 1
		}
		var err error
		reports, err = readFleetReports(in)
		if err != nil {
			for _, line := range strings.Split(err.Error(), "\n") {
				fmt.Fprintln(os.Stderr, "macup fleet:", line)
				rejected = append(rejected, line)
			}
			if len(reports) == 0 {
				return 1
			}
		}
		// A producer on the other end of a pipe may have started after us.
		now = time.Now()
	case len(args) == 2 && args[0] == "report" && fleetAlias.MatchString(args[1]):
		p, proj, err := cachedFindings(store, now)
		if err != nil {
			fmt.Fprintln(os.Stderr, "macup fleet:", err)
			return 1
		}
		reports = []fleetReport{localFleetReport(args[1], cfg, p, proj)}
	default:
		fmt.Fprintln(os.Stderr, "Usage: macup fleet report <alias> | macup fleet summary [--json] [--exit-code]")
		return 2
	}
	review, pending, security := 0, 0, 0
	for i := range reports {
		r := &reports[i]
		r.evaluate(cfg.Team, now)
		if len(r.Review) > 0 {
			review++
		}
		pending += r.Pending
		security += r.SecurityFindings
		if !fl.jsonOut {
			note := "within policy"
			if len(r.Review) > 0 {
				note = strings.Join(r.Review, ", ")
			}
			checked := "never"
			if !r.CheckedAt.IsZero() {
				checked = r.CheckedAt.UTC().Format(time.RFC3339)
			}
			fmt.Printf("%s | %s | %s | %d pending | %d snoozed | Security findings: %d | %s\n", r.Device, r.Mode, checked, r.Pending, r.Snoozed, r.SecurityFindings, note)
		}
	}
	if fl.jsonOut {
		var result any = reports[0]
		if summary {
			result = map[string]any{
				"schema_version": 1, "devices": len(reports), "review_count": review,
				"pending": pending, "security_findings": security,
				"policy": cfg.Team, "reports": reports, "rejected": rejected,
			}
		}
		if code := printJSON(result); code != 0 {
			return code
		}
	} else if summary {
		fmt.Printf("Devices: %d | Needs review: %d | Pending: %d | Security findings: %d\n", len(reports), review, pending, security)
		if len(rejected) > 0 {
			fmt.Printf("Rejected: %d report(s); the totals above leave them out\n", len(rejected))
		}
	}
	// A partial collection must not pass as a complete one.
	if len(rejected) > 0 {
		return 1
	}
	if fl.exitCode && review > 0 {
		return 10
	}
	return 0
}

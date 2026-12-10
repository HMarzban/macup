package providers

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const (
	defaultSOFAFeedURL  = "https://sofafeed.macadmins.io/v2/macos_data_feed.json"
	sofaFreshTTL        = 4 * time.Hour
	sofaStaleFallback   = 7 * 24 * time.Hour
	sofaHTTPTimeout     = 6 * time.Second
	sofaMaxWireBytes    = 1 * 1024 * 1024
	sofaMaxDecodedBytes = 4 * 1024 * 1024
)

type sofaV2Feed struct {
	SchemaVersion string          `json:"SchemaVersion"`
	UpdateHash    string          `json:"UpdateHash"`
	OSVersions    []sofaOSVersion `json:"OSVersions"`
}

type sofaOSVersion struct {
	OSVersion        string                `json:"OSVersion"`
	Latest           sofaRelease           `json:"Latest"`
	SecurityReleases []sofaSecurityRelease `json:"SecurityReleases"`
}

type sofaRelease struct {
	ProductVersion string        `json:"ProductVersion"`
	Build          string        `json:"Build"`
	ReleaseDate    string        `json:"ReleaseDate"`
	SecurityInfo   string        `json:"SecurityInfo"`
	Advisory       *sofaAdvisory `json:"Advisory,omitempty"`
}

type sofaSecurityRelease struct {
	ProductVersion        string         `json:"ProductVersion"`
	Build                 string         `json:"Build"`
	ReleaseDate           string         `json:"ReleaseDate"`
	SecurityInfo          string         `json:"SecurityInfo"`
	Advisory              *sofaAdvisory  `json:"Advisory,omitempty"`
	CVEs                  map[string]any `json:"CVEs"`
	ActivelyExploitedCVEs []string       `json:"ActivelyExploitedCVEs"`
	UniqueCVEsCount       int            `json:"UniqueCVEsCount"`
}

type sofaAdvisory struct {
	ID       string `json:"ID"`
	URL      string `json:"URL"`
	Severity string `json:"Severity"`
}

func currentMacOSFullVersion() string {
	m, ok := plist.ParseFile("/System/Library/CoreServices/SystemVersion.plist", "ProductVersion", "ProductVersionExtra")
	if !ok {
		return ""
	}
	ver := strings.TrimSpace(plist.String(m, "ProductVersion"))
	if ver == "" {
		return ""
	}
	extra := strings.TrimSpace(plist.String(m, "ProductVersionExtra"))
	if extra != "" && !strings.Contains(ver, "(") {
		return ver + " " + extra
	}
	return ver
}

func parseMacOSVersion(raw string) (nums []int, rsr string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, "", false
	}
	if i := strings.IndexByte(s, '('); i >= 0 {
		if j := strings.IndexByte(s[i+1:], ')'); j > 0 {
			rsr = strings.ToLower(strings.TrimSpace(s[i+1 : i+1+j]))
		}
		s = strings.TrimSpace(s[:i])
	}
	if sp := strings.IndexAny(s, " \t"); sp > 0 {
		s = s[:sp]
	}
	parts := strings.Split(s, ".")
	nums = make([]int, 0, max(len(parts), 2))
	for _, p := range parts {
		if p == "" {
			return nil, "", false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, "", false
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return nil, "", false
	}
	return nums, rsr, true
}

// compareMacOSVersion compares macOS versions including single-segment strings ("26" == "26.0")
// and Rapid Security Response suffixes ("26.2 (a)" > "26.2", "26.2 (b)" > "26.2 (a)").
func compareMacOSVersion(a, b string) (int, bool) {
	na, ra, oka := parseMacOSVersion(a)
	nb, rb, okb := parseMacOSVersion(b)
	if !oka || !okb {
		return 0, false
	}
	n := max(len(na), len(nb))
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(na) {
			va = na[i]
		}
		if i < len(nb) {
			vb = nb[i]
		}
		if va != vb {
			if va < vb {
				return -1, true
			}
			return 1, true
		}
	}
	if ra == rb {
		return 0, true
	}
	if ra == "" {
		return -1, true
	}
	if rb == "" {
		return 1, true
	}
	if ra < rb {
		return -1, true
	}
	return 1, true
}

func validateAppleSupportURL(raw string) string {
	safe, ok := state.ValidatePublicHTTPSURL(raw)
	if !ok {
		return ""
	}
	u, err := url.Parse(safe)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "support.apple.com") {
		return ""
	}
	if p := u.Port(); p != "" && p != "443" {
		return ""
	}
	return safe
}

func resolveStateDir(store *state.Store, cfg *config.Config) string {
	if store != nil && strings.TrimSpace(store.StateDir) != "" {
		return store.StateDir
	}
	if cfg != nil && strings.TrimSpace(cfg.StateDir) != "" {
		return cfg.StateDir
	}
	return ""
}

// FetchMacOSSecurityAdvisory fetches (or reuses from the single-file 4h ETag cache) Apple's
// SOFA v2 feed and matches unpatched CVEs/KEVs against currentMacOS. Never fails a run.
func FetchMacOSSecurityAdvisory(
	ctx context.Context,
	feeds *runner.FeedClient,
	currentMacOS string,
	offline bool,
) *state.MacOSSecurityAdvisory {
	return fetchMacOSSecurityAdvisoryFromURL(ctx, feeds, defaultSOFAFeedURL, currentMacOS, offline)
}

func fetchMacOSSecurityAdvisoryFromURL(
	ctx context.Context,
	feeds *runner.FeedClient,
	feedURL, currentMacOS string,
	offline bool,
) *state.MacOSSecurityAdvisory {
	if strings.TrimSpace(currentMacOS) == "" {
		currentMacOS = currentMacOSFullVersion()
	}
	if currentMacOS == "" {
		return nil
	}
	if feeds == nil {
		feeds = runner.NewFeedClient(runner.FeedClientOptions{
			ReadOnly:  true,
			UserAgent: "macup/" + config.Version,
			Timeout:   sofaHTTPTimeout,
		})
		defer feeds.CloseIdleConnections()
	}

	res, err := feeds.FetchCached(ctx, runner.CachedFetchRequest{
		URL:             feedURL,
		RelCachePath:    "cache/sofa-v2.json",
		Accept:          "application/json",
		FreshTTL:        sofaFreshTTL,
		StaleTTL:        sofaStaleFallback,
		Offline:         offline,
		MaxWireBytes:    sofaMaxWireBytes,
		MaxDecodedBytes: sofaMaxDecodedBytes,
		Validate: func(body []byte) bool {
			var feed sofaV2Feed
			return json.Unmarshal(body, &feed) == nil && len(feed.OSVersions) > 0
		},
	})
	if err != nil || len(res.Body) == 0 {
		return nil
	}
	return decodeAndMatchSOFA(res.Body, currentMacOS)
}

func decodeAndMatchSOFA(raw []byte, currentMacOS string) *state.MacOSSecurityAdvisory {
	var feed sofaV2Feed
	if json.Unmarshal(raw, &feed) != nil {
		return nil
	}
	return MatchMacOSSecurityAdvisory(&feed, currentMacOS)
}

// MatchMacOSSecurityAdvisory matches currentMacOS against its SOFA v2 major train and
// aggregates deduplicated CVEs and actively exploited CVEs across all unpatched releases.
func MatchMacOSSecurityAdvisory(feed *sofaV2Feed, currentMacOS string) *state.MacOSSecurityAdvisory {
	if feed == nil {
		return nil
	}
	curNums, _, ok := parseMacOSVersion(currentMacOS)
	if !ok || len(curNums) == 0 {
		return nil
	}
	curMajor := curNums[0]

	var train *sofaOSVersion
	for i := range feed.OSVersions {
		ov := &feed.OSVersions[i]
		probe := ov.Latest.ProductVersion
		if probe == "" && len(ov.SecurityReleases) > 0 {
			probe = ov.SecurityReleases[0].ProductVersion
		}
		if nums, _, ok := parseMacOSVersion(probe); ok && len(nums) > 0 && nums[0] == curMajor {
			train = ov
			break
		}
	}
	if train == nil || train.Latest.ProductVersion == "" {
		return nil
	}
	if cmp, ok := compareMacOSVersion(train.Latest.ProductVersion, currentMacOS); !ok || cmp <= 0 {
		return nil
	}

	cveSet := make(map[string]struct{})
	kevSet := make(map[string]struct{})
	fallbackCVECount := 0
	var newestRel *sofaSecurityRelease

	for i := range train.SecurityReleases {
		rel := &train.SecurityReleases[i]
		cmp, ok := compareMacOSVersion(rel.ProductVersion, currentMacOS)
		if !ok || cmp <= 0 {
			continue
		}
		if newestRel == nil {
			newestRel = rel
		} else if c2, ok2 := compareMacOSVersion(rel.ProductVersion, newestRel.ProductVersion); ok2 && c2 > 0 {
			newestRel = rel
		}
		if len(rel.CVEs) > 0 {
			for k := range rel.CVEs {
				k = strings.TrimSpace(k)
				if k != "" {
					cveSet[k] = struct{}{}
				}
			}
		} else if rel.UniqueCVEsCount > 0 {
			fallbackCVECount += rel.UniqueCVEsCount
		}
		for _, kev := range rel.ActivelyExploitedCVEs {
			kev = strings.TrimSpace(kev)
			if reCVEStrict.MatchString(kev) {
				kevSet[kev] = struct{}{}
			}
		}
	}

	uniqueCVEs := len(cveSet)
	if uniqueCVEs == 0 {
		uniqueCVEs = fallbackCVECount
	}
	kevs := make([]string, 0, len(kevSet))
	for k := range kevSet {
		kevs = append(kevs, k)
	}
	sort.Strings(kevs)
	if len(kevs) > 100 {
		kevs = kevs[:100]
	}

	var advURL string
	tryURLs := []string{}
	if newestRel != nil {
		if newestRel.Advisory != nil {
			tryURLs = append(tryURLs, newestRel.Advisory.URL)
		}
		tryURLs = append(tryURLs, newestRel.SecurityInfo)
	}
	if train.Latest.Advisory != nil {
		tryURLs = append(tryURLs, train.Latest.Advisory.URL)
	}
	tryURLs = append(tryURLs, train.Latest.SecurityInfo)
	for _, cand := range tryURLs {
		if safe := validateAppleSupportURL(cand); safe != "" {
			advURL = safe
			break
		}
	}

	if uniqueCVEs == 0 && len(kevs) == 0 {
		return nil
	}
	return &state.MacOSSecurityAdvisory{
		CurrentVersion:        currentMacOS,
		LatestVersion:         state.SanitizeSingleLine(train.Latest.ProductVersion),
		LatestBuild:           state.SanitizeSingleLine(train.Latest.Build),
		ReleaseDate:           state.SanitizeSingleLine(train.Latest.ReleaseDate),
		UniqueCVECount:        uniqueCVEs,
		ActivelyExploitedCVEs: kevs,
		AdvisoryURL:           advURL,
	}
}

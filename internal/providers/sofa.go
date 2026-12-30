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
	sofaMaxWireBytes    = 2 * 1024 * 1024
	sofaMaxDecodedBytes = 4 * 1024 * 1024
	// Apple patches its supported releases every few weeks; a train this far
	// behind the newest one in the feed has stopped receiving fixes.
	sofaSupportGap = 180 * 24 * time.Hour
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

// checkMacOSSecurityAdvisory separates "no unpatched advisories" from an
// unavailable or incomplete check. Stale results still surface known issues.
func checkMacOSSecurityAdvisory(
	ctx context.Context,
	feeds *runner.FeedClient,
	currentMacOS string,
	offline bool,
) (adv *state.MacOSSecurityAdvisory, unavailable, unsupported bool) {
	if strings.TrimSpace(currentMacOS) == "" {
		currentMacOS = currentMacOSFullVersion()
	}
	curNums, _, ok := parseMacOSVersion(currentMacOS)
	if !ok {
		return nil, true, false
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
		URL:             defaultSOFAFeedURL,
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
	if err != nil {
		return nil, true, false
	}
	var feed sofaV2Feed
	if json.Unmarshal(res.Body, &feed) != nil {
		return nil, true, false
	}
	var train *sofaOSVersion
	for i := range feed.OSVersions {
		candidate := &feed.OSVersions[i]
		nums, _, ok := parseMacOSVersion(candidate.Latest.ProductVersion)
		if ok && nums[0] == curNums[0] && len(candidate.SecurityReleases) > 0 {
			train = candidate
			break
		}
	}
	newest, oldestMajor := sofaFeedRange(&feed)
	if train == nil {
		// Below every train in a full feed means Apple dropped it long ago.
		if len(feed.OSVersions) >= 3 && curNums[0] < oldestMajor {
			return nil, res.Stale, true
		}
		return nil, true, false
	}
	released, err := time.Parse(time.RFC3339, train.Latest.ReleaseDate)
	unsupported = err == nil && newest.Sub(released) > sofaSupportGap
	adv, incomplete := matchSOFATrain(train, currentMacOS)
	return adv, res.Stale || incomplete, unsupported
}

// sofaFeedRange returns the newest release date in the feed and its oldest major.
func sofaFeedRange(feed *sofaV2Feed) (newest time.Time, oldestMajor int) {
	for _, v := range feed.OSVersions {
		if t, err := time.Parse(time.RFC3339, v.Latest.ReleaseDate); err == nil && t.After(newest) {
			newest = t
		}
		if nums, _, ok := parseMacOSVersion(v.Latest.ProductVersion); ok && (oldestMajor == 0 || nums[0] < oldestMajor) {
			oldestMajor = nums[0]
		}
	}
	return newest, oldestMajor
}

// matchSOFATrain deduplicates CVEs and actively exploited CVEs across unpatched releases.
func matchSOFATrain(train *sofaOSVersion, currentMacOS string) (*state.MacOSSecurityAdvisory, bool) {
	if cmp, ok := compareMacOSVersion(train.Latest.ProductVersion, currentMacOS); !ok || cmp <= 0 {
		return nil, !ok
	}
	incomplete := false
	cveSet := make(map[string]struct{})
	kevSet := make(map[string]struct{})
	fallbackCVECount := 0
	var newestRel *sofaSecurityRelease

	for i := range train.SecurityReleases {
		rel := &train.SecurityReleases[i]
		cmp, ok := compareMacOSVersion(rel.ProductVersion, currentMacOS)
		if !ok {
			incomplete = true
			continue
		}
		if cmp <= 0 {
			continue
		}
		// A row beyond this train's advertised update cannot describe a
		// fix supplied by that update, even if the feed grouped them together.
		if upper, ok := compareMacOSVersion(rel.ProductVersion, train.Latest.ProductVersion); !ok || upper > 0 {
			incomplete = true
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
				if reCVEStrict.MatchString(k) {
					cveSet[k] = struct{}{}
				} else {
					incomplete = true
				}
			}
		} else if rel.UniqueCVEsCount > 0 {
			fallbackCVECount += rel.UniqueCVEsCount
		}
		for _, kev := range rel.ActivelyExploitedCVEs {
			kev = strings.TrimSpace(kev)
			if reCVEStrict.MatchString(kev) {
				kevSet[kev] = struct{}{}
				cveSet[kev] = struct{}{}
			} else {
				incomplete = true
			}
		}
	}

	uniqueCVEs := max(len(cveSet), fallbackCVECount)
	kevs := make([]string, 0, len(kevSet))
	for k := range kevSet {
		kevs = append(kevs, k)
	}
	sort.Strings(kevs)
	if len(kevs) > 100 {
		kevs = kevs[:100]
		incomplete = true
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

	if uniqueCVEs == 0 {
		return nil, incomplete
	}
	return &state.MacOSSecurityAdvisory{
		CurrentVersion:        currentMacOS,
		LatestVersion:         state.SanitizeSingleLine(train.Latest.ProductVersion),
		LatestBuild:           state.SanitizeSingleLine(train.Latest.Build),
		ReleaseDate:           state.NormalizeISODate(state.SanitizeSingleLine(train.Latest.ReleaseDate)),
		UniqueCVECount:        uniqueCVEs,
		ActivelyExploitedCVEs: kevs,
		AdvisoryURL:           advURL,
	}, incomplete
}

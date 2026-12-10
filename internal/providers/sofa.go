package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/state"
)

const (
	sofaFreshTTL        = 4 * time.Hour
	sofaStaleFallback   = 7 * 24 * time.Hour
	sofaHTTPTimeout     = 6 * time.Second
	sofaMaxWireBytes    = 1 * 1024 * 1024
	sofaMaxDecodedBytes = 4 * 1024 * 1024
)

var (
	sofaFeedURL       = "https://sofafeed.macadmins.io/v2/macos_data_feed.json"
	sofaNowFunc       = time.Now
	sofaClientFactory = func() *http.Client { return newSafeExternalHTTPClient(sofaHTTPTimeout, true) }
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

type sofaCacheEnvelope struct {
	SchemaVersion int             `json:"schema_version"`
	ETag          string          `json:"etag,omitempty"`
	CheckedAt     time.Time       `json:"checked_at"`
	FetchedAt     time.Time       `json:"fetched_at"`
	Feed          json.RawMessage `json:"feed"`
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

func readSafeCacheFile(stateDir, relPath string, maxBytes int64) ([]byte, bool) {
	if stateDir == "" {
		return nil, false
	}
	baseReal, err := filepath.EvalSymlinks(stateDir)
	if err != nil {
		return nil, false
	}
	full := filepath.Join(stateDir, relPath)
	parent := filepath.Dir(full)
	if pst, err := os.Lstat(parent); err != nil || pst.Mode()&os.ModeSymlink != 0 || !pst.IsDir() {
		return nil, false
	}
	parentReal, err := filepath.EvalSymlinks(parent)
	if err != nil || (parentReal != baseReal && !strings.HasPrefix(parentReal, baseReal+string(filepath.Separator))) {
		return nil, false
	}
	f, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > maxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

func writeSafeCacheFile(stateDir, relPath string, data []byte) {
	if stateDir == "" {
		return
	}
	cacheDir := filepath.Dir(filepath.Join(stateDir, relPath))
	if st, err := os.Lstat(cacheDir); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return
		}
	} else if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return
	}
	_ = state.WriteAtomic(filepath.Join(stateDir, relPath), data, 0o600)
}

// FetchMacOSSecurityAdvisory fetches (or reuses from the single-file 4h ETag cache) Apple's
// SOFA v2 feed and matches unpatched CVEs/KEVs against currentMacOS. Never fails a run.
func FetchMacOSSecurityAdvisory(
	ctx context.Context,
	stateDir, currentMacOS string,
	readOnly, offline bool,
) *state.MacOSSecurityAdvisory {
	if strings.TrimSpace(currentMacOS) == "" {
		currentMacOS = currentMacOSFullVersion()
	}
	if currentMacOS == "" {
		return nil
	}
	now := sofaNowFunc()
	const relPath = "cache/sofa-v2.json"

	var env sofaCacheEnvelope
	hasCache := false
	if raw, ok := readSafeCacheFile(stateDir, relPath, sofaMaxDecodedBytes+64*1024); ok {
		if json.Unmarshal(raw, &env) == nil && env.SchemaVersion == 1 && len(env.Feed) > 0 {
			hasCache = true
		}
	}

	if hasCache && now.Sub(env.CheckedAt) < sofaFreshTTL {
		return decodeAndMatchSOFA(env.Feed, currentMacOS)
	}

	if !offline && ctx.Err() == nil {
		client := sofaClientFactory()
		defer client.CloseIdleConnections()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, sofaFeedURL, nil)
		if err == nil {
			req.Header.Set("User-Agent", "macup/"+config.Version)
			req.Header.Set("Accept-Encoding", "gzip")
			if hasCache && env.ETag != "" {
				req.Header.Set("If-None-Match", env.ETag)
			}
			resp, err := client.Do(req)
			if err == nil {
				defer resp.Body.Close()
				switch resp.StatusCode {
				case http.StatusNotModified:
					if hasCache {
						env.CheckedAt = now
						if !readOnly {
							if out, mErr := json.Marshal(&env); mErr == nil {
								writeSafeCacheFile(stateDir, relPath, out)
							}
						}
						return decodeAndMatchSOFA(env.Feed, currentMacOS)
					}
				case http.StatusOK:
					body, _, rErr := readBoundedHTTPBody(resp, sofaMaxWireBytes, sofaMaxDecodedBytes, false)
					if rErr == nil {
						var feed sofaV2Feed
						if json.Unmarshal(body, &feed) == nil && len(feed.OSVersions) > 0 {
							if !readOnly {
								newEnv := sofaCacheEnvelope{
									SchemaVersion: 1,
									ETag:          strings.TrimSpace(resp.Header.Get("ETag")),
									CheckedAt:     now,
									FetchedAt:     now,
									Feed:          json.RawMessage(body),
								}
								if out, mErr := json.Marshal(&newEnv); mErr == nil {
									writeSafeCacheFile(stateDir, relPath, out)
								}
							}
							return MatchMacOSSecurityAdvisory(&feed, currentMacOS)
						}
					}
				}
			}
		}
	}

	if hasCache && now.Sub(env.FetchedAt) <= sofaStaleFallback {
		return decodeAndMatchSOFA(env.Feed, currentMacOS)
	}
	return nil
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

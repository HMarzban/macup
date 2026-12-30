package state

import "time"

// SourceState says what the last scan of one update source produced.
type SourceState string

const (
	SourceOK         SourceState = "ok"
	SourceFailed     SourceState = "failed"
	SourceNotChecked SourceState = "not_checked"
)

// Sources whose findings are cached between scans. Any other step uses its ID.
const (
	SourceHomebrew           = "homebrew"
	SourceHomebrewSecurity   = "homebrew-security"
	SourceApps               = "apps"
	SourceMacOS              = "macos"
	SourceMacOSSecurity      = "macos-security"
	SourceMAS                = "mas"
	SourceHomebrewDeprecated = "homebrew-deprecated"
)

// CoreSources carry the findings that decide how old the cached status is.
var CoreSources = []string{SourceHomebrew, SourceHomebrewSecurity, SourceApps, SourceMacOS, SourceMacOSSecurity}

// SourceStatus records whether a source's cached findings can be trusted.
// CheckedAt is the last successful scan, so it stays old while scans fail.
type SourceStatus struct {
	State     SourceState `json:"state"`
	CheckedAt time.Time   `json:"checked_at,omitzero"`
	Reason    string      `json:"reason,omitempty"`
	Skipped   int         `json:"skipped,omitempty"` // items this source cannot cover
}

// FailedPackage is an upgrade or command that was attempted and did not work.
type FailedPackage struct {
	Kind   string `json:"kind"` // formula | cask | other
	Name   string `json:"name"`
	OldVer string `json:"old_ver,omitempty"`
	NewVer string `json:"version,omitempty"`
	Reason string `json:"reason"`
}

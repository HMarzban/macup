package state

// Alert is a standing problem that only this Mac's own records show: no update
// scan reports it, so status, plan and doctor read it directly.
type Alert struct {
	Kind     string `json:"kind"` // "formula" | "cask"
	Name     string `json:"name"`
	Message  string `json:"message"`
	Fix      string `json:"fix,omitempty"`
	Critical bool   `json:"critical,omitempty"` // something is broken now
}

// Line is the one-line form: what is wrong and what to run.
func (a Alert) Line() string {
	line := a.Name + ": " + a.Message
	if a.Fix != "" {
		line += " (run: " + a.Fix + ")"
	}
	return line
}

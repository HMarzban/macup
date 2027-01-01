package providers

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

// UnwritableBrewDir returns the first Homebrew folder this account cannot write
// to and who owns it, as on a shared or non-admin Mac. Both are "" when fine.
func UnwritableBrewDir(brew *BrewEnv) (dir, owner string) {
	if brew == nil || brew.Prefix == "" {
		return "", ""
	}
	const writeOK = 2 // W_OK
	for _, d := range []string{brew.Prefix, filepath.Join(brew.Prefix, "Cellar"), filepath.Join(brew.Prefix, "Caskroom")} {
		info, err := os.Stat(d)
		if err != nil || syscall.Access(d, writeOK) == nil {
			continue
		}
		owner = "another account"
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			uid := strconv.FormatUint(uint64(st.Uid), 10)
			owner = "uid " + uid
			if u, err := user.LookupId(uid); err == nil {
				owner = u.Username
			}
		}
		return d, owner
	}
	return "", ""
}

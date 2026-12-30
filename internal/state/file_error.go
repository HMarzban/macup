package state

import (
	"errors"
	"fmt"
	"os"
)

// FileError names a state file that exists but cannot be used, and why.
type FileError struct {
	Path string
	Err  error
}

func (e *FileError) Error() string {
	return fmt.Sprintf("cannot read %s: %v", SanitizeSingleLine(ShortPath(e.Path)), e.Err)
}

func (e *FileError) Unwrap() error { return e.Err }

// CheckStateFiles reads every state file macup depends on and returns one error
// for each it cannot use. A file that does not exist yet is fine.
func (s *Store) CheckStateFiles() []error {
	var bad []error
	for _, load := range []func() error{
		func() error { _, err := s.LoadRules(); return err },
		func() error { _, err := s.LoadDaemonState(); return err },
		func() error { _, err := s.LoadPending(); return err },
		func() error { _, err := s.LoadPlan(); return err },
	} {
		if err := load(); err != nil && !errors.Is(err, os.ErrNotExist) {
			bad = append(bad, err)
		}
	}
	return bad
}

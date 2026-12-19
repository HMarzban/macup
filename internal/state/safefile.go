package state

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func cleanSafeRelPath(rel string) (string, error) {
	if strings.TrimSpace(rel) == "" || strings.ContainsRune(rel, '\x00') {
		return "", fmt.Errorf("empty or invalid relative path")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("path must be relative to baseDir: %q", rel)
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes baseDir: %q", rel)
	}
	return clean, nil
}

func openVerifiedRoot(base string, createIfMissing bool) (*os.Root, error) {
	if strings.TrimSpace(base) == "" || strings.ContainsRune(base, '\x00') {
		return nil, fmt.Errorf("empty baseDir rejected")
	}
	base = filepath.Clean(base)
	st, err := os.Lstat(base)
	if err != nil {
		if !createIfMissing || !os.IsNotExist(err) {
			return nil, err
		}
		if mkErr := os.MkdirAll(base, 0o700); mkErr != nil {
			return nil, mkErr
		}
		st, err = os.Lstat(base)
		if err != nil {
			return nil, err
		}
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("baseDir %q is not a real directory", base)
	}
	return os.OpenRoot(base)
}

func ensureSafeRootParents(root *os.Root, rel string, create bool) error {
	dir := filepath.Dir(rel)
	if dir == "." || dir == "" {
		return nil
	}
	parts := strings.Split(dir, string(filepath.Separator))
	cur := ""
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if cur == "" {
			cur = seg
		} else {
			cur = filepath.Join(cur, seg)
		}
		st, err := root.Lstat(cur)
		if err != nil {
			if !create || !os.IsNotExist(err) {
				return err
			}
			if mkErr := root.Mkdir(cur, 0o700); mkErr != nil {
				// Re-check in case a concurrent goroutine created the directory.
				st2, err2 := root.Lstat(cur)
				if err2 != nil || st2.Mode()&os.ModeSymlink != 0 || !st2.IsDir() {
					return mkErr
				}
				continue
			}
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("parent segment %q is a symlink or non-directory", cur)
		}
	}
	return nil
}

// os.Root may resolve an in-root symlink. Verify the opened descriptor against
// the directory entry itself before using its contents or locking the inode.
func regularEntry(root *os.Root, rel string, f *os.File) (os.FileInfo, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	entry, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !entry.Mode().IsRegular() || !os.SameFile(fi, entry) {
		return nil, fmt.Errorf("refusing non-regular or replaced file %q", rel)
	}
	return fi, nil
}

// ReadSafeFile reads relPath strictly confined under baseDir using Go 1.26 os.Root (kernel
// openat, eliminating parent-dir swap TOCTOU), rejecting symlinks (O_NOFOLLOW), FIFOs
// (O_NONBLOCK + IsRegular), and files exceeding maxBytes. Completely lock-free and never calls MkdirAll.
func ReadSafeFile(baseDir, relPath string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid maxBytes %d", maxBytes)
	}
	rel, err := cleanSafeRelPath(relPath)
	if err != nil {
		return nil, err
	}
	root, err := openVerifiedRoot(baseDir, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	if err := ensureSafeRootParents(root, rel, false); err != nil {
		return nil, err
	}
	// A dangling relative link can otherwise look like an absent file.
	entry, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file %q", rel)
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := regularEntry(root, rel, f)
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("file %q exceeds %d byte cap", rel, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %q exceeds %d byte cap", rel, maxBytes)
	}
	return data, nil
}

// WriteSafeAtomic atomically writes data to relPath strictly confined under baseDir using
// os.Root + O_EXCL|O_NOFOLLOW temp creation + fchmod + fsync + root.Rename (renameat).
// Rejects empty baseDir, symlinked baseDir/parents, and symlinked destination targets.
func WriteSafeAtomic(baseDir, relPath string, data []byte, perm os.FileMode) error {
	return writeSafeAtomic(baseDir, relPath, data, perm, false)
}

// CreateSafeAtomic publishes a complete new file without replacing a concurrent edit.
func CreateSafeAtomic(path string, data []byte) error {
	return writeSafeAtomic(filepath.Dir(path), filepath.Base(path), data, 0o600, true)
}

func writeSafeAtomic(baseDir, relPath string, data []byte, perm os.FileMode, createOnly bool) error {
	rel, err := cleanSafeRelPath(relPath)
	if err != nil {
		return err
	}
	root, err := openVerifiedRoot(baseDir, true)
	if err != nil {
		return err
	}
	defer root.Close()

	if err := ensureSafeRootParents(root, rel, true); err != nil {
		return err
	}
	if st, err := root.Lstat(rel); err == nil {
		if !st.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular file %q", rel)
		}
		if createOnly {
			return os.ErrExist
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	parent := filepath.Dir(rel)
	base := filepath.Base(rel)
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmpName := fmt.Sprintf(".%s.tmp-%s", base, hex.EncodeToString(rnd[:]))
	tmpRel := tmpName
	if parent != "." && parent != "" {
		tmpRel = filepath.Join(parent, tmpName)
	}

	f, err := root.OpenFile(tmpRel, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	closed, committed := false, false
	defer func() {
		if !closed {
			_ = f.Close()
		}
		if !committed {
			_ = root.Remove(tmpRel)
		}
	}()
	if err := f.Chmod(perm); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closed = true
	if err := f.Close(); err != nil {
		return err
	}
	if createOnly {
		// Link is exclusive. The deferred cleanup removes the temporary name.
		return root.Link(tmpRel, rel)
	}
	if err := root.Rename(tmpRel, rel); err != nil {
		return err
	}
	committed = true
	return nil
}

// openStateFile opens or creates a regular lock or append-only log. The caller
// owns the returned descriptor. Never truncate until the entry has been verified.
func openStateFile(baseDir, name string, flags int) (*os.File, error) {
	rel, err := cleanSafeRelPath(name)
	if err != nil {
		return nil, err
	}
	root, err := openVerifiedRoot(baseDir, true)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	if err := ensureSafeRootParents(root, rel, true); err != nil {
		return nil, err
	}
	flags |= syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|flags, 0o600)
	// Concurrent creators may see ENOENT during the first publication on Darwin.
	// Reopen only an existing entry so a dangling symlink cannot create its target.
	if os.IsExist(err) || os.IsNotExist(err) {
		f, err = root.OpenFile(rel, flags, 0)
	}
	if err != nil {
		return nil, err
	}
	if _, err := regularEntry(root, rel, f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// WithLockFile takes an exclusive advisory lock. Do not nest calls for the
// same file. Never unlink the inode while concurrent waiters can hold it.
func WithLockFile(baseDir, relLockPath string, fn func() error) error {
	if fn == nil {
		return fmt.Errorf("lock callback is nil")
	}
	f, err := openStateFile(baseDir, relLockPath, os.O_RDWR)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return fmt.Errorf("flock %q: %w", relLockPath, err)
	}
	defer func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}()
	return fn()
}

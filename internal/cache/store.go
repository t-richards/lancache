package cache

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Default permissions on created directories.
const dirPerms = 0755

// Store is the cache's on-disk layout: one file per key, at the key's path
// beneath the store's directory.
type Store struct {
	dir string
}

// Written describes what a Write did. Durations are zero for stages it never
// reached, and Bytes is zero unless it succeeded.
type Written struct {
	Bytes    int64
	Copy     time.Duration // Streaming the source into a temporary file.
	Finalize time.Duration // Closing the temporary file and renaming it into place.
}

// NewStore returns a store rooted at dir, creating the directory if needed.
func NewStore(dir string) (*Store, error) {
	err := os.MkdirAll(dir, dirPerms)
	if err != nil {
		return nil, fmt.Errorf("create cache directory: %w", err)
	}

	return &Store{dir: dir}, nil
}

// Path returns where the file for key lives, whether or not it exists yet.
func (s *Store) Path(key string) string {
	return filepath.Join(s.dir, clean(key))
}

// Lookup returns the size of the file stored for key, if there is one.
func (s *Store) Lookup(key string) (int64, bool) {
	info, err := os.Stat(s.Path(key))
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}

	return info.Size(), true
}

// Write stores src as the file for key. It writes to a temporary file first,
// so the file only ever appears complete.
func (s *Store) Write(key string, src io.Reader) (Written, error) {
	var written Written

	dst := s.Path(key)

	err := os.MkdirAll(filepath.Dir(dst), dirPerms)
	if err != nil {
		return written, fmt.Errorf("create cache dir: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return written, fmt.Errorf("create temp file: %w", err)
	}

	defer func() { _ = os.Remove(tmp.Name()) }() // No-op once renamed.

	copyStart := time.Now()
	n, err := io.Copy(tmp, src)
	written.Copy = time.Since(copyStart)

	finalizeStart := time.Now()
	err = finalize(tmp, dst, err)
	written.Finalize = time.Since(finalizeStart)

	if err != nil {
		return written, err
	}

	written.Bytes = n

	return written, nil
}

// finalize closes tmp and, if it was written without error, renames it to dst.
func finalize(tmp *os.File, dst string, copyErr error) error {
	// No fsync: on ZFS, write-then-rename ordering survives a crash without it,
	// and it dominates latency. At worst a crash orphans a .tmp-* file.
	err := errors.Join(copyErr, tmp.Close())
	if err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}

	err = os.Rename(tmp.Name(), dst)
	if err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}

	return nil
}

// Returns a normalized path for use in the cache directory.
// May not be valid for Windows, but we don't care about Windows.
func clean(path string) string {
	if strings.HasPrefix(path, "/") {
		return filepath.Clean(path)
	}

	return filepath.Clean("/" + path)
}

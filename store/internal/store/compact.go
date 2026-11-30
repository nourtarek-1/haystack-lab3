// compact.go
// Compaction copies the live photos into a new volume file and swaps it in,
// so the space used by deleted photos is reclaimed.
package store

import (
	"errors"
	"os"

	"haystack/store/internal/index"
	"haystack/store/internal/volume"
)

// Compact copies the live photos into a new file at newPath, then makes it the volume file.
// The store keeps serving requests while the copy runs. Each step takes the lock
// only briefly, to copy one record.
func (s *Store) Compact(newPath string) error {
	s.mu.Lock()
	if s.compacting {
		s.mu.Unlock()
		return errors.New("compaction already running")
	}

	// Remove a leftover file from an earlier run that didn't finish.
	// It's fine if the file doesn't exist.
	os.Remove(newPath)

	nw, err := volume.OpenWriter(newPath)
	if err != nil {
		s.mu.Unlock()
		return err
	}

	// Set up the copy: the new file, its index, and the copier's starting position.
	s.compacting = true
	s.compactPath = newPath
	s.compactOff = 0
	s.newW = nw
	s.newIdx = index.New()
	s.mu.Unlock()

	// Copy one record at a time until the copier reaches the end of the file.
	for {
		done, err := s.compactStep()
		if err != nil {
			s.abortCompaction()
			return err
		}
		if done {
			s.compactions.Add(1)
			return nil
		}
	}
}

// compactStep copies one record from the old file, or finishes the swap
// if the copier has reached the end. It takes the lock for this one step,
// so saves and deletes can't interleave with the copy of a single record.
// It returns true when compaction is complete.
func (s *Store) compactStep() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check the file size under the lock, so no save can slip in
	// between the check and the copy.
	st, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}

	// The copier has reached the end: swap the files now, while holding the lock.
	if s.compactOff >= st.Size() {
		return true, s.finishCompaction()
	}

	// Read the record at the copier's position.
	h, data, err := s.r.ReadAt(s.compactOff)
	if err != nil {
		// A damaged record at the end. Treat it as the end of the file.
		return true, s.finishCompaction()
	}

	// Move the copier past this record, whether or not we copy it.
	recOff := s.compactOff
	s.compactOff += int64(volume.HeaderSize) + int64(h.Size)

	// Copy the record only if it's the live version of its photo:
	// the index must point at this exact record, and it must not be deleted.
	// Older copies and deleted photos are skipped.
	k := index.Key{ID: h.Key, Variant: h.Variant}
	loc, ok := s.idx.Get(k)
	if ok && loc.Offset == recOff && !loc.Deleted {
		newOff, err := s.newW.Append(h, data)
		if err != nil {
			return false, err
		}
		s.newIdx.Put(k, index.Location{Offset: newOff, Size: h.Size})
	}
	return false, nil
}

// finishCompaction swaps the new file in for the old one.
// The caller must hold the lock.
func (s *Store) finishCompaction() error {
	// Close the copy so it can be renamed.
	if err := s.newW.Close(); err != nil {
		return err // the old files are still open, so the store is unchanged
	}

	// Close the old files so the rename isn't blocked.
	s.r.Close()
	s.w.Close()

	// Replace the old file with the copy.
	if err := os.Rename(s.compactPath, s.path); err != nil {
		// The rename failed, so the old file is still in place.
		// Reopen it, so the store keeps working as before.
		if rerr := s.reopenFiles(); rerr != nil {
			return rerr
		}
		return err
	}

	// The rename worked, so the copy is now the volume file.
	// Reopen the writer and reader on it.
	if err := s.reopenFiles(); err != nil {
		// The file on disk is valid, so a restart will recover it.
		// This store can't serve requests until it is closed and opened again.
		return err
	}

	// Replace the index with the copy's index, and clear the compaction state.
	s.idx = s.newIdx
	s.compacting = false
	s.compactPath = ""
	s.newW = nil
	s.newIdx = nil
	return nil
}

// reopenFiles opens the writer and reader on the volume file at s.path.
// The caller must hold the lock.
func (s *Store) reopenFiles() error {
	w, err := volume.OpenWriter(s.path)
	if err != nil {
		return err
	}
	r, err := volume.OpenReader(s.path)
	if err != nil {
		w.Close() // don't leave the writer open
		return err
	}
	s.w = w
	s.r = r
	return nil
}

// abortCompaction stops a compaction that failed, and removes the partial copy.
// The original file is untouched, so the store keeps working as before.
func (s *Store) abortCompaction() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.compacting {
		return
	}
	s.newW.Close()
	os.Remove(s.compactPath)
	s.compacting = false
	s.compactPath = ""
	s.newW = nil
	s.newIdx = nil
}

// compact.go
// Compaction copies the live photos into a new volume file and swaps it in,
// so the space used by deleted photos is reclaimed.
//
// WHY: delete only flips a flag byte, so deleted photos keep taking space.
// Compaction is the only place where that space is actually given back.
package store

import (
	"errors" // to create the "already running" error
	"os"     // Stat (file size), Remove (delete a file), Rename (the atomic swap)

	// the RAM map type, for the NEW map
	"haystack/store/internal/needlemap"
	"haystack/store/internal/volume" // the writer, for the NEW file
)

// ─────────────────────────────────────────────────────────────────────────────
// Compact: the entry point. Called by POST /internal/compact, or by the
// COMPACT_EVERY timer in main.go. newPath is "/data/vol_1.dat.compact".
//
// Shape: (1) set up under the lock, (2) release the lock,
//
//	(3) loop, copying ONE needle per short lock, (4) swap at the end.
//
// Because the lock is held only for one needle at a time, uploads, reads and
// deletes keep working during compaction: the store stays ONLINE.
// ─────────────────────────────────────────────────────────────────────────────
func (s *Store) Compact(newPath string) error {
	s.mu.Lock() // exclusive: nobody else touches the store while we set up

	// Only one compaction at a time. A second POST /internal/compact while one
	// runs gets this error instead of starting a second copy.
	if s.compacting {
		s.mu.Unlock() // release before returning, or the store would freeze forever
		return errors.New("compaction already running")
	}

	// If an earlier compaction crashed halfway, its partial .compact file may still
	// be on disk. Delete it so we start from an empty file.
	// The error is ignored on purpose: "file doesn't exist" is the normal case.
	os.Remove(newPath)

	// Create the NEW, empty volume file and a writer for it.
	// OpenWriter uses O_CREATE|O_APPEND, so copied needles are added in order.
	nw, err := volume.OpenWriter(newPath)
	if err != nil {
		s.mu.Unlock()
		return err // couldn't create the file: nothing changed, the store is fine
	}

	// Remember the compaction state in the Store struct. These fields are what
	// other functions look at while compaction runs:
	s.compacting = true        // Delete() checks this, to also flag the copy
	s.compactPath = newPath    // where the copy lives, needed for the rename at the end
	s.compactOff = 0           // the "copier": offset in the OLD file of the next needle to look at
	s.newW = nw                // the writer for the NEW file
	s.newIdx = needlemap.New() // an EMPTY new RAM map: offsets in the new file will differ
	s.mu.Unlock()              // let normal traffic run again

	// The main loop: one needle per call, until done or an error.
	for {
		done, err := s.compactStep()
		if err != nil {
			s.abortCompaction() // throw away the partial copy; the old file was never changed
			return err
		}
		if done {
			s.compactions.Add(1) // counter for /metrics: haystack_store_compactions_total
			return nil           // success: the new file is now the volume file
		}
		// not done → loop again. Between two iterations the lock is FREE,
		// so a waiting Save / Get / Delete can run here.
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// compactStep: look at ONE needle in the old file and copy it if it's live.
// Returns (true, …) when compaction is finished, (false, nil) to continue.
// The whole step runs under the write lock, so a Save or Delete can't happen
// in the middle of copying one needle.
// ─────────────────────────────────────────────────────────────────────────────
func (s *Store) compactStep() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock() // released automatically when this step returns

	// Ask the OS for the CURRENT size of the old file.
	// It's checked on EVERY step, not once at the start, because uploads during
	// compaction keep appending to the old file, so its end keeps moving.
	// Checking under the lock means no Save can sneak in between this check
	// and the copy below.
	st, err := os.Stat(s.path)
	if err != nil {
		return false, err // can't even stat the file → abort
	}

	// The copier has reached the current end: every needle has been looked at,
	// including ones uploaded during compaction. Do the swap now, still holding
	// the lock, so no upload can land in the old file after we stopped copying.
	if s.compactOff >= st.Size() {
		return true, s.finishCompaction()
	}
	h, data, err := s.r.ReadAt(s.compactOff)
	if errors.Is(err, volume.ErrBadChecksum) {
		// The photo bytes are damaged, so they can't be served anyway: don't copy
		// this needle, just move past it (the header still gives its size).
		s.compactOff += int64(volume.HeaderSize) + int64(h.Size)
		return false, nil
	}
	if err != nil {
		// Can't read this needle at all: stop compaction and keep the old file as it is.
		return false, err
	}

	// Remember where THIS needle starts (needed for the "is it live?" test),
	// then move the copier to the next needle: header (32) + data size.
	// The copier always moves forward, whether we copy this needle or skip it.
	recOff := s.compactOff
	s.compactOff += int64(volume.HeaderSize) + int64(h.Size)

	// THE DECISION: is this needle the live version of its photo?
	// Look up (id, variant) in the CURRENT RAM map:
	//   ok                  → the photo is known
	//   loc.Offset == recOff → the map points at THIS exact needle
	//                          (if the same photo was written twice, the map points
	//                           at the newest copy, so older copies fail this test)
	//   !loc.Deleted        → it hasn't been deleted
	// All three true → copy. Otherwise → skip, which is where the space is reclaimed.
	k := needlemap.Key{ID: h.Key, Variant: h.Variant}
	loc, ok := s.idx.Get(k)
	if ok && loc.Offset == recOff && !loc.Deleted {
		// Append the same header + data to the END of the NEW file (with fsync,
		// inside Append). newOff is where it landed in the new file, usually
		// SMALLER than recOff, because the dead needles before it are gone.
		newOff, err := s.newW.Append(h, data)
		if err != nil {
			return false, err // disk full or similar → abort, the old file is intact
		}
		// Record the NEW location in the NEW map. The current map still has the
		// old offset, which stays correct for reads until the swap.
		s.newIdx.Put(k, needlemap.Location{Offset: newOff, Size: h.Size})
	}
	return false, nil // one needle handled, not finished yet
}

// ─────────────────────────────────────────────────────────────────────────────
// finishCompaction: make the new file the real volume file.
// Called from compactStep, so the CALLER already holds the lock: no read,
// upload or delete can run during the swap.
// ─────────────────────────────────────────────────────────────────────────────
func (s *Store) finishCompaction() error {
	// 1. Close the new file's writer so the file can be renamed
	//    (Windows refuses to rename an open file).
	if err := s.newW.Close(); err != nil {
		return err // the old files are still open, so the store is unchanged
	}

	// 2. Close the old reader and writer. Errors ignored: they're about to be replaced.
	s.r.Close()
	s.w.Close()

	// 3. THE SWAP: rename "vol_1.dat.compact" → "vol_1.dat".
	//    A rename on the same disk is ATOMIC: at every instant the name
	//    vol_1.dat refers either to the complete old file or to the complete new
	//    one, never half of each. If the machine crashes right here, the restart
	//    finds one valid file under that name.
	if err := os.Rename(s.compactPath, s.path); err != nil {
		// The rename failed, so the old file is still in place, unchanged.
		// Reopen it, so the store keeps working as if compaction never ran.
		if rerr := s.reopenFiles(); rerr != nil {
			return rerr
		}
		return err // Compact will call abortCompaction, which deletes the copy
	}

	// 4. The name vol_1.dat now points at the compacted file.
	//    Open a new writer and reader on it.
	if err := s.reopenFiles(); err != nil {
		// Rare: the new file is valid on disk, but we couldn't open it.
		// This store can't serve requests until it's restarted; on restart,
		// rebuild() scans the new file and everything is consistent again.
		return err
	}

	// 5. Swap the RAM map: the offsets in the old map point into the OLD file,
	//    which no longer exists. The new map has the offsets for the new file.
	s.idx = s.newIdx

	// 6. Clear the compaction state. From now on Delete() no longer touches a copy.
	s.compacting = false
	s.compactPath = ""
	s.newW = nil
	s.newIdx = nil
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// reopenFiles: open a fresh writer and reader on s.path (vol_1.dat).
// Used after the swap (to open the new file) or after a failed rename
// (to reopen the old one). The caller holds the lock.
// ─────────────────────────────────────────────────────────────────────────────
func (s *Store) reopenFiles() error {
	// OpenWriter sets w.offset = file size, so new uploads go after the
	// last needle of the (new) file.
	w, err := volume.OpenWriter(s.path)
	if err != nil {
		return err
	}
	r, err := volume.OpenReader(s.path)
	if err != nil {
		w.Close() // don't leave the writer open if the reader failed
		return err
	}
	s.w = w // from now on, Save appends to this file
	s.r = r // from now on, Get reads from this file
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// abortCompaction: clean up after a failed compaction.
// The ORIGINAL file was never modified by compaction, so all we do is throw
// away the partial copy and reset the state. The store just carries on.
// ─────────────────────────────────────────────────────────────────────────────
func (s *Store) abortCompaction() {
	s.mu.Lock() // NOT called with the lock held (Compact calls it from its loop)
	defer s.mu.Unlock()

	if !s.compacting {
		return // nothing to clean up (already finished or already aborted)
	}
	s.newW.Close()           // close the partial copy (error ignored)
	os.Remove(s.compactPath) // delete the partial copy from disk
	s.compacting = false     // Delete() stops touching the copy
	s.compactPath = ""
	s.newW = nil
	s.newIdx = nil // the old map (s.idx) is untouched and still correct
}

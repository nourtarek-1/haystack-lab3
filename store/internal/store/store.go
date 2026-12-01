// store.go
// Package store ties the volume file and the index together.
// It is the only part of the system that writes to or reads from the volume file.
package store

import (
	"errors"
	"fmt"
	"log"
	"os"
	"sync"        // provides the read/write lock
	"sync/atomic" // counters for /metrics, safe to read without the lock

	"haystack/store/internal/needlemap"
	"haystack/store/internal/volume"
)

// Store saves, reads and deletes photos through one volume file.
// It is safe to use from many goroutines at once, because mu protects it.
type Store struct {
	mu  sync.RWMutex // many readers at once, or one writer alone
	w   *volume.Writer
	r   *volume.Reader
	idx *needlemap.Map // the RAM map of where each photo is in the file // the RAM map of where each photo is in the file

	path string // the volume file's path, needed for the swap during compaction

	// Counters for /metrics. They are atomic, so reads don't need the write lock.
	reads       atomic.Uint64 // photo reads that went to the volume file
	diskReads   atomic.Uint64 // read operations on the volume file
	compactions atomic.Uint64 // compactions that finished

	// Compaction state. These fields are only meaningful while compacting is true.
	compacting  bool           // true while a compaction is running
	compactPath string         // where the copy is being written
	compactOff  int64          // how far the copier has read through the old file
	newW        *volume.Writer // writes the copy
	newIdx      *needlemap.Map // the index for the copy, with its new offsets
}

// New opens the volume file at path, then rebuilds the index from what is already on disk.
// Nothing else can use the store until New returns, so it doesn't need the lock.
func New(path string) (*Store, error) {
	// Open the writer first. This creates the file if it doesn't exist.
	w, err := volume.OpenWriter(path)
	if err != nil {
		return nil, err // nothing is open yet, so there is nothing to clean up
	}

	// Open the reader on the same file.
	r, err := volume.OpenReader(path)
	if err != nil {
		w.Close() // close the writer so it isn't left open
		return nil, err
	}

	// Build the store with an empty index, and remember the file's path.
	s := &Store{w: w, r: r, idx: needlemap.New(), path: path}

	// Fill the index by reading the file from the start.
	if err := s.rebuild(path); err != nil {
		s.Close() // close both files before reporting the failure
		return nil, err
	}
	return s, nil
}

// rebuild reads the volume from the first byte to the last and records every photo it finds.
// It only runs from New, before the store is shared, so it doesn't take the lock.
func (s *Store) rebuild(path string) error {
	// Ask the file for its current size. The loop uses it to know when to stop.
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	size := st.Size()

	// off is the position of the record we are about to read.
	// Records are stored one after another, so we start at the first byte.
	var off int64 = 0
	for off < size {
		// Read the record at off. h is its header. The data is ignored,
		// because restart only needs the header.
		h, _, err := s.r.ReadAt(off)
		if errors.Is(err, volume.ErrBadChecksum) {
			// The header is fine but the photo bytes are damaged. This is not a
			// crash at the end, so don't cut the file: leave this needle out of
			// the map (it can't be served) and keep scanning the needles after it.
			log.Printf("rebuild: needle at offset %d is damaged, skipping it", off)
			off += int64(volume.HeaderSize) + int64(h.Size)
			continue
		}
		if err != nil {
			// The file ends in the middle of a needle (or its header is unreadable):
			// a crash mid-write. Cut the file back to off, so the broken bytes are
			// removed and new photos are written right after the last good record.
			return s.w.Truncate(off)
		}

		// Record the photo in the index. If the same photo appears again later
		// in the file, this overwrites the older entry, so the newest copy wins.
		s.idx.Put(
			needlemap.Key{ID: h.Key, Variant: h.Variant},
			needlemap.Location{
				Offset: off,
				Size:   h.Size,
				// The deleted flag is stored in the file, so a deleted photo stays deleted after restart.
				// The & keeps only the deleted bit of the flags byte.
				Deleted: h.Flags&volume.FlagDeleted != 0,
			},
		)

		// Move to the next record: skip this header and its data.
		off += int64(volume.HeaderSize) + int64(h.Size)
	}
	return nil
}

// Save writes one photo at one size, then records where it went.
// id is the photo ID, variant is 0 for thumbnail or 1 for full size,
// cookie is the random value that goes with the photo, and data is the image bytes.
// It takes the write lock, so nothing else runs while it works.
func (s *Store) Save(id uint64, variant uint8, cookie uint32, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock() // release the lock when this function returns, even on error

	// Step 1: write the record to the end of the file.
	off, err := s.w.Append(volume.Header{Key: id, Variant: variant, Cookie: cookie}, data)
	if err != nil {
		// The write failed, so the photo is not on disk.
		// Return now, so the index doesn't point at something that isn't there.
		return err
	}

	// Step 2: only after the write succeeds, record the photo in the index.
	s.idx.Put(
		needlemap.Key{ID: id, Variant: variant},
		needlemap.Location{Offset: off, Size: uint32(len(data))},
	)
	return nil
}

// Get returns the bytes of one photo at one size, with no cookie check.
// The first value is the data, the second is whether the photo was found,
// and the third is an error if reading the file failed.
// It takes the read lock, so many gets can run at the same time.
func (s *Store) Get(id uint64, variant uint8) ([]byte, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Look up where the photo is in the index.
	loc, ok := s.idx.Get(needlemap.Key{ID: id, Variant: variant})

	// Not in the index, or marked deleted: a normal "not found," not an error.
	if !ok || loc.Deleted {
		return nil, false, nil
	}

	// Read the record at its offset. The _ ignores the header,
	// because this function only needs the data.
	s.reads.Add(1)                                       // one photo read
	s.diskReads.Add(1)                                   // one read operation on the volume file
	h, data, err := s.r.ReadAtSize(loc.Offset, loc.Size) // header + data in ONE read call
	if err != nil {
		return nil, false, err
	}
	// Make sure the needle at this offset really is the photo we asked for.
	// If the map ever pointed at the wrong place, return an error (the frontend
	// then tries the other replica) instead of serving a different photo.
	if h.Key != id || h.Variant != variant {
		return nil, false, fmt.Errorf("needle at offset %d is %d/%d, want %d/%d",
			loc.Offset, h.Key, h.Variant, id, variant)
	}
	return data, true, nil
}

// GetWithCookie returns the bytes of one photo at one size, but only if the cookie matches.
// The cookie is the random value the directory gave out with the photo's URL.
// A wrong cookie is treated as not found, so a guessed URL gets nothing.
// It takes the read lock, the same as Get.
func (s *Store) GetWithCookie(id uint64, variant uint8, cookie uint32) ([]byte, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Find where the photo is. Missing or deleted means not found.
	loc, ok := s.idx.Get(needlemap.Key{ID: id, Variant: variant})
	if !ok || loc.Deleted {
		return nil, false, nil
	}

	// Read the record. The header holds the cookie saved with the photo,
	// and the data holds the bytes we want to return.
	s.reads.Add(1)     // one photo read
	s.diskReads.Add(1) // one read operation on the volume file
	h, data, err := s.r.ReadAt(loc.Offset)
	if err != nil {
		return nil, false, err
	}

	// Compare the saved cookie with the request's cookie.
	// If they don't match, return not found and withhold the bytes.
	if h.Cookie != cookie {
		return nil, false, nil
	}
	return data, true, nil
}

// Delete marks one photo as deleted, in the file and in the index.
// It returns true if a photo was deleted, and false if there was nothing to delete.
// If a compaction is running, the copy is flagged too.
// It takes the write lock, because it changes the file and the index.
func (s *Store) Delete(id uint64, variant uint8) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Find the photo. If it's missing or already deleted, there's nothing to do.
	k := needlemap.Key{ID: id, Variant: variant}
	loc, ok := s.idx.Get(k)
	if !ok || loc.Deleted {
		return false, nil
	}

	// If the copy already holds this photo, flag it there first.
	// Flagging the copy first means that if this fails, the original is untouched,
	// so a retry still works.
	if s.compacting {
		if nloc, found := s.newIdx.Get(k); found && !nloc.Deleted {
			if err := s.newW.MarkDeleted(nloc.Offset); err != nil {
				return false, err
			}
			nloc.Deleted = true
			s.newIdx.Put(k, nloc)
		}
	}

	// Then flag the original in the file, and then in the index.
	// The file comes first, so a restart doesn't bring the photo back.
	if err := s.w.MarkDeleted(loc.Offset); err != nil {
		return false, err
	}
	loc.Deleted = true
	s.idx.Put(k, loc)
	return true, nil
}

// Close closes the reader and the writer.
// It takes the write lock, so it doesn't close files while a request is still using them.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.r.Close()        // close the reader; its error is ignored, since it only reads
	return s.w.Close() // close the writer and report its error, if any
}

// metrics.go
package store

import "os"

// Stats holds the store's counters since this process started.
type Stats struct {
	Reads       uint64 // photo reads that went to the volume file
	DiskReads   uint64 // read operations on the volume file (one per read in this design)
	Compactions uint64 // compactions that finished and swapped in
}

// Stats returns the current counters. It does not take the lock,
// because the counters are atomic.
func (s *Store) Stats() Stats {
	return Stats{
		Reads:       s.reads.Load(),
		DiskReads:   s.diskReads.Load(),
		Compactions: s.compactions.Load(),
	}
}

// Path returns the volume file's path. It is set once in New and never changes.
func (s *Store) Path() string { return s.path }

// VolumeSize returns the current size of the volume file in bytes.
func (s *Store) VolumeSize() (int64, error) {
	st, err := os.Stat(s.path)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

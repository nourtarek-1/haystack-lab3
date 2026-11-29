// reader.go
package volume

import (
	"io"
	"os"
)

// Reader reads photos back from one volume file.
type Reader struct {
	f *os.File // the volume file, opened for reading only
}

// OpenReader opens the volume file at path for reading.
func OpenReader(path string) (*Reader, error) {
	f, err := os.Open(path) // read-only: the reader never changes the file
	if err != nil {
		return nil, err
	}
	return &Reader{f: f}, nil
}

// ReadAt reads the photo that starts at offset.
// It returns the photo's header and data, and an error if the record is damaged.
func (r *Reader) ReadAt(offset int64) (Header, []byte, error) {
	// A section reader is a view of the file that starts at offset.
	// Reading from it moves forward from that position, like reading from a bookmark.
	// The large number means "no end limit": ReadNeedle stops by itself after one record.
	sr := io.NewSectionReader(r.f, offset, 1<<62)

	// ReadNeedle reads the header, reads the data it describes,
	// and checks the checksum. It's the same code the needle tests already cover.
	return ReadNeedle(sr)
}

// Close closes the volume file. Call it when the store shuts down.
func (r *Reader) Close() error {
	return r.f.Close()
}

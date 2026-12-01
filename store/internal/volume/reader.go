// reader.go
package volume

import (
	"errors"
	"fmt"
	"hash/crc32"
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

// ReadAtSize reads the needle at offset with ONE read call: the 32-byte header
// and the data together. size is the data size, taken from the RAM map, so we
// know how much to read up front. This makes a photo read exactly one disk read.
func (r *Reader) ReadAtSize(offset int64, size uint32) (Header, []byte, error) {
	buf := make([]byte, HeaderSize+int(size))
	if _, err := r.f.ReadAt(buf, offset); err != nil {
		return Header{}, nil, fmt.Errorf("%w: %v", ErrShortRead, err)
	}
	h, err := DecodeHeader(buf[:HeaderSize]) // checks the magic
	if err != nil {
		return Header{}, nil, err
	}
	if h.Size != size {
		return h, nil, errors.New("volume: size in header doesn't match the index")
	}
	data := buf[HeaderSize:]
	if crc32.ChecksumIEEE(data) != h.Sum {
		return h, nil, ErrBadChecksum
	}
	return h, data, nil
}

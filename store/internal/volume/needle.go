// Package volume implements append-only Haystack volume files.
package volume

import (
	"bytes"           // a growable byte buffer, used to build the record
	"encoding/binary" // turns numbers into bytes and back
	"errors"          // to create error values
	"fmt"             // to wrap errors with extra detail
	"hash/crc32"      // the checksum function
	"io"              // Reader interface and ReadFull
)

// A fixed 4-byte value written at the start of every needle. When reading, if the first 4 bytes aren't this value, you aren't at the start of a needle, or the file is damaged
const Magic uint32 = 0x48535421

// Header layout (32 bytes, little-endian):
//
//	magic     4  a needle starts here ("HST!")
//	key       8  photo id
//	variant   1  0 = thumbnail, 1 = full size
//	flags     1  1 = deleted, 0 = alive
//	reserved  2  unused, room for future fields
//	cookie    4  random secret so ids can't be guessed
//	size      4  number of image bytes
//	checksum  4  CRC32 to detect damaged bytes
//	padding   4  unused, rounds header to 32
const HeaderSize = 32

const FlagDeleted uint8 = 1 << 0

// ErrBadMagic: the first 4 bytes aren't the magic value, so the reader isn't at a record boundary or the file is damaged. DecodeHeader returns it.
// ErrBadChecksum: the header was readable, but the payload doesn't match its CRC32. ReadNeedle returns it.
// ErrShortRead: the file ended before a full header or payload could be read. ReadNeedle wraps the underlying I/O error with it.

var (
	ErrBadMagic    = errors.New("volume: bad needle magic")
	ErrBadChecksum = errors.New("volume: checksum mismatch")
	ErrShortRead   = errors.New("volume: short needle record")
)

// Header describes one needle record.
type Header struct {
	Key     uint64 //photo id
	Variant uint8  // alternate key for different sizes of the same photo
	Flags   uint8  // 1 = deleted, 0 = alive
	Cookie  uint32 // random secret used to check requests
	Size    uint32 // number of image bytes
	Sum     uint32 // CRC32 to detect damaged bytes
}

// Takes a Header and payload, and returns the complete record as bytes
// Encode builds one complete needle record: a 32-byte header followed by the payload.
// It returns the bytes ready to append to a volume file.
func Encode(h Header, payload []byte) []byte {
	// Pre-size a buffer for the whole record so the writes below don't reallocate.
	var buf bytes.Buffer
	buf.Grow(HeaderSize + len(payload))

	// Build the header in a fixed-size array. Every byte starts at zero,
	// so the reserved and padding bytes are zero without being written explicitly.
	var hdr [HeaderSize]byte

	// Bytes 0-3: the magic value, stored little-endian (so it reads 21 54 53 48 on disk).
	binary.LittleEndian.PutUint32(hdr[0:4], Magic)

	// Bytes 4-11: the 64-bit photo key.
	binary.LittleEndian.PutUint64(hdr[4:12], h.Key)

	// Byte 12: variant (0 = thumbnail, 1 = full size). One byte, so no byte order to handle.
	hdr[12] = h.Variant

	// Byte 13: flags. The caller sets bits such as FlagDeleted.
	hdr[13] = h.Flags

	// Bytes 14-15 (reserved) stay zero.

	// Bytes 16-19: the cookie, a random secret used to check requests.
	binary.LittleEndian.PutUint32(hdr[16:20], h.Cookie)

	// Bytes 20-23: payload length. Computed from the payload itself, so
	// the caller's h.Size is ignored and cannot disagree with the data.
	binary.LittleEndian.PutUint32(hdr[20:24], uint32(len(payload)))

	// Bytes 24-27: CRC32 of the payload. Like the size, computed here, not taken from h.Sum.
	binary.LittleEndian.PutUint32(hdr[24:28], crc32.ChecksumIEEE(payload))

	// Bytes 28-31 (padding) stay zero.

	// Append the header, then the payload, to form the full record.
	buf.Write(hdr[:])
	buf.Write(payload)

	// Return the record as a single byte slice.
	return buf.Bytes() //writer can append it with one write call.
}

// takes the first 32 bytes and returns a Header
// DecodeHeader reads a Header from the first 32 bytes of b.
// It does not verify the payload, because b holds only the header.
// (Note: the comment in the original code says "from r", but the parameter is a byte slice.)
func DecodeHeader(b []byte) (Header, error) {
	// A header is exactly 32 bytes. Anything shorter can't be a valid header.
	if len(b) < HeaderSize {
		return Header{}, ErrShortRead
	}

	// The first 4 bytes must be the magic value. If not, this position isn't the start
	// of a needle, or the file is damaged.
	if binary.LittleEndian.Uint32(b[0:4]) != Magic {
		return Header{}, ErrBadMagic
	}

	// Unpack each field from its byte range. The reserved and padding bytes are skipped.
	return Header{
		Key:     binary.LittleEndian.Uint64(b[4:12]),  // photo ID
		Variant: b[12],                                // thumbnail or full size
		Flags:   b[13],                                // flag bits, e.g. deleted
		Cookie:  binary.LittleEndian.Uint32(b[16:20]), // request-check secret
		Size:    binary.LittleEndian.Uint32(b[20:24]), // payload length
		Sum:     binary.LittleEndian.Uint32(b[24:28]), // CRC32 of the payload
	}, nil
}

// ReadNeedle reads one complete record from r and verifies its payload.
// It returns the header, the payload, and an error if the record is short or damaged.
func ReadNeedle(r io.Reader) (Header, []byte, error) {
	// Read exactly 32 bytes for the header. io.ReadFull fails if fewer are available.
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		// Wrap the I/O error with ErrShortRead so callers can detect it with errors.Is.
		return Header{}, nil, fmt.Errorf("%w: %v", ErrShortRead, err)
	}

	// Parse the header and check the magic value.
	h, err := DecodeHeader(hdr[:])
	if err != nil {
		return Header{}, nil, err
	}

	// Allocate space for the payload, using the size from the header.
	// Note: a damaged size field could request a very large allocation (see below).
	payload := make([]byte, h.Size)

	// Read exactly h.Size bytes of payload.
	if _, err := io.ReadFull(r, payload); err != nil {
		return Header{}, nil, fmt.Errorf("%w: %v", ErrShortRead, err)
	}

	// Recompute the CRC32 of the payload and compare it with the stored value.
	// A mismatch means the image bytes are damaged.
	if crc32.ChecksumIEEE(payload) != h.Sum {
		// Return the header too: it was read fine, so the caller still knows the
		// needle's size and can skip over it instead of stopping.
		return h, nil, ErrBadChecksum
	}

	// The header and payload are both intact, so return them.
	return h, payload, nil
}

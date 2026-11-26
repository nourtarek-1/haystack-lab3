// Package volume implements append-only Haystack volume files.
package volume

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

// Magic marks the start of every needle record.
const Magic uint32 = 0x48535421 // "HST!"

// Header layout (little-endian), 32 bytes total:
//
//	magic      uint32
//	key        uint64  photo id
//	variant    uint8   0 = thumb, 1 = full
//	flags      uint8   bit 0 = deleted
//	reserved   uint16
//	cookie     uint32  random value guarding against guessed ids
//	size       uint32  payload length
//	checksum   uint32  CRC32 (IEEE) of payload
//	padding    uint32
const HeaderSize = 32

const FlagDeleted uint8 = 1 << 0

var (
	ErrBadMagic    = errors.New("volume: bad needle magic")
	ErrBadChecksum = errors.New("volume: checksum mismatch")
	ErrShortRead   = errors.New("volume: short needle record")
)

// Header describes one needle record.
type Header struct {
	Key     uint64
	Variant uint8
	Flags   uint8
	Cookie  uint32
	Size    uint32
	Sum     uint32
}

// Encode writes a needle record (header + payload) to a buffer.
func Encode(h Header, payload []byte) []byte {
	var buf bytes.Buffer
	buf.Grow(HeaderSize + len(payload))
	var hdr [HeaderSize]byte
	binary.LittleEndian.PutUint32(hdr[0:4], Magic)
	binary.LittleEndian.PutUint64(hdr[4:12], h.Key)
	hdr[12] = h.Variant
	hdr[13] = h.Flags
	binary.LittleEndian.PutUint32(hdr[16:20], h.Cookie)
	binary.LittleEndian.PutUint32(hdr[20:24], uint32(len(payload)))
	binary.LittleEndian.PutUint32(hdr[24:28], crc32.ChecksumIEEE(payload))
	buf.Write(hdr[:])
	buf.Write(payload)
	return buf.Bytes()
}

// DecodeHeader parses a header from the first HeaderSize bytes of r.
func DecodeHeader(b []byte) (Header, error) {
	if len(b) < HeaderSize {
		return Header{}, ErrShortRead
	}
	if binary.LittleEndian.Uint32(b[0:4]) != Magic {
		return Header{}, ErrBadMagic
	}
	return Header{
		Key:     binary.LittleEndian.Uint64(b[4:12]),
		Variant: b[12],
		Flags:   b[13],
		Cookie:  binary.LittleEndian.Uint32(b[16:20]),
		Size:    binary.LittleEndian.Uint32(b[20:24]),
		Sum:     binary.LittleEndian.Uint32(b[24:28]),
	}, nil
}

// ReadNeedle reads and verifies one full record from r.
func ReadNeedle(r io.Reader) (Header, []byte, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Header{}, nil, fmt.Errorf("%w: %v", ErrShortRead, err)
	}
	h, err := DecodeHeader(hdr[:])
	if err != nil {
		return Header{}, nil, err
	}
	payload := make([]byte, h.Size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Header{}, nil, fmt.Errorf("%w: %v", ErrShortRead, err)
	}
	if crc32.ChecksumIEEE(payload) != h.Sum {
		return Header{}, nil, ErrBadChecksum
	}
	return h, payload, nil
}

package volume

import (
	"bytes"
	"errors"
	"testing"
)

func TestNeedleRoundTrip(t *testing.T) {
	payload := []byte("fake webp bytes")
	h := Header{Key: 42, Variant: 1, Cookie: 0xdeadbeef}
	rec := Encode(h, payload)

	gotH, gotP, err := ReadNeedle(bytes.NewReader(rec))
	if err != nil {
		t.Fatalf("ReadNeedle: %v", err)
	}
	if gotH.Key != 42 || gotH.Variant != 1 || gotH.Cookie != 0xdeadbeef {
		t.Fatalf("header mismatch: %+v", gotH)
	}
	if !bytes.Equal(gotP, payload) {
		t.Fatalf("payload mismatch")
	}
}

func TestNeedleCorruptionDetected(t *testing.T) {
	rec := Encode(Header{Key: 1}, []byte("hello"))
	rec[len(rec)-1] ^= 0xff
	if _, _, err := ReadNeedle(bytes.NewReader(rec)); !errors.Is(err, ErrBadChecksum) {
		t.Fatalf("want ErrBadChecksum, got %v", err)
	}
}

// reader_test.go
package volume

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestWriteThenRead(t *testing.T) {
	// A temporary file, deleted automatically after the test.
	path := filepath.Join(t.TempDir(), "vol_test.dat")

	// Step 1: write three photos and remember where each one starts.
	w, err := OpenWriter(path)
	if err != nil {
		t.Fatalf("OpenWriter: %v", err)
	}

	type saved struct {
		h      Header
		data   []byte
		offset int64
	}
	photos := []saved{
		{h: Header{Key: 5001, Variant: 0, Cookie: 11}, data: []byte("thumb bytes")},
		{h: Header{Key: 5001, Variant: 1, Cookie: 11}, data: []byte("full size bytes, a bit longer")},
		{h: Header{Key: 5002, Variant: 0, Cookie: 22}, data: []byte("another thumb")},
	}
	for i := range photos {
		off, err := w.Append(photos[i].h, photos[i].data)
		if err != nil {
			t.Fatalf("Append %d: %v", i, err)
		}
		photos[i].offset = off
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close writer: %v", err)
	}

	// Step 2: open the file for reading.
	r, err := OpenReader(path)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer r.Close()

	// Step 3: read each photo from its saved offset and compare.
	// Read them in reverse order, so the test doesn't depend on order.
	for i := len(photos) - 1; i >= 0; i-- {
		want := photos[i]

		h, data, err := r.ReadAt(want.offset)
		if err != nil {
			t.Fatalf("ReadAt(%d) for photo %d: %v", want.offset, i, err)
		}
		if h.Key != want.h.Key || h.Variant != want.h.Variant || h.Cookie != want.h.Cookie {
			t.Fatalf("photo %d header mismatch: got %+v, want %+v", i, h, want.h)
		}
		if !bytes.Equal(data, want.data) {
			t.Fatalf("photo %d data mismatch: got %q, want %q", i, data, want.data)
		}
	}
}

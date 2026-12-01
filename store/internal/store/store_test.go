// store_test.go
package store

import (
	"bytes"
	"path/filepath"
	"testing"

	"haystack/store/internal/needlemap"
	"haystack/store/internal/volume"
)

func TestSaveRecordsLocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vol_test.dat")

	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	thumb := []byte("thumb bytes")
	full := []byte("full size bytes, a bit longer")

	if err := s.Save(5001, 0, 11, thumb); err != nil {
		t.Fatalf("Save thumb: %v", err)
	}
	if err := s.Save(5001, 1, 11, full); err != nil {
		t.Fatalf("Save full: %v", err)
	}

	// Each photo should be in the index with the right size.
	locThumb, ok := s.idx.Get(needlemap.Key{ID: 5001, Variant: 0})
	if !ok || locThumb.Size != uint32(len(thumb)) {
		t.Fatalf("thumb not indexed correctly: %+v, ok=%v", locThumb, ok)
	}
	locFull, ok := s.idx.Get(needlemap.Key{ID: 5001, Variant: 1})
	if !ok || locFull.Size != uint32(len(full)) {
		t.Fatalf("full not indexed correctly: %+v, ok=%v", locFull, ok)
	}

	// The index's offsets should lead to the actual bytes in the file.
	// Close the writer first so the reader sees everything written.
	s.Close()

	r, err := volume.OpenReader(path)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer r.Close()

	_, gotThumb, err := r.ReadAt(locThumb.Offset)
	if err != nil || !bytes.Equal(gotThumb, thumb) {
		t.Fatalf("thumb read back wrong: %q, err=%v", gotThumb, err)
	}
	_, gotFull, err := r.ReadAt(locFull.Offset)
	if err != nil || !bytes.Equal(gotFull, full) {
		t.Fatalf("full read back wrong: %q, err=%v", gotFull, err)
	}
}

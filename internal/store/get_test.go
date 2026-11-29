// get_test.go
package store

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestGet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vol_test.dat")

	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	photo := []byte("a saved photo")
	if err := s.Save(5001, 0, 11, photo); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// A saved photo should come back with the same bytes.
	got, ok, err := s.Get(5001, 0)
	if err != nil || !ok || !bytes.Equal(got, photo) {
		t.Fatalf("Get saved photo: got %q, ok=%v, err=%v", got, ok, err)
	}

	// A photo that was never saved should be reported as not found, with no error.
	_, ok, err = s.Get(9999, 0)
	if err != nil || ok {
		t.Fatalf("Get missing photo: ok=%v, err=%v, want ok=false, err=nil", ok, err)
	}
}

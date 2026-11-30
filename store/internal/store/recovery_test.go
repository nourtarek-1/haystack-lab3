// recovery_test.go
package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Delete should still hold after the store is closed and reopened.
func TestDeleteSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vol_test.dat")

	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := s.Save(5001, 0, 11, []byte("keep me")); err != nil {
		t.Fatalf("Save 5001: %v", err)
	}
	if err := s.Save(5002, 0, 22, []byte("delete me")); err != nil {
		t.Fatalf("Save 5002: %v", err)
	}
	if ok, err := s.Delete(5002, 0); err != nil || !ok {
		t.Fatalf("Delete 5002: ok=%v, err=%v", ok, err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen. The index is rebuilt from the file alone.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()

	// The kept photo should still be there.
	got, ok, err := s2.Get(5001, 0)
	if err != nil || !ok || !bytes.Equal(got, []byte("keep me")) {
		t.Fatalf("5001 after restart: got %q, ok=%v, err=%v", got, ok, err)
	}

	// The deleted photo should still be gone.
	_, ok, err = s2.Get(5002, 0)
	if err != nil || ok {
		t.Fatalf("5002 after restart: ok=%v, err=%v, want not found", ok, err)
	}
}

// A damaged record at the end of the file should be cut off on restart,
// and new photos should still be saved and found afterward.
func TestRecoverFromTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vol_test.dat")

	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := s.Save(5001, 0, 11, []byte("safe photo")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Simulate a crash: append a few junk bytes, as if a write was cut short.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open for damage: %v", err)
	}
	if _, err := f.Write([]byte{0x01, 0x02, 0x03}); err != nil {
		t.Fatalf("write damage: %v", err)
	}
	f.Close()

	// Reopen. The junk should be removed, and the good photo kept.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("reopen after damage: %v", err)
	}
	defer s2.Close()

	got, ok, err := s2.Get(5001, 0)
	if err != nil || !ok || !bytes.Equal(got, []byte("safe photo")) {
		t.Fatalf("5001 after damage: got %q, ok=%v, err=%v", got, ok, err)
	}

	// A new photo should be saved after the cut-off point and still be readable.
	if err := s2.Save(5003, 0, 33, []byte("new photo")); err != nil {
		t.Fatalf("Save after damage: %v", err)
	}
	got, ok, err = s2.Get(5003, 0)
	if err != nil || !ok || !bytes.Equal(got, []byte("new photo")) {
		t.Fatalf("5003 after damage: got %q, ok=%v, err=%v", got, ok, err)
	}
}

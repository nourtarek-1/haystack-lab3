// index_test.go
package needlemap

import "testing"

func TestPutAndGet(t *testing.T) {
	idx := New()

	thumb := Key{ID: 5001, Variant: 0}
	full := Key{ID: 5001, Variant: 1}
	idx.Put(thumb, Location{Offset: 0, Size: 20})
	idx.Put(full, Location{Offset: 20, Size: 300})

	// Both sizes of photo 5001 should be found, with the right positions.
	loc, ok := idx.Get(thumb)
	if !ok || loc.Offset != 0 || loc.Size != 20 {
		t.Fatalf("thumb: got %+v, ok=%v", loc, ok)
	}
	loc, ok = idx.Get(full)
	if !ok || loc.Offset != 20 || loc.Size != 300 {
		t.Fatalf("full: got %+v, ok=%v", loc, ok)
	}

	// A photo that was never stored should not be found.
	if _, ok := idx.Get(Key{ID: 9999, Variant: 0}); ok {
		t.Fatal("photo 9999 should not exist")
	}
}

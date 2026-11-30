package volume

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriterAppendOffsets(t *testing.T) {
	// A temporary folder, deleted automatically after the test.
	path := filepath.Join(t.TempDir(), "vol_test.dat")

	w, err := OpenWriter(path)
	if err != nil {
		t.Fatalf("OpenWriter: %v", err)
	}
	defer w.Close()

	photos := [][]byte{
		[]byte("first photo"),
		[]byte("second photo, a bit longer"),
		[]byte("third"),
	}

	var expectedStart int64 = 0
	for i, p := range photos {
		h := Header{Key: uint64(5001 + i), Variant: 0, Cookie: 42}

		start, err := w.Append(h, p)
		if err != nil {
			t.Fatalf("Append %d: %v", i, err)
		}

		// Each photo should start exactly where the previous one ended.
		if start != expectedStart {
			t.Fatalf("photo %d starts at %d, want %d", i, start, expectedStart)
		}

		// Move the expected start past this photo's full record.
		expectedStart += int64(len(Encode(h, p)))
	}

	// The file should be exactly as long as all the records together.
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.Size() != expectedStart {
		t.Fatalf("file size %d, want %d", st.Size(), expectedStart)
	}
}
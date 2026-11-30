// writer.go
package volume

import "os"

// Writer adds photos to the end of one volume file.
type Writer struct {
	f      *os.File // the open volume file
	path   string   // the file's path, used for truncate and delete flags
	offset int64    // where the next photo will start
}

// OpenWriter opens the volume file at path, creating it if needed.
func OpenWriter(path string) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Writer{f: f, path: path, offset: st.Size()}, nil
}

// Append writes one photo at the end and returns where it starts.
func (w *Writer) Append(h Header, payload []byte) (int64, error) {
	rec := Encode(h, payload)
	start := w.offset
	if _, err := w.f.Write(rec); err != nil {
		_ = truncateFile(w.path, start) // remove any partial record
		return 0, err
	}
	if err := w.f.Sync(); err != nil {
		return 0, err
	}
	w.offset += int64(len(rec))
	return start, nil
}

// truncateFile cuts the file at path back to size bytes.
// It opens its own handle without append mode, because Windows won't
// let an append-mode handle change the file's length.
func truncateFile(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := f.Truncate(size); err != nil {
		return err
	}
	return f.Sync()
}

// Truncate cuts the file back to size bytes and moves the write position there.
// Recovery uses this to remove a damaged record left at the end by a crash.
func (w *Writer) Truncate(size int64) error {
	if err := truncateFile(w.path, size); err != nil {
		return err
	}
	w.offset = size
	return nil
}

// MarkDeleted sets the deleted flag on the needle at offset.
// It opens its own handle without append mode, because append mode
// doesn't allow writing in the middle of the file.
func (w *Writer) MarkDeleted(offset int64) error {
	f, err := os.OpenFile(w.path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	// The flags byte is at position 13 inside each needle header (see needle.go).
	if _, err := f.WriteAt([]byte{FlagDeleted}, offset+13); err != nil {
		return err
	}
	return f.Sync()
}

// Close closes the volume file.
func (w *Writer) Close() error {
	return w.f.Close()
}

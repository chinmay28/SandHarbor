package compress

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
)

// DecompressStream is Decompress for something too large to hold twice. It has
// to give the bytes Decompress gives, and say how many.

func TestDecompressStream_MatchesDecompress(t *testing.T) {
	random := make([]byte, 300_000)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	for name, original := range map[string][]byte{
		"empty":          {},
		"one byte":       {0x42},
		"compressible":   bytes.Repeat([]byte("the same line again\n"), 100_000),
		"incompressible": random,
	} {
		compressed, err := Compress(original)
		if err != nil {
			t.Fatalf("%s: Compress: %v", name, err)
		}

		var out bytes.Buffer
		n, err := DecompressStream(bytes.NewReader(compressed), &out)
		if err != nil {
			t.Fatalf("%s: DecompressStream: %v", name, err)
		}
		if n != int64(len(original)) {
			t.Errorf("%s: reported %d bytes, want %d", name, n, len(original))
		}
		if !bytes.Equal(out.Bytes(), original) {
			t.Errorf("%s: the stream did not decompress to what went in", name)
		}
	}
}

func TestDecompressStream_RefusesInvalidAndTruncatedInput(t *testing.T) {
	var out bytes.Buffer
	if _, err := DecompressStream(bytes.NewReader([]byte("this is not valid zstd data")), &out); err == nil {
		t.Error("decompressing something that is not zstd succeeded")
	}

	compressed, err := Compress(bytes.Repeat([]byte("cut short "), 10_000))
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if _, err := DecompressStream(bytes.NewReader(compressed[:len(compressed)/2]), &out); err == nil {
		t.Error("decompressing half a stream succeeded")
	}
}

// A destination that fails stops the copy and is reported, with the count of
// what did get written.
func TestDecompressStream_ReportsAFailingWriter(t *testing.T) {
	compressed, err := Compress(bytes.Repeat([]byte("more than the writer takes "), 10_000))
	if err != nil {
		t.Fatal(err)
	}
	full := errors.New("disk full")
	w := &limitedWriter{limit: 1000, err: full}

	n, err := DecompressStream(bytes.NewReader(compressed), w)
	if !errors.Is(err, full) {
		t.Errorf("err = %v, want the writer's", err)
	}
	if n != int64(w.written) {
		t.Errorf("reported %d bytes written, the writer took %d", n, w.written)
	}
}

// limitedWriter accepts limit bytes and then fails with err.
type limitedWriter struct {
	limit, written int
	err            error
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.written+len(p) > w.limit {
		n := w.limit - w.written
		w.written = w.limit
		return n, w.err
	}
	w.written += len(p)
	return len(p), nil
}

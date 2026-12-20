package vault

import (
	"bytes"
	"context"
	"mime"
	"strings"
	"testing"
)

// transportStream is n packets of an MPEG transport stream: the sync byte
// and a header at the start of each, and nothing a player could use.
func transportStream(n int) []byte {
	out := make([]byte, 0, n*188)
	for i := 0; i < n; i++ {
		p := bytes.Repeat([]byte{0xff}, 188)
		p[0], p[1], p[2], p[3] = 0x47, 0x1f, 0xff, 0x10
		out = append(out, p...)
	}
	return out
}

// A transport stream is known by its bytes, whatever it is called and
// whatever the machine's table of types makes of ".ts"; a file that is not
// one is never called one on the strength of its name.
func TestDetectMIMEKnowsATransportStreamByItsBytes(t *testing.T) {
	// A machine whose table calls an extension a transport stream, as some
	// call ".ts". A made-up extension, since the table is the process's.
	if err := mime.AddExtensionType(".sandstream", "video/MP2T"); err != nil {
		t.Fatal(err)
	}
	stream := transportStream(4)
	source := []byte("export const answer: number = 42\n")

	for _, name := range []string{"Film (2019).ts", "FILM.TS", "recording.m2ts", "film.sandstream", "film", "notes.txt"} {
		if got := DetectMIME(name, stream); got != "video/mp2t" {
			t.Errorf("a transport stream named %q is %q, want video/mp2t", name, got)
		}
	}
	for _, name := range []string{"main.ts", "main.sandstream"} {
		got := DetectMIME(name, source)
		if isStreamType(got) || strings.HasPrefix(got, "video/") {
			t.Errorf("a source file named %q is %q: a video", name, got)
		}
	}
	// A table that calls the extension a stream, and bytes that are text.
	if got := DetectMIME("main.sandstream", source); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("text the table calls a stream is %q, want what its bytes say", got)
	}
	// With no bytes to go by, the name is all there is.
	if got := DetectMIME("film.sandstream", nil); !isStreamType(got) {
		t.Errorf("a name with no bytes is %q, want the table's answer", got)
	}
	// Everything else is as it was.
	if got := DetectMIME("photo.png", []byte("\x89PNG\r\n\x1a\n")); got != "image/png" {
		t.Errorf("photo.png is %q", got)
	}
	if got := DetectMIME("mystery", []byte("%PDF-1.7")); got != "application/pdf" {
		t.Errorf("an unnamed PDF is %q", got)
	}
}

// Stored either way — whole, or as a stream of any length — a film kept as
// a transport stream is a video in the index, and so in everything that
// asks the index what a file is.
func TestAStoredTransportStreamIsAVideo(t *testing.T) {
	v, _ := newTestVault(t, 3)
	ctx := context.Background()
	stream := transportStream(64)

	whole, _, err := v.Upload(ctx, MainScope, "/", "Whole (2019).ts", stream, UploadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	streamed, _, err := v.UploadStream(ctx, MainScope, "/", "Streamed (2019).ts", bytes.NewReader(stream), UploadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := v.Upload(ctx, MainScope, "/", "main.ts", []byte("export const answer = 42\n"), UploadOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range []*Entry{whole, streamed} {
		if e.MIME != "video/mp2t" || !IsVideo(e) {
			t.Errorf("%s is stored as %q, want video/mp2t", e.Name, e.MIME)
		}
	}
	if isStreamType(source.MIME) {
		t.Errorf("%s is stored as %q", source.Name, source.MIME)
	}
}

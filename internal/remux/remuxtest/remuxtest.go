// Package remuxtest makes real films to convert, with the machine's own
// ffmpeg, for tests of converting one.
package remuxtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
)

// HLSFilm is a film as a portal serves it and a downloader keeps it: the
// segments of an HLS playlist joined end to end into one transport stream.
//
// It runs six seconds, in three segments: H.264 picture and two AAC
// soundtracks, English then French, each named by the stream itself — and
// AAC in the form a transport stream carries it, which is not the form
// Matroska does. A test is skipped when ffmpeg, the path to which is given,
// cannot make it.
func HLSFilm(t testing.TB, ffmpeg string) []byte {
	t.Helper()
	dir := t.TempDir()
	out, err := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=d=6:s=320x180:r=24",
		"-f", "lavfi", "-i", "sine=d=6:f=440",
		"-f", "lavfi", "-i", "sine=d=6:f=880",
		"-map", "0:v", "-map", "1:a", "-map", "2:a",
		"-c:v", "libx264", "-g", "24", "-c:a", "aac",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fra",
		"-f", "hls", "-hls_time", "2", "-hls_list_size", "0",
		"-hls_segment_filename", filepath.Join(dir, "seg%03d.ts"), filepath.Join(dir, "film.m3u8")).CombinedOutput()
	if err != nil {
		t.Skipf("this ffmpeg cannot make the fixture: %v: %s", err, out)
	}
	names, _ := filepath.Glob(filepath.Join(dir, "seg*.ts"))
	sort.Strings(names)
	if len(names) < 2 {
		t.Fatalf("the fixture is %d segments, want a film joined from several", len(names))
	}
	var ts []byte
	for _, name := range names {
		segment, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		ts = append(ts, segment...)
	}
	return ts
}

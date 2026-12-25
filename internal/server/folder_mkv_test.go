package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/mpegts"
	"github.com/chinmay28/SandHarbor/internal/mpegts/mpegtstest"
	"github.com/chinmay28/SandHarbor/internal/remux"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

func TestLikelyStreamTellsAFilmFromASourceFile(t *testing.T) {
	const film = 4 << 30
	for _, c := range []struct {
		name, mime string
		size       int64
		want       bool
	}{
		// Stored as a stream: its bytes were one, whatever it is called.
		{"Film.ts", mpegts.Type, film, true},
		{"recording.bin", mpegts.Type + "; charset=binary", 10, true},
		// Stored before streams were told by their bytes.
		{"Film.ts", "text/vnd.trolltech.linguist; charset=utf-8", film, true},
		{"clip.M2TS", "application/octet-stream", 2 << 20, true},
		{"Film.ts", "", film, true},
		// Source code, and other things that are not streams.
		{"main.ts", "text/vnd.trolltech.linguist; charset=utf-8", 4096, false},
		{"main.ts", "", 0, false},
		{"Film.ts", "video/mp4", film, false},
		{"Film.mkv", "video/x-matroska", film, false},
		{"notes.txt", "application/octet-stream", film, false},
	} {
		entry := &vault.Entry{Name: c.name, MIME: c.mime, Size: c.size}
		if got := likelyStream(entry); got != c.want {
			t.Errorf("%s (%q, %d bytes) = %t, want %t", c.name, c.mime, c.size, got, c.want)
		}
	}
}

func TestStreamsUnderPicksAFoldersStreams(t *testing.T) {
	file := func(dir, name, mime string) *vault.Entry {
		return &vault.Entry{ID: dir + "/" + name, Dir: dir, Name: name, MIME: mime, Size: 1}
	}
	entries := []*vault.Entry{
		file("/films", "Two.ts", mpegts.Type),
		file("/films", "One.ts", mpegts.Type),
		file("/films", "notes.txt", "text/plain"),
		// Its MKV is already beside it, under whatever case.
		file("/films", "Done.ts", mpegts.Type),
		file("/films", "done.MKV", "video/x-matroska"),
		file("/films/more", "Three.ts", mpegts.Type),
		// The same name in another folder takes nothing.
		file("/films/more", "One.mkv", "video/x-matroska"),
		file("/films/more", "Kept.ts", mpegts.Type),
		file("/films/more", "Kept.mkv", "video/x-matroska"),
	}
	paths := func(picked []*vault.Entry) string {
		var out []string
		for _, e := range picked {
			out = append(out, e.Path())
		}
		return strings.Join(out, " ")
	}

	here, taken := streamsUnder(entries, "/films", false)
	if got := paths(here); got != "/films/One.ts /films/Two.ts" || taken != 1 {
		t.Errorf("this folder = %q with %d taken, want its two streams in order and 1 taken", got, taken)
	}
	all, taken := streamsUnder(entries, "/films", true)
	if got := paths(all); got != "/films/One.ts /films/Two.ts /films/more/Three.ts" || taken != 2 {
		t.Errorf("and below = %q with %d taken, want the three streams and 2 taken", got, taken)
	}
	if none, taken := streamsUnder(entries[2:3], "/films", true); len(none) != 0 || taken != 0 {
		t.Errorf("a folder of notes = %v with %d taken, want nothing", none, taken)
	}
}

// A folder's streams are counted before anything is asked of it, and the
// count is what the organizer's menu offers the conversion by.
func TestAFoldersStreamsAreCountedBeforeConverting(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	fakeRemuxTools(t, oneMinuteFilm, "")
	c.mkdir("/films")
	c.mkdir("/films/more")
	c.mkdir("/notes")
	stream := func(n int) []byte {
		return append(append([]byte(nil), minuteStream...), mpegtstest.Packet(n, -1)...)
	}
	c.upload("One.ts", "/films", stream(1))
	c.upload("Two.ts", "/films", stream(2))
	c.upload("Two.mkv", "/films", []byte("made earlier"))
	c.upload("Three.ts", "/films/more", stream(3))
	c.upload("main.ts", "/notes", []byte("export const one = 1\n"))

	count := func(plan map[string]any, key string) (streams, taken int) {
		n := plan[key].(map[string]any)
		return int(n["streams"].(float64)), int(n["taken"].(float64))
	}
	w, plan := c.json(http.MethodGet, "/api/folders/mkv?path=/films", nil)
	if w.Code != http.StatusOK || plan["available"] != true {
		t.Fatalf("plan = %d %v", w.Code, plan)
	}
	if streams, taken := count(plan, "here"); streams != 1 || taken != 1 {
		t.Errorf("here = %d streams, %d taken, want 1 and 1", streams, taken)
	}
	if streams, taken := count(plan, "all"); streams != 2 || taken != 1 {
		t.Errorf("all = %d streams, %d taken, want 2 and 1", streams, taken)
	}
	if bytes := plan["here"].(map[string]any)["bytes"].(float64); int(bytes) != len(stream(1)) {
		t.Errorf("here = %v bytes, want the one stream's %d", bytes, len(stream(1)))
	}

	// A folder with nothing to convert says so, and is refused if asked.
	_, plan = c.json(http.MethodGet, "/api/folders/mkv?path=/notes", nil)
	if streams, _ := count(plan, "all"); streams != 0 {
		t.Errorf("a folder of source files counts %d streams, want none", streams)
	}
	if w, body := c.json(http.MethodPost, "/api/folders/mkv", map[string]any{"path": "/notes", "deep": true}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("converting it = %d %v, want 422", w.Code, body)
	}
	if w, _ := c.json(http.MethodGet, "/api/folders/mkv?path=/nowhere", nil); w.Code != http.StatusNotFound {
		t.Errorf("a folder that is not there = %d, want 404", w.Code)
	}

	// And a machine with no ffmpeg says that, and converts nothing.
	withRemuxTools(t, remux.Tools{}, os.ErrNotExist)
	if _, plan := c.json(http.MethodGet, "/api/folders/mkv?path=/films", nil); plan["available"] != false || plan["reason"] == "" {
		t.Errorf("with no ffmpeg the plan = %v, want it unavailable with a reason", plan)
	}
	if w, _ := c.json(http.MethodPost, "/api/folders/mkv", map[string]any{"path": "/films"}); w.Code != http.StatusNotImplemented {
		t.Errorf("with no ffmpeg converting = %d, want 501", w.Code)
	}
}

// Converting a folder queues its streams and they run one after another,
// each MKV taking its stream's place; what is not a stream is left alone.
func TestConvertingAFolderConvertsEachOfItsStreams(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	gate := filepath.Join(t.TempDir(), "go")
	fakeRemuxTools(t, oneMinuteFilm, gate)
	c.mkdir("/films")
	c.mkdir("/films/more")
	for i, name := range []string{"One.ts", "Two.ts", "Done.ts"} {
		c.upload(name, "/films", append(append([]byte(nil), minuteStream...), mpegtstest.Packet(i+1, -1)...))
	}
	c.upload("Done.mkv", "/films", []byte("made earlier"))
	c.upload("notes.txt", "/films", []byte("a note"))
	c.upload("Three.ts", "/films/more", append(append([]byte(nil), minuteStream...), mpegtstest.Packet(9, -1)...))

	ask := func(deep bool) (int, map[string]any) {
		w, body := c.json(http.MethodPost, "/api/folders/mkv", map[string]any{"path": "/films", "deep": deep})
		return w.Code, body
	}
	code, status := ask(false)
	if code != http.StatusAccepted || status["queued"] != float64(2) || status["taken"] != float64(1) {
		t.Fatalf("converting the folder = %d %v, want 2 queued and 1 taken", code, status)
	}
	// Asked again, nothing is queued twice — whether it is waiting or has
	// had its turn by now.
	if code, status := ask(false); code != http.StatusOK || status["queued"] != float64(0) {
		t.Errorf("asked again = %d with %v queued, want 200 and none", code, status["queued"])
	}
	// And the folders below add only what is below.
	if code, status := ask(true); code != http.StatusAccepted || status["queued"] != float64(1) {
		t.Errorf("with the folders below = %d with %v queued, want 202 and the one more", code, status["queued"])
	}

	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	final := c.waitForMkvIdle()
	if got := c.filesIn("/films"); got != "Done.mkv, Done.ts, One.mkv, Two.mkv, notes.txt" {
		t.Errorf("the folder holds %q", got)
	}
	if got := c.filesIn("/films/more"); got != "Three.mkv" {
		t.Errorf("the folder below holds %q, want its MKV", got)
	}
	recent := final["recent"].([]any)
	if len(recent) != 3 || recent[2].(map[string]any)["file"] != "/films/One.ts" {
		t.Errorf("recent = %v, want the three, the first in path order first to run", recent)
	}
}

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/mpegts/mpegtstest"
	"github.com/chinmay28/SandHarbor/internal/remux"
	"github.com/chinmay28/SandHarbor/internal/remux/remuxtest"
)

func TestSameFilmHoldsTheMKVAgainstTheStream(t *testing.T) {
	plan := remux.Plan{Video: 1, Audio: 2, Subtitles: 1}
	film := 100 * time.Minute
	whole := remux.Made{Duration: film, Video: 1, Audio: 2, Subtitles: 1}

	for _, c := range []struct {
		name    string
		made    remux.Made
		ran     time.Duration
		clocked bool
		want    string // what the refusal says, or empty for the same film
	}{
		{"the same film", whole, film, true, ""},
		// A second or two at either end is how the two are measured.
		{"a little longer", remux.Made{Duration: film + 3*time.Second, Video: 1, Audio: 2, Subtitles: 1}, film, true, ""},
		{"a little shorter", remux.Made{Duration: film - 20*time.Second, Video: 1, Audio: 2, Subtitles: 1}, film, true, ""},
		{"a short film, a second out", remux.Made{Duration: 5 * time.Second, Video: 1, Audio: 2, Subtitles: 1}, 6 * time.Second, true, ""},

		{"the last ten minutes missing", remux.Made{Duration: film - 10*time.Minute, Video: 1, Audio: 2, Subtitles: 1}, film, true, "runs 1h30m0s where the stream runs 1h40m0s"},
		{"only its last piece", remux.Made{Duration: 6 * time.Second, Video: 1, Audio: 2, Subtitles: 1}, film, true, "runs 6s where"},
		{"twice the length", remux.Made{Duration: 2 * film, Video: 1, Audio: 2, Subtitles: 1}, film, true, "runs 3h20m0s where"},
		{"a soundtrack missing", remux.Made{Duration: film, Video: 1, Audio: 1, Subtitles: 1}, film, true, "1 video, 1 audio and 1 subtitle tracks where the stream has 1 video, 2 audio and 1 subtitle tracks"},
		{"a track too many", remux.Made{Duration: film, Video: 2, Audio: 2, Subtitles: 1}, film, true, "2 video"},
		{"no running time in the file", remux.Made{Video: 1, Audio: 2, Subtitles: 1}, film, true, "does not say how long"},
		{"no clock in the stream", whole, 0, false, "no clock"},
	} {
		err := sameFilm(plan, c.made, c.ran, c.clocked)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.want != "" && err == nil:
			t.Errorf("%s: taken for the same film", c.name)
		case c.want != "" && !strings.Contains(err.Error(), c.want):
			t.Errorf("%s: refused with %q, want it to say %q", c.name, err, c.want)
		}
	}
}

// fakeRemuxTools stands in for ffmpeg and ffprobe with two scripts: an
// ffprobe that answers every question with the JSON given, and an ffmpeg
// that reads its input to the end and writes a file. With hold, ffmpeg waits
// for the file it names to exist before it finishes, so a test can keep a
// run going for as long as it wants one.
func fakeRemuxTools(t *testing.T, probeJSON, hold string) {
	t.Helper()
	dir := t.TempDir()
	probe := filepath.Join(dir, "ffprobe")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	wait := ""
	if hold != "" {
		wait = fmt.Sprintf("while [ ! -e '%s' ]; do sleep 0.02; done\n", hold)
	}
	if err := os.WriteFile(probe, []byte("#!/bin/sh\ncat >/dev/null\necho '"+probeJSON+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\ncat >/dev/null\n"+wait+"for last; do :; done\necho a film > \"$last\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withRemuxTools(t, remux.Tools{FFmpeg: ffmpeg, FFprobe: probe}, nil)
}

// oneMinuteFilm is what a fake ffprobe says of a film with one track of each
// kind that runs a minute — which is how long minuteStream's clock runs.
const oneMinuteFilm = `{"streams":[{"index":0,"id":"0x100","codec_type":"video","codec_name":"h264"},` +
	`{"index":1,"id":"0x101","codec_type":"audio","codec_name":"aac"}],"format":{"duration":"60.000"}}`

var minuteStream = mpegtstest.Running(time.Minute)

// waitForMkvIdle polls until nothing is being converted and nothing is
// waiting to be, and returns the status as it then is.
func (c *testClient) waitForMkvIdle() map[string]any {
	c.t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		_, status := c.json(http.MethodGet, "/api/mkv", nil)
		if status["running"] != true && len(status["queue"].([]any)) == 0 {
			return status
		}
	}
	c.t.Fatal("the conversions did not finish")
	return nil
}

// filesIn names the files in a folder, sorted, as one string.
func (c *testClient) filesIn(dir string) string {
	c.t.Helper()
	_, listing := c.json(http.MethodGet, "/api/files?path="+dir, nil)
	var names []string
	for _, f := range listing["files"].([]any) {
		names = append(names, f.(map[string]any)["name"].(string))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// The whole of it, with the real ffmpeg where there is one: a film saved
// from HLS goes in as a ".ts", and what is in the folder afterwards is the
// same film as an MKV, in its place.
func TestConvertingATransportStreamReplacesIt(t *testing.T) {
	tools, err := remux.Find()
	if err != nil {
		t.Skip("no ffmpeg on this machine")
	}
	ts := remuxtest.HLSFilm(t, tools.FFmpeg)

	c := newTestClient(t)
	c.setup("pw", 3)
	c.json(http.MethodPost, "/api/folders", map[string]any{"path": "/films"})
	stored := c.upload("A Film (2019).ts", "/films", ts)
	id := stored["id"].(string)
	if stored["mime"] != "video/mp2t" {
		t.Errorf("the stream was stored as %v, want video/mp2t", stored["mime"])
	}
	v, _ := c.server.Vault()
	before, err := v.Entry(id)
	if err != nil {
		t.Fatal(err)
	}

	if w, body := c.json(http.MethodPost, "/api/files/"+id+"/mkv", nil); w.Code != http.StatusAccepted {
		t.Fatalf("start = %d %v", w.Code, body)
	}
	status := c.waitForMkv()
	if msg, _ := status["error"].(string); msg != "" {
		t.Fatalf("the conversion failed: %s", msg)
	}
	result, _ := status["result"].(map[string]any)
	if result == nil || result["name"] != "A Film (2019).mkv" || result["dir"] != "/films" {
		t.Fatalf("result = %v", result)
	}
	if result["stream"] != true || result["replaced"] != true || result["kept"] != nil {
		t.Errorf("result = %v, want a stream, replaced", result)
	}
	if result["video"] != 1.0 || result["audio"] != 2.0 {
		t.Errorf("tracks = %v video, %v audio; want 1 and 2", result["video"], result["audio"])
	}

	// The MKV is there and the stream is not, and the film is as old as it
	// was: it arrived when the stream did.
	if got := c.filesIn("/films"); got != "A Film (2019).mkv" {
		t.Errorf("the folder holds %q, want only the MKV", got)
	}
	if _, err := v.Entry(id); err == nil {
		t.Error("the stream is still in the index")
	}
	made, err := v.Entry(result["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if !made.ModifiedAt.Equal(before.ModifiedAt) {
		t.Errorf("the MKV is dated %v, want the stream's %v", made.ModifiedAt, before.ModifiedAt)
	}

	// And it is the film: Matroska, six seconds, both soundtracks in their
	// languages.
	got := c.do(http.MethodGet, "/api/files/"+made.ID+"/content", nil, "")
	out := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(out, got.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := exec.Command(tools.FFprobe, "-v", "error", "-show_entries",
		"format=format_name,duration:stream=codec_name:stream_tags=language", "-of", "json", out).Output()
	if err != nil {
		t.Fatalf("ffprobe of the stored file: %v", err)
	}
	var doc struct {
		Format struct {
			Name     string `json:"format_name"`
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Codec string            `json:"codec_name"`
			Tags  map[string]string `json:"tags"`
		} `json:"streams"`
	}
	json.Unmarshal(raw, &doc)
	var tracks []string
	for _, s := range doc.Streams {
		tracks = append(tracks, s.Codec+":"+s.Tags["language"])
	}
	if !strings.Contains(doc.Format.Name, "matroska") || !strings.HasPrefix(doc.Format.Duration, "6.") ||
		strings.Join(tracks, " ") != "h264: aac:eng aac:fra" {
		t.Errorf("stored file: %+v with tracks %v; want Matroska, about 6 seconds, H.264 and English and French AAC", doc.Format, tracks)
	}

	// What became of it is on the list of the last conversions, and nothing
	// is left on disk beside the vault.
	_, after := c.json(http.MethodGet, "/api/mkv", nil)
	recent := after["recent"].([]any)
	if len(recent) != 1 || recent[0].(map[string]any)["replaced"] != true || recent[0].(map[string]any)["file"] != "/films/A Film (2019).ts" {
		t.Errorf("recent = %v, want the one conversion, replaced", recent)
	}
	if left := spoolsLeft(c); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// A file named like a stream that is not one is not converted, and a stream
// that is not named like one is.
func TestAStreamIsToldByItsBytesWhenConverting(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	fakeRemuxTools(t, oneMinuteFilm, "")

	source := c.upload("main.ts", "/", []byte("export const answer: number = 42\n"))["id"].(string)
	if w, body := c.json(http.MethodPost, "/api/files/"+source+"/mkv", nil); w.Code != http.StatusUnprocessableEntity || body["code"] != "NOT_CONVERTIBLE" {
		t.Errorf("a TypeScript file = %d %v, want 422 NOT_CONVERTIBLE", w.Code, body)
	}

	recording := c.upload("recording.bin", "/", minuteStream)["id"].(string)
	if w, body := c.json(http.MethodPost, "/api/files/"+recording+"/mkv", nil); w.Code != http.StatusAccepted {
		t.Fatalf("a stream under another name = %d %v, want it started", w.Code, body)
	}
	c.waitForMkvIdle()
	if got := c.filesIn("/"); got != "main.ts, recording.mkv" {
		t.Errorf("the folder holds %q, want the source file and the stream's MKV", got)
	}
}

// A file that came out of ffmpeg as something other than the film that went
// in is not stored, and the stream is left exactly as it was.
func TestAStreamIsKeptWhenItsMKVIsNotTheSameFilm(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	// The stream's clock runs a minute; the file says five seconds.
	fakeRemuxTools(t, strings.Replace(oneMinuteFilm, `"60.000"`, `"5.000"`, 1), "")

	id := c.upload("Film.ts", "/", minuteStream)["id"].(string)
	if w, body := c.json(http.MethodPost, "/api/files/"+id+"/mkv", nil); w.Code != http.StatusAccepted {
		t.Fatalf("start = %d %v", w.Code, body)
	}
	status := c.waitForMkv()
	msg, _ := status["error"].(string)
	if status["result"] != nil || !strings.Contains(msg, "runs 5s where the stream runs 1m0s") || !strings.Contains(msg, "Nothing was stored") {
		t.Errorf("ended as %v, want a refusal that names the two running times", status)
	}
	if got := c.filesIn("/"); got != "Film.ts" {
		t.Errorf("the folder holds %q, want the stream alone", got)
	}
	v, _ := c.server.Vault()
	if _, err := v.Entry(id); err != nil {
		t.Errorf("the stream is no longer the file it was: %v", err)
	}
	if left := spoolsLeft(c); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// A stream with a track Matroska cannot hold is converted, and kept: the
// MKV is that much less than the stream.
func TestAStreamWithATrackAnMKVCannotHoldIsKeptBesideIt(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	fakeRemuxTools(t, `{"streams":[{"index":0,"id":"0x100","codec_type":"video","codec_name":"h264"},`+
		`{"index":1,"id":"0x102","codec_type":"subtitle","codec_name":"dvb_teletext"}],"format":{"duration":"60.000"}}`, "")

	id := c.upload("News 2026-12-20 21.30.ts", "/", minuteStream)["id"].(string)
	// What the fake ffprobe says of the file made is what it says of the
	// stream, teletext and all, so the tracks would not match; the point
	// here is what is done about a track that was left out.
	if w, body := c.json(http.MethodPost, "/api/files/"+id+"/mkv", nil); w.Code != http.StatusAccepted {
		t.Fatalf("start = %d %v", w.Code, body)
	}
	status := c.waitForMkv()
	msg, _ := status["error"].(string)
	if !strings.Contains(msg, "1 video, 0 audio and 1 subtitle tracks where the stream has 1 video, 0 audio and 0 subtitle tracks") {
		t.Fatalf("ended as %v, want the fake's extra track noticed", status)
	}

	// With a file that holds what was asked for: stored, and the stream kept.
	fakeRemuxTools(t, `{"streams":[{"index":0,"id":"0x100","codec_type":"video","codec_name":"h264"}],"format":{"duration":"60.000"}}`, "")
	// The probe of the stream has to find the teletext, and the inspection
	// of the file must not: one script cannot say both, so the plan is made
	// here as the job makes it.
	plan, err := remux.Args([]remux.Stream{
		{Index: 0, PID: 0x100, Kind: "video", Codec: "h264"},
		{Index: 1, PID: 0x102, Kind: "subtitle", Codec: "dvb_teletext"},
	}, nil, "", "/dev/null")
	if err != nil || plan.Lost != 1 {
		t.Fatalf("plan = %+v, %v; want the teletext lost", plan, err)
	}
	v, _ := c.server.Vault()
	entry, _ := v.Entry(id)
	job := &mkvJob{s: c.server, v: v, entry: entry}
	result := &mkvResult{}
	job.replace(t.Context(), plan, result)
	if result.Replaced || !strings.Contains(result.Kept, "cannot hold") {
		t.Errorf("result = %+v, want the stream kept and why", result)
	}
	if _, err := v.Entry(id); err != nil {
		t.Errorf("the stream was removed: %v", err)
	}

	// And with nothing lost, the same call removes it.
	result = &mkvResult{}
	job.replace(t.Context(), remux.Plan{Video: 1}, result)
	if !result.Replaced || result.Kept != "" {
		t.Errorf("result = %+v, want the stream replaced", result)
	}
	if _, err := v.Entry(id); err == nil {
		t.Error("the stream is still there")
	}
}

// One conversion runs at a time, and the ones asked for meanwhile wait their
// turn and then have it. Stopping stops the lot.
func TestConversionsWaitTheirTurn(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	gate := filepath.Join(t.TempDir(), "go")
	fakeRemuxTools(t, oneMinuteFilm, gate)

	var ids []string
	for _, name := range []string{"One.ts", "Two.ts", "Three.ts"} {
		// Each a different film, or the vault would store them as one.
		ids = append(ids, c.upload(name, "/", append(append([]byte(nil), minuteStream...), mpegtstest.Packet(len(ids)+1, -1)...))["id"].(string))
	}
	start := func(id string) (int, map[string]any) {
		w, body := c.json(http.MethodPost, "/api/files/"+id+"/mkv", nil)
		return w.Code, body
	}
	queued := func(status map[string]any) string {
		var files []string
		for _, q := range status["queue"].([]any) {
			files = append(files, q.(map[string]any)["file"].(string))
		}
		return strings.Join(files, " ")
	}

	if code, status := start(ids[0]); code != http.StatusAccepted || status["scope"] != ids[0] || status["running"] != true {
		t.Fatalf("the first = %d %v, want it running", code, status)
	}
	if code, status := start(ids[1]); code != http.StatusAccepted || status["scope"] != ids[0] || queued(status) != "/Two.ts" {
		t.Fatalf("the second = %d %v, want it queued behind the first", code, status)
	}
	if code, status := start(ids[2]); code != http.StatusAccepted || queued(status) != "/Two.ts /Three.ts" {
		t.Fatalf("the third = %d %v, want it queued behind the second", code, status)
	}
	// Asked for again, a file running or waiting is neither started nor
	// queued twice.
	for _, id := range ids {
		if code, status := start(id); code != http.StatusOK || queued(status) != "/Two.ts /Three.ts" {
			t.Errorf("asked again = %d with %q waiting, want 200 and the queue as it was", code, queued(status))
		}
	}

	// Let them through: each runs when the one before it is done.
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	status := c.waitForMkvIdle()
	if got := c.filesIn("/"); got != "One.mkv, Three.mkv, Two.mkv" {
		t.Errorf("the folder holds %q, want the three MKVs", got)
	}
	recent := status["recent"].([]any)
	if len(recent) != 3 || recent[0].(map[string]any)["file"] != "/Three.ts" || recent[2].(map[string]any)["file"] != "/One.ts" {
		t.Errorf("recent = %v, want the three in the order they ran, newest first", recent)
	}
}

func TestStoppingAConversionEmptiesTheQueue(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	fakeRemuxTools(t, oneMinuteFilm, filepath.Join(t.TempDir(), "never"))

	one := c.upload("One.ts", "/", minuteStream)["id"].(string)
	two := c.upload("Two.ts", "/", append(append([]byte(nil), minuteStream...), mpegtstest.Packet(2, -1)...))["id"].(string)
	c.json(http.MethodPost, "/api/files/"+one+"/mkv", nil)
	if w, status := c.json(http.MethodPost, "/api/files/"+two+"/mkv", nil); w.Code != http.StatusAccepted || len(status["queue"].([]any)) != 1 {
		t.Fatalf("the second = %d %v, want it queued", w.Code, status)
	}

	if w, _ := c.json(http.MethodDelete, "/api/mkv", nil); w.Code != http.StatusOK {
		t.Fatalf("stop = %d", w.Code)
	}
	status := c.waitForMkvIdle()
	if status["error"] != "the conversion was stopped" {
		t.Errorf("the run ended as %v, want it stopped", status["error"])
	}
	// Nothing ran after it, and both streams are as they were.
	if recent := status["recent"].([]any); len(recent) != 1 {
		t.Errorf("recent = %v, want only the run that was stopped", recent)
	}
	if got := c.filesIn("/"); got != "One.ts, Two.ts" {
		t.Errorf("the folder holds %q, want the two streams", got)
	}
}

// A file whose turn comes when it can no longer be converted is passed over,
// with the reason kept, and the next one has its turn.
func TestAQueuedFileThatCannotBeConvertedIsPassedOver(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	gate := filepath.Join(t.TempDir(), "go")
	fakeRemuxTools(t, oneMinuteFilm, gate)

	var ids []string
	for i, name := range []string{"One.ts", "Two.ts", "Three.ts"} {
		ids = append(ids, c.upload(name, "/", append(append([]byte(nil), minuteStream...), mpegtstest.Packet(i+1, -1)...))["id"].(string))
	}
	for _, id := range ids {
		c.json(http.MethodPost, "/api/files/"+id+"/mkv", nil)
	}
	// While the first runs: the second is removed, and the name the third
	// would make is taken.
	if w := c.do(http.MethodDelete, "/api/files/"+ids[1], nil, ""); w.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", w.Code, w.Body.String())
	}
	c.upload("three.MKV", "/", []byte("made earlier"))

	os.WriteFile(gate, nil, 0o600)
	status := c.waitForMkvIdle()
	if got := c.filesIn("/"); got != "One.mkv, Three.ts, three.MKV" {
		t.Errorf("the folder holds %q", got)
	}
	why := map[string]string{}
	for _, r := range status["recent"].([]any) {
		o := r.(map[string]any)
		why[o["file"].(string)], _ = o["error"].(string)
	}
	if why["/One.ts"] != "" || why["/Two.ts"] == "" || !strings.Contains(why["/Three.ts"], "already in this folder") {
		t.Errorf("outcomes = %v, want the first done and the other two passed over with reasons", why)
	}
}

// With converting on arrival turned on, a stream that a WebDAV share stores
// is converted without being asked — whole or in parts — and nothing else
// that arrives is touched. Turned off, which is how it starts, neither is.
func TestStreamsArrivingOverWebDAVAreConverted(t *testing.T) {
	c := newTestClientOf(t, &Server{WebDAV: true})
	const password = "a perfectly ordinary password"
	c.setup(password, 3)
	fakeRemuxTools(t, oneMinuteFilm, "")

	put := func(name, contentRange string, body []byte) int {
		t.Helper()
		req := httptest.NewRequest("PUT", "/dav/"+url.PathEscape(name), bytes.NewReader(body))
		req.SetBasicAuth("anyone", password)
		if contentRange != "" {
			req.Header.Set("Content-Range", contentRange)
		}
		w := httptest.NewRecorder()
		c.handler.ServeHTTP(w, req)
		return w.Code
	}

	if _, status := c.json(http.MethodGet, "/api/mkv", nil); status["auto"] != false {
		t.Fatalf("a new vault converts on arrival: %v", status)
	}
	if code := put("Before.ts", "", minuteStream); code != http.StatusCreated {
		t.Fatalf("PUT = %d", code)
	}
	if status := c.waitForMkvIdle(); len(status["recent"].([]any)) != 0 {
		t.Errorf("a stream was converted with converting on arrival off: %v", status["recent"])
	}

	if w, status := c.json(http.MethodPut, "/api/mkv/auto", map[string]any{"on": true}); w.Code != http.StatusOK || status["auto"] != true {
		t.Fatalf("turning it on = %d %v", w.Code, status)
	}

	// One whole, one in two parts as a downloader with nowhere to keep a
	// film sends it, and two things that are not streams.
	whole := append(append([]byte(nil), minuteStream...), mpegtstest.Packet(1, -1)...)
	parts := append(append([]byte(nil), minuteStream...), mpegtstest.Packet(2, -1)...)
	half, size := len(parts)/2, len(parts)
	if code := put("Whole (2019).ts", "", whole); code != http.StatusCreated {
		t.Fatalf("PUT = %d", code)
	}
	if code := put("Parts (2020).ts", fmt.Sprintf("bytes 0-%d/%d", half-1, size), parts[:half]); code != http.StatusAccepted {
		t.Fatalf("the first part = %d", code)
	}
	if code := put("Parts (2020).ts", fmt.Sprintf("bytes %d-%d/%d", half, size-1, size), parts[half:]); code != http.StatusCreated && code != http.StatusAccepted {
		t.Fatalf("the last part = %d", code)
	}
	if code := put("main.ts", "", []byte("export const answer = 42\n")); code != http.StatusCreated {
		t.Fatalf("PUT = %d", code)
	}
	if code := put("Already.mkv", "", []byte("a film already")); code != http.StatusCreated {
		t.Fatalf("PUT = %d", code)
	}

	// A file stored in parts may be stored after the request that sent the
	// last of them has been answered.
	for deadline := time.Now().Add(time.Minute); !strings.Contains(c.filesIn("/"), "Parts (2020)"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the file sent in parts was never stored")
		}
	}
	status := c.waitForMkvIdle()
	if got := c.filesIn("/"); got != "Already.mkv, Before.ts, Parts (2020).mkv, Whole (2019).mkv, main.ts" {
		t.Errorf("the folder holds %q", got)
	}
	recent := status["recent"].([]any)
	if len(recent) != 2 {
		t.Fatalf("recent = %v, want the two streams", recent)
	}
	for _, r := range recent {
		if o := r.(map[string]any); o["auto"] != true || o["replaced"] != true {
			t.Errorf("outcome %v, want one the server started itself, replaced", o)
		}
	}

	// Turned off again, the next one stays as it is.
	c.json(http.MethodPut, "/api/mkv/auto", map[string]any{"on": false})
	put("After.ts", "", append(append([]byte(nil), minuteStream...), mpegtstest.Packet(3, -1)...))
	c.waitForMkvIdle()
	if got := c.filesIn("/"); !strings.Contains(got, "After.ts") {
		t.Errorf("the folder holds %q, want After.ts left alone", got)
	}
}

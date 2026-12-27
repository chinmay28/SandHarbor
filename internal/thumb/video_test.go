package thumb

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// testVideo makes a short video with ffmpeg, or skips the test on a machine
// without it. "faststart" off leaves the index at the end of the file, as a
// phone's camera does, which is the case a pipe could not handle.
func testVideo(t *testing.T, seconds string) []byte {
	t.Helper()
	tool, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	path := filepath.Join(t.TempDir(), "clip.mp4")
	out, err := exec.Command(tool, "-nostdin", "-loglevel", "error", "-f", "lavfi",
		"-i", "testsrc=duration="+seconds+":size=320x180:rate=10", "-pix_fmt", "yuv420p", path).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg could not make a test video: %v: %s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestVideoFrameTakesAFrameAndTheLength(t *testing.T) {
	for seconds, want := range map[string]time.Duration{"3": 3 * time.Second, "0.5": 500 * time.Millisecond} {
		frame, length, err := VideoFrame(context.Background(), bytes.NewReader(testVideo(t, seconds)))
		if err != nil {
			t.Fatalf("VideoFrame of a %ss video: %v", seconds, err)
		}
		if b := decodeJPEG(t, frame).Bounds(); b.Dx() != 320 || b.Dy() != 180 {
			t.Errorf("the frame is %d×%d, want 320×180", b.Dx(), b.Dy())
		}
		if length != want {
			t.Errorf("a %ss video is %v long", seconds, length)
		}
		// The frame is a picture like any other, and is drawn small the
		// same way.
		small, err := Draw(context.Background(), frame, "image/jpeg", "frame.jpg", Size)
		if err != nil {
			t.Fatalf("Draw: %v", err)
		}
		if b := decodeJPEG(t, small).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
			t.Errorf("the thumbnail is %d×%d, want 256×144", b.Dx(), b.Dy())
		}
	}
}

func TestVideoFrameOfSomethingElseIsAnError(t *testing.T) {
	if !HasVideoTool() {
		t.Skip("ffmpeg is not installed")
	}
	if _, _, err := VideoFrame(context.Background(), bytes.NewReader([]byte("not a video at all"))); err == nil || errors.Is(err, ErrNoVideoTool) {
		t.Errorf("VideoFrame of nonsense: %v", err)
	}
}

func TestServeOnceServesRangesAtOnePathOnly(t *testing.T) {
	url, stop, err := serveOnce(bytes.NewReader([]byte("0123456789")), 10)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Range", "bytes=2-5")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusPartialContent || string(body) != "2345" {
		t.Errorf("a range: %d %q", res.StatusCode, body)
	}
	// Any other path on the port is nothing.
	res, err = http.Get(url[:len(url)-1] + "x")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("another path: %d", res.StatusCode)
	}
	stop()
	if _, err := http.Get(url); err == nil {
		t.Error("the port is still open after stop")
	}
}

func TestVideoLength(t *testing.T) {
	for notes, want := range map[string]time.Duration{
		"  Duration: 00:00:03.00, start: 0.000000, bitrate: 26 kb/s": 3 * time.Second,
		"  Duration: 01:02:03.45, start":                             time.Hour + 2*time.Minute + 3*time.Second + 450*time.Millisecond,
		"  Duration: N/A, start":                                     0,
		"":                                                           0,
	} {
		if got := videoLength([]byte(notes)); got != want {
			t.Errorf("videoLength(%q) = %v, want %v", notes, got, want)
		}
	}
}

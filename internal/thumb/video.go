package thumb

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// A video's picture is a frame of it, taken by ffmpeg when the machine has
// it. ffmpeg has to seek — an MP4 from a phone keeps its index at the end —
// so it cannot be fed the file down a pipe, and writing the file out for it
// would put a decrypted film on disk. It is given a URL instead: a listener
// on the loopback interface, open for the length of the one command, that
// serves the file in ranges at a path nobody else can guess. ffmpeg then
// reads the index and the one frame, not the film.

// ErrNoVideoTool is returned for a video on a machine without ffmpeg.
var ErrNoVideoTool = errors.New("drawing a video needs ffmpeg, and this machine does not have it")

// videoTimeout bounds one ffmpeg run.
const videoTimeout = time.Minute

// HasVideoTool reports whether this machine can draw a video.
func HasVideoTool() bool {
	_, err := exec.LookPath("ffmpeg")
	return err == nil
}

// VideoFrame takes a frame from near the start of a video and answers with
// it as a JPEG at the video's own size, turned the way the video says it
// should be, and with the video's length where ffmpeg could tell it. Draw
// makes a thumbnail of the frame.
func VideoFrame(ctx context.Context, src io.ReadSeeker) (frame []byte, length time.Duration, err error) {
	tool, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, 0, ErrNoVideoTool
	}
	size, err := src.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, 0, fmt.Errorf("reading the video: %w", err)
	}
	url, stop, err := serveOnce(&lockedReaderAt{src: src}, size)
	if err != nil {
		return nil, 0, err
	}
	defer stop()

	ctx, cancel := context.WithTimeout(ctx, videoTimeout)
	defer cancel()
	// A second in is past the black frame many videos open on. A video
	// shorter than that has no frame there, and is asked for its first.
	var notes []byte
	for _, at := range []string{"1", "0"} {
		var out, msg bytes.Buffer
		cmd := exec.CommandContext(ctx, tool, "-nostdin", "-hide_banner", "-ss", at, "-i", url,
			"-frames:v", "1", "-an", "-f", "image2pipe", "-c:v", "mjpeg", "-q:v", "3", "-")
		cmd.Stdout, cmd.Stderr = &out, &msg
		err = cmd.Run()
		notes = msg.Bytes()
		if err == nil && out.Len() > 0 {
			return out.Bytes(), videoLength(notes), nil
		}
	}
	if err == nil {
		err = errors.New("no frame")
	}
	return nil, 0, fmt.Errorf("ffmpeg could not take a frame of the video: %s", lastLine(notes, err))
}

// lastLine is the last thing ffmpeg said, which is where it says what went
// wrong.
func lastLine(msg []byte, err error) string {
	lines := bytes.Split(bytes.TrimSpace(msg), []byte("\n"))
	if last := bytes.TrimSpace(lines[len(lines)-1]); len(last) > 0 {
		return string(last)
	}
	return err.Error()
}

var videoLengthLine = regexp.MustCompile(`Duration: (\d+):(\d\d):(\d\d)\.(\d\d)`)

// videoLength reads a video's length out of what ffmpeg says about its
// input, or zero if it did not say.
func videoLength(notes []byte) time.Duration {
	m := videoLengthLine.FindSubmatch(notes)
	if m == nil {
		return 0
	}
	part := func(i int) time.Duration {
		n, _ := strconv.Atoi(string(m[i]))
		return time.Duration(n)
	}
	return part(1)*time.Hour + part(2)*time.Minute + part(3)*time.Second + part(4)*10*time.Millisecond
}

// lockedReaderAt reads a ReadSeeker at offsets, one read at a time: ffmpeg
// may ask for two ranges at once.
type lockedReaderAt struct {
	mu  sync.Mutex
	src io.ReadSeeker
}

func (l *lockedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.src.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	return io.ReadFull(l.src, p)
}

// serveOnce serves a file at an unguessable URL on the loopback interface
// until stop is called.
func serveOnce(src io.ReaderAt, size int64) (url string, stop func(), err error) {
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return "", nil, err
	}
	path := "/" + hex.EncodeToString(secret)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("opening a port for ffmpeg to read from: %w", err)
	}
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "", time.Time{}, io.NewSectionReader(src, 0, size))
		}),
	}
	go server.Serve(listener)
	return "http://" + listener.Addr().String() + path, func() { server.Close() }, nil
}

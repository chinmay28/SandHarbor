package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/mpegts"
	"github.com/chinmay28/SandHarbor/internal/remux"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// What is different about converting a film stored as a transport stream.
//
// A ".ts" is what a film becomes when it is saved from a portal that serves
// it as an HLS playlist: the playlist's segments, end to end. It is a whole
// film, with every track the segments carried, in a container made for
// broadcasting rather than keeping. It does not say how long it runs, has no
// index to seek by, and no browser plays it.
//
// So, unlike a disc image, the Matroska file made from one takes its place:
// the stream is removed once the new file is stored. That makes the
// conversion the one job here that destroys something, and it is hedged
// accordingly:
//
//   - What ffmpeg wrote is read back and held against the stream before it
//     is stored: the same tracks, and the same running time as the stream's
//     own clock measured on its way past (mpegts.Meter). A file that fails
//     is not stored, and the stream stays as it is.
//   - A stream with a track Matroska cannot hold is kept beside the file
//     made from it, since the file is that much less than the stream.
//   - The stream is removed last, after the new file is in the index with
//     the stream's date, film details, poster and restriction.
//
// A stream is also the one thing converted without being asked: with the
// vault's ConvertStreams setting on, each one a WebDAV share stores is
// queued as it arrives (streamArrived).

// streamExtensions are the names a transport stream goes by. A name on the
// list is worth reading the first bytes of; it settles nothing itself, since
// ".ts" is a TypeScript file's name too.
var streamExtensions = map[string]bool{
	".ts": true, ".m2ts": true, ".mts": true, ".m2t": true, ".tp": true, ".trp": true,
}

// streamTyped reports whether a file was stored as a transport stream: the
// type DetectMIME gives a file whose bytes are one.
func streamTyped(entry *vault.Entry) bool {
	base, _, _ := strings.Cut(entry.MIME, ";")
	return strings.EqualFold(strings.TrimSpace(base), mpegts.Type)
}

// mayBeStream reports whether a file is worth asking isStream about, which
// costs a read from the accounts: one stored as a stream, or — for a file
// stored before streams were told by their bytes, as text or as nothing in
// particular — one named like a stream.
func mayBeStream(entry *vault.Entry) bool {
	return streamTyped(entry) || streamExtensions[strings.ToLower(path.Ext(entry.Name))]
}

// isStream reads a file's first bytes and says whether they are a transport
// stream's.
func isStream(ctx context.Context, v *vault.Vault, entry *vault.Entry) (bool, error) {
	stored, _, err := v.OpenReaderAt(ctx, entry.ID)
	if err != nil {
		return false, err
	}
	head := make([]byte, mpegts.SniffBytes)
	n, err := stored.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return mpegts.Sniff(head[:n]), nil
}

// sameFilm reports whether the file ffmpeg wrote is the film that went in,
// as far as can be told without watching both: nil when it is, and otherwise
// what is different.
//
// plan is what was asked of ffmpeg, made what the file it wrote says of
// itself, and ran how long the stream's own clock says the stream runs —
// with clocked false when it carried no clock to say so.
//
// Tracks first: every one asked for, and no other. Then the running time,
// because a file can have the right tracks and half the film — a stream
// whose timestamps start again partway through comes out of ffmpeg as the
// tracks it should have and the length of its last piece.
func sameFilm(plan remux.Plan, made remux.Made, ran time.Duration, clocked bool) error {
	if made.Video != plan.Video || made.Audio != plan.Audio || made.Subtitles != plan.Subtitles {
		return fmt.Errorf("the MKV came out with %s where the stream has %s",
			tracks(made.Video, made.Audio, made.Subtitles), tracks(plan.Video, plan.Audio, plan.Subtitles))
	}
	if !clocked {
		return errors.New("the stream carries no clock to check the MKV's running time against")
	}
	if made.Duration <= 0 {
		return errors.New("the MKV does not say how long it runs")
	}
	if off := (made.Duration - ran).Abs(); off > runningTimeSlack(ran) {
		return fmt.Errorf("the MKV runs %s where the stream runs %s",
			made.Duration.Round(time.Second), ran.Round(time.Second))
	}
	return nil
}

// runningTimeSlack is how far apart a stream's running time and its MKV's
// may be and still be the same film: five seconds and half a percent.
//
// The two are not measured alike. The stream's is from the first reading of
// its clock to the last, and the file's from its first frame to the end of
// its last, on whichever track ends last; and a clock that drifts against
// the timestamps of what it clocks does so in proportion to the length. A
// film cut short loses minutes, not seconds.
func runningTimeSlack(ran time.Duration) time.Duration {
	return 5*time.Second + ran/200
}

// tracks counts tracks in words: "1 video, 2 audio and 0 subtitle tracks".
func tracks(video, audio, subtitles int) string {
	return fmt.Sprintf("%d video, %d audio and %d subtitle tracks", video, audio, subtitles)
}

// replaceTimeout bounds removing the stream a file was made from.
const replaceTimeout = 10 * time.Minute

// replace removes the stream a stored MKV was made from, and says in result
// that it did, or why not.
//
// It runs to its end even when the run is being stopped: the new file is
// stored by now, and a stop that landed in between would otherwise leave the
// film in the vault twice. Only a lock stops it, since nothing can be removed
// from a locked vault.
func (j *mkvJob) replace(ctx context.Context, plan remux.Plan, result *mkvResult) {
	if plan.Lost > 0 {
		result.Kept = "The stream has a track an MKV cannot hold, so it was kept beside the MKV."
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replaceTimeout)
	defer cancel()
	warnings, err := j.v.Delete(ctx, j.entry.ID)
	if err != nil {
		log.Printf("converted %s: the stream could not be removed: %v", j.entry.Path(), err)
		result.Kept = fmt.Sprintf("The stream could not be removed: %v.", err)
		return
	}
	result.Replaced = true
	result.Warnings = append(result.Warnings, warnings...)
}

// streamArrived is told of every file a WebDAV share stores, and queues the
// transport streams for converting when the vault is set to convert them.
//
// Only what was stored as a stream: DetectMIME has read its first bytes by
// now, so the type is the answer and nothing is fetched to ask again. And
// only what arrives this way — a share is where a downloader on another
// device leaves films; a file put in by hand in the browser is somebody's
// to decide about.
func (s *Server) streamArrived(entry *vault.Entry) {
	if entry == nil || !streamTyped(entry) {
		return
	}
	v, err := s.Vault()
	if err != nil || !v.ConvertStreams() {
		return
	}
	if s.mkvQueue.add(mkvWaiting{ID: entry.ID, File: entry.Path(), Auto: true}) {
		log.Printf("%s arrived as a transport stream: queued to be converted to MKV", entry.Path())
		go s.pumpMkv()
	}
}

type mkvAutoRequest struct {
	// On is whether transport streams are converted as they arrive.
	On bool `json:"on"`
}

// handleMkvAuto turns converting transport streams on arrival on or off, and
// answers with the status as it then is. Turning it on converts nothing
// that is already stored; turning it off leaves what is queued to be done.
func (s *Server) handleMkvAuto(w http.ResponseWriter, r *http.Request) {
	var req mkvAutoRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	if err := v.SetConvertStreams(req.On); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.mkvStatus())
}

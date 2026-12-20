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
	"sync"
	"sync/atomic"
	"time"

	"github.com/chinmay28/SandHarbor/internal/mpegts"
	"github.com/chinmay28/SandHarbor/internal/remux"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Converting a film to a Matroska file, as a job the server runs: the film
// inside a disc image, or a film kept as a transport stream.
//
// Playing a film out of a disc image (disc.go) gives a player a transport
// stream: every track is in it, but a player has to be able to read each of a
// disc's kinds of sound and subtitle out of that container, and several
// cannot. A Matroska file of the same film is one everything plays, with its
// tracks named by language. So: read the title out of the image exactly as a
// player would be sent it, hand it to ffmpeg to copy into Matroska
// (internal/remux), and store what comes out as a new file beside the image.
//
// A film stored as a transport stream itself — a ".ts", which is what a film
// saved from a portal's HLS playlist is — goes the same way, and what comes
// out takes its place: see stream_mkv.go for what is different about it.
//
// Nothing about a disc image changes, and nothing is re-encoded. The cost is
// time, and room: the new file is written whole to this machine's disk before
// it is stored, beside the vault where an upload is spooled, and removed
// when it has been.
//
// One at a time: it is tens of gigabytes read from the clouds and as many
// written back. Asking again for the same file joins the run going, and
// asking for another puts it in a queue behind (mkv_queue.go). A run holds
// off the idle lock, and ends, keeping nothing, if the vault is locked by
// hand or the run is stopped.

// mkvTimeout bounds a run. A UHD disc over a slow link is a day's work.
const mkvTimeout = 72 * time.Hour

// mkvProgress is where a run has got to.
type mkvProgress struct {
	// File is the image being converted, and Name the file being made.
	File string `json:"file"`
	Name string `json:"name"`
	// Stage is "reading" while the film is read out of the image and written
	// as Matroska, then "storing" while the new file goes to the accounts.
	Stage string `json:"stage"`
	// Done and Total are bytes of the stage: of the film read, or of the new
	// file stored.
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// mkvResult is what a finished run made.
type mkvResult struct {
	// ID, Name and Dir are the new file.
	ID   string `json:"id"`
	Name string `json:"name"`
	Dir  string `json:"dir"`
	Size int64  `json:"size"`
	// From is the file it was made from: a disc image, which is still
	// there, or a transport stream, which is not when Replaced says so.
	From string `json:"from"`
	// Stream is whether it was made from a transport stream rather than a
	// disc image; Replaced whether it then took the stream's place, and
	// Kept why it did not.
	Stream   bool   `json:"stream,omitempty"`
	Replaced bool   `json:"replaced,omitempty"`
	Kept     string `json:"kept,omitempty"`

	// How many tracks of each kind the file has.
	Video     int `json:"video"`
	Audio     int `json:"audio"`
	Subtitles int `json:"subtitles"`
	// Rewritten names tracks stored another way rather than copied, and
	// Dropped the streams left out. Both are usually empty.
	Rewritten []string `json:"rewritten,omitempty"`
	Dropped   []string `json:"dropped,omitempty"`
	// Warnings are what storing the file had to say.
	Warnings []string `json:"warnings,omitempty"`
}

type mkvWatch = jobWatch[mkvProgress, mkvResult]

// findRemuxTools is remux.Find, a variable so a test can stand in for a
// machine with or without ffmpeg.
var findRemuxTools = remux.Find

// mkvStatusResponse is a poll's answer: whether this machine can convert at
// all, the run going or the last one that ran, what is waiting behind it and
// what became of the ones before.
type mkvStatusResponse struct {
	// Available is whether ffmpeg was found, and Reason why not.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Auto is whether transport streams are converted as they arrive.
	Auto bool `json:"auto"`
	// Queue is the files waiting their turn, first to go first, and Recent
	// what became of the last conversions, newest first.
	Queue  []mkvWaiting `json:"queue"`
	Recent []mkvOutcome `json:"recent"`
	jobStatus[mkvProgress, mkvResult]
}

func (s *Server) mkvStatus() mkvStatusResponse {
	resp := mkvStatusResponse{
		jobStatus: s.mkvs.status(),
		Queue:     s.mkvQueue.list(),
		Recent:    s.mkvQueue.outcomes(),
	}
	if v, err := s.Vault(); err == nil {
		resp.Auto = v.ConvertStreams()
	}
	if _, err := findRemuxTools(); err != nil {
		resp.Reason = "ffmpeg is not installed on the machine running SAND, which converting a film to MKV needs."
	} else {
		resp.Available = true
	}
	return resp
}

// mkvName is the name of the file made from a disc image or a transport
// stream: its own, as a Matroska file.
func mkvName(from string) string {
	return strings.TrimSuffix(from, path.Ext(from)) + ".mkv"
}

// handleMkvStatus answers with whether this machine can convert, and the run
// going or the last one that ran.
func (s *Server) handleMkvStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.mkvStatus())
}

// handleMkvStop ends the run and empties the queue behind it: after it,
// nothing is being converted and nothing is about to be. Nothing the run
// made is kept.
func (s *Server) handleMkvStop(w http.ResponseWriter, r *http.Request) {
	s.mkvQueue.drain()
	s.mkvs.cancel()
	writeJSON(w, http.StatusOK, s.mkvStatus())
}

// handleMkvStart starts converting the file {id}, or joins the run already
// converting it, or — when another file's run is going — puts it in the
// queue behind. 202 when it started or queued one, 200 when the file was
// already running or waiting, 409 when the file it would make is already
// there.
//
// Everything that can be refused is refused here, before anything long
// begins: a machine with no ffmpeg, a file that is neither a disc image nor
// a transport stream, an image with no film on it, a name already taken.
func (s *Server) handleMkvStart(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	entry, err := v.Entry(r.PathValue("id"))
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}

	// The same file asked for again is joined before anything is looked at:
	// the name it is making is, by now, a name that is taken.
	if st := s.mkvs.status(); (st.Running && st.Scope == entry.ID) || s.mkvQueue.holds(entry.ID) {
		writeJSON(w, http.StatusOK, s.mkvStatus())
		return
	}

	job, refusal := s.prepareMkv(r.Context(), v, entry)
	if refusal != nil {
		refusal.respond(w)
		return
	}
	switch s.startMkv(job, false) {
	case jobJoined:
		writeJSON(w, http.StatusOK, s.mkvStatus())
		return
	case jobBusy:
		// Its turn will come. What was checked just now is checked again
		// when it does, since the folder may not be as it is by then.
		s.mkvQueue.add(mkvWaiting{ID: entry.ID, File: entry.Path()})
		// And in case the run in its way ended in the meantime.
		go s.pumpMkv()
	}
	writeJSON(w, http.StatusAccepted, s.mkvStatus())
}

// mkvRefusal is why a conversion cannot begin: an error of the vault's or
// the disc's, answered as those are everywhere, or a reason of this job's
// own with the status and code to answer it with.
type mkvRefusal struct {
	err     error
	status  int
	message string
	code    string
}

func (r *mkvRefusal) respond(w http.ResponseWriter) {
	switch {
	case r.err != nil && unplayableDisc(r.err):
		discErrorResponse(w, r.err)
	case r.err != nil:
		vaultErrorResponse(w, r.err)
	default:
		writeError(w, r.status, r.message, r.code)
	}
}

// reason is the refusal in words, for where there is no request to answer.
func (r *mkvRefusal) reason() string {
	if r.err != nil {
		return r.err.Error()
	}
	return r.message
}

// prepareMkv settles everything about converting a file that can be settled
// before the work starts, or says why it cannot be converted.
func (s *Server) prepareMkv(ctx context.Context, v *vault.Vault, entry *vault.Entry) (*mkvJob, *mkvRefusal) {
	// A disc image by its name, as everywhere; anything else has to be a
	// transport stream, by its bytes.
	disc := isDiscImage(entry)
	if !disc && !mayBeStream(entry) {
		return nil, notConvertible()
	}
	if err := v.CheckReadable(entry.ID); err != nil {
		return nil, &mkvRefusal{err: err}
	}
	tools, err := findRemuxTools()
	if err != nil {
		return nil, &mkvRefusal{status: http.StatusNotImplemented, message: s.mkvStatus().Reason, code: "NO_FFMPEG"}
	}

	job := &mkvJob{s: s, v: v, tools: tools, entry: entry}
	probe, cancel := context.WithTimeout(ctx, discProbeTimeout)
	defer cancel()
	if disc {
		if job.film, err = s.discFilmOf(probe, v, entry, vault.ReadParts); err != nil {
			return nil, &mkvRefusal{err: err}
		}
	} else {
		is, err := isStream(probe, v, entry)
		if err != nil {
			return nil, &mkvRefusal{err: err}
		}
		if !is {
			return nil, notConvertible()
		}
	}

	job.scope, _ = v.ScopeOf(entry.ID)
	job.name = mkvName(entry.Name)
	if listing, err := v.List(job.scope, entry.Dir); err == nil {
		for _, f := range listing.Files {
			if strings.EqualFold(f.Name, job.name) {
				return nil, &mkvRefusal{status: http.StatusConflict, code: "EXISTS",
					message: fmt.Sprintf("%s is already in this folder. Rename or remove it to convert this file.", f.Name)}
			}
		}
	}

	// The film's own title where it has been matched: what a player shows
	// while the file plays.
	job.title = strings.TrimSuffix(entry.Name, path.Ext(entry.Name))
	if info := v.Movie(entry.ID); info != nil && info.Title != "" {
		job.title = info.Title
		if info.Year != 0 {
			job.title = fmt.Sprintf("%s (%d)", info.Title, info.Year)
		}
	}
	return job, nil
}

func notConvertible() *mkvRefusal {
	return &mkvRefusal{status: http.StatusUnprocessableEntity, code: "NOT_CONVERTIBLE",
		message: "Only a Blu-ray disc image or a transport stream (a .ts film) can be converted to MKV."}
}

// startMkv begins a prepared conversion, unless one is going. What becomes
// of it is noted for the page that lists the last few (mkv_queue.go).
func (s *Server) startMkv(job *mkvJob, auto bool) startOutcome {
	_, outcome := s.mkvs.start(job.entry.ID, func(ctx context.Context, onProgress func(mkvProgress)) (*mkvResult, error) {
		result, err := job.run(ctx, onProgress)
		// Stopped by hand is its own ending, not a failure with a
		// programmer's name for it.
		if err != nil && errors.Is(ctx.Err(), context.Canceled) {
			err = errMkvStopped
		}
		note := mkvOutcome{File: job.entry.Path(), Auto: auto, At: time.Now()}
		if err != nil {
			note.Error = err.Error()
			log.Printf("converting %s to MKV: %v", job.entry.Path(), err)
		} else {
			note.Name, note.Replaced, note.Kept = result.Name, result.Replaced, result.Kept
		}
		s.mkvQueue.note(note)
		if err != nil {
			return nil, err
		}
		return result, nil
	}, mkvTimeout)
	return outcome
}

// stopMkvs ends the run and forgets the queue and what the last runs came
// to: the vault, or a sub vault, has locked, and all of it was read with keys
// that are leaving memory.
func (s *Server) stopMkvs() {
	s.mkvQueue.clear()
	s.mkvs.stopAll()
}

// pumpMkv starts the next conversion waiting, if there is one and nothing is
// running. A file that can no longer be converted when its turn comes — it
// was removed, or the name it would make was taken meanwhile — is noted and
// passed over.
//
// It runs when a conversion ends and when one is queued. One call at a time:
// preparing a file reads its first bytes from the accounts, and two calls
// would otherwise each take a file and one would find the other's running.
func (s *Server) pumpMkv() {
	s.mkvPump.Lock()
	defer s.mkvPump.Unlock()
	for !s.mkvs.running() {
		item, ok := s.mkvQueue.next()
		if !ok {
			return
		}
		v, err := s.Vault()
		if err != nil || !v.Unlocked() {
			s.mkvQueue.clear()
			return
		}
		var refusal *mkvRefusal
		var job *mkvJob
		entry, err := v.Entry(item.ID)
		if err != nil {
			refusal = &mkvRefusal{err: err}
		} else {
			job, refusal = s.prepareMkv(context.Background(), v, entry)
		}
		if refusal != nil {
			log.Printf("converting %s to MKV: %s", item.File, refusal.reason())
			s.mkvQueue.note(mkvOutcome{File: item.File, Error: refusal.reason(), Auto: item.Auto, At: time.Now()})
			continue
		}
		if s.startMkv(job, item.Auto) == jobBusy {
			s.mkvQueue.putBack(item)
			return
		}
	}
}

// mkvJob is one conversion: everything settled when it was asked for.
type mkvJob struct {
	s     *Server
	v     *vault.Vault
	tools remux.Tools
	entry *vault.Entry
	scope vault.Scope
	// film is the title to read out of a disc image. Nil for a file that
	// is a transport stream itself.
	film  *discFilm
	name  string
	title string
}

// errMkvStopped is how a run that was stopped ends. The page tells it from a
// failure by these words.
var errMkvStopped = errors.New("the conversion was stopped")

// mkvProgressEvery is how often a run says where it has got to.
const mkvProgressEvery = 500 * time.Millisecond

// mkvSource is the transport stream a conversion reads.
type mkvSource interface {
	io.ReaderAt
	Size() int64
}

func (j *mkvJob) run(ctx context.Context, onProgress func(mkvProgress)) (*mkvResult, error) {
	at := mkvProgress{File: j.entry.Path(), Name: j.name, Stage: "reading"}
	report := func() {
		onProgress(at)
		j.s.noteExternalActivity()
	}

	stored, opened, err := j.v.OpenReaderAt(ctx, j.entry.ID)
	if err != nil {
		return nil, err
	}
	// The film: a title's clips out of a disc image, in the languages the
	// disc's playlist gives its tracks, or the whole of a stored stream,
	// which names its own.
	var (
		ts        mkvSource
		languages map[int]string
	)
	if j.film != nil {
		if opened.Hash != j.film.hash {
			return nil, errors.New("the disc image changed while the conversion was starting; try again")
		}
		ts, languages = j.film.title.TS(stored), j.film.title.Languages
	} else {
		if opened.Hash != j.entry.Hash {
			return nil, errors.New("the file changed while the conversion was starting; try again")
		}
		ts = io.NewSectionReader(stored, 0, opened.Size)
	}
	at.Total = ts.Size()
	report()

	// What is in it, from its start.
	streams, err := remux.Probe(ctx, j.tools, io.NewSectionReader(ts, 0, min(ts.Size(), remux.ProbeBytes)))
	if err != nil {
		return nil, err
	}

	spool, discard, err := j.v.NewSpool()
	if err != nil {
		return nil, err
	}
	defer discard()

	plan, err := remux.Args(streams, languages, j.title, spool.Name())
	if err != nil {
		return nil, err
	}

	// The film goes through ffmpeg; how far is how much of it has been read.
	// A stream that is to be replaced is timed on its way past, by its own
	// clock, for the check below.
	var (
		read  atomic.Int64
		clock mpegts.Meter
		input io.Reader = &countingReader{r: io.NewSectionReader(ts, 0, ts.Size()), n: &read}
	)
	if j.film == nil {
		input = io.TeeReader(input, &clock)
	}
	stop := every(mkvProgressEvery, func() {
		at.Done = read.Load()
		report()
	})
	err = remux.Run(ctx, j.tools, plan, input)
	stop()
	if err != nil {
		return nil, err
	}

	info, err := spool.Stat()
	if err != nil {
		return nil, fmt.Errorf("reading the converted file: %w", err)
	}
	if info.Size() == 0 {
		return nil, errors.New("ffmpeg wrote nothing")
	}

	// A disc image stays, whatever comes out. A stream is to be replaced by
	// what came out, so what came out has to be the same film first.
	upload := vault.UploadOptions{}
	if j.film == nil {
		made, err := remux.Inspect(ctx, j.tools, spool.Name())
		if err != nil {
			return nil, err
		}
		ran, clocked := clock.Duration()
		if err := sameFilm(plan, made, ran, clocked); err != nil {
			return nil, fmt.Errorf("%w. Nothing was stored, and the stream is as it was", err)
		}
		// The film arrived when the stream did, not when it was converted.
		upload.ModifiedAt = j.entry.ModifiedAt
	}

	// And the new file goes to the accounts, as an upload of it would.
	at = mkvProgress{File: at.File, Name: j.name, Stage: "storing", Total: info.Size()}
	report()
	var (
		mu   sync.Mutex // the parts of a file leave from several goroutines
		last time.Time
	)
	upload.OnScattered = func(done, size int64) {
		mu.Lock()
		defer mu.Unlock()
		if now := time.Now(); now.Sub(last) >= mkvProgressEvery {
			last = now
			at.Done, at.Total = done, size
			report()
		}
	}
	made, warnings, err := j.v.UploadStreamAt(ctx, j.scope, j.entry.Dir, j.name, spool, info.Size(), upload)
	if err != nil {
		return nil, err
	}

	// A film made from a restricted file is the same film: restricted too.
	// A folder's restriction it gets by being stored there; this is for a
	// file marked on its own.
	if restricted, err := j.v.Restricted(j.entry.ID); err == nil && restricted {
		if _, err := j.v.SetRestricted(j.scope, made.Path(), true); err != nil {
			log.Printf("converted %s: could not restrict it like the file it came from: %v", made.Path(), err)
		}
	}

	// The film details and poster of what it was made from are the new
	// file's too. Without them it is a nameless row beside the one it came
	// from; failing to copy them is not failing to convert.
	if movie := j.v.Movie(j.entry.ID); movie != nil {
		copied := *movie
		if err := j.v.SetMovie(made.ID, &copied); err != nil {
			log.Printf("converted %s: its film details were not copied: %v", made.Path(), err)
		}
	}
	if thumb, err := j.v.Thumb(ctx, j.entry.ID); err == nil {
		if err := j.v.SetThumb(ctx, made.ID, thumb); err != nil {
			log.Printf("converted %s: its poster was not copied: %v", made.Path(), err)
		}
	}

	result := &mkvResult{
		ID: made.ID, Name: made.Name, Dir: made.Dir, Size: made.Size, From: j.entry.ID,
		Video: plan.Video, Audio: plan.Audio, Subtitles: plan.Subtitles,
		Rewritten: plan.Rewritten, Dropped: plan.Dropped, Warnings: warnings,
		Stream: j.film == nil,
	}
	if j.film == nil {
		j.replace(ctx, plan, result)
	}

	log.Printf("converted %s to %s: %d video, %d audio, %d subtitle tracks",
		j.entry.Path(), made.Path(), plan.Video, plan.Audio, plan.Subtitles)
	return result, nil
}

// countingReader counts what is read through it.
type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// every calls fn at an interval until the function it returns is called,
// which waits for a call in flight to finish.
func every(interval time.Duration, fn func()) (stop func()) {
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				fn()
			case <-done:
				return
			}
		}
	}()
	return func() {
		close(done)
		<-stopped
	}
}

package server

import (
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Converting every transport stream in a folder to MKV.
//
// There is no new job here. One file is converted by the run in disc_mkv.go,
// with the rest waiting in the queue behind it (mkv_queue.go); a folder is
// that queue filled in one ask instead of one film at a time. So everything a
// single conversion promises holds for each of them: the MKV is checked
// against the stream before the stream is removed, a file that cannot be
// converted when its turn comes is passed over with the reason kept, and
// stopping ends the run and empties the queue.
//
// What is picked is settled from the index alone — nothing is read from an
// account to answer the plan, so the plan is cheap enough to ask every time
// the organizer's menu opens, which is how the menu knows whether to offer
// this at all.

// streamFloor is the size below which a file only named like a stream is not
// taken for one: a ".ts" of a few kilobytes is source code.
const streamFloor = 1 << 20

// likelyStream reports whether a file is one a folder's conversion should
// queue: stored as a transport stream, or — for a file stored before streams
// were told by their bytes — named like one, not stored as some other kind of
// media, and too large to be a source file.
//
// It is narrower than mayBeStream, which asks whether a file somebody pointed
// at is worth reading the first bytes of. Here nobody pointed: a folder of
// TypeScript must not come out as a queue of four hundred refusals. Its turn
// in the queue still reads the bytes (prepareMkv), so a wrong guess costs a
// line in the outcomes and nothing else.
func likelyStream(entry *vault.Entry) bool {
	if streamTyped(entry) {
		return true
	}
	if !streamExtensions[strings.ToLower(path.Ext(entry.Name))] || entry.Size < streamFloor {
		return false
	}
	kind, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(entry.MIME)), "/")
	return kind != "video" && kind != "audio" && kind != "image"
}

// streamsUnder picks, from the files at or below dir, the streams a
// conversion of dir would queue, in path order: those directly in dir, or
// with deep every one below it too. taken counts the streams left out
// because the MKV they would make is already in their folder.
//
// entries must be every file at or below dir (vault.Descendants), since a
// name is taken or not by what else is in the same folder.
func streamsUnder(entries []*vault.Entry, dir string, deep bool) (convert []*vault.Entry, taken int) {
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		names[strings.ToLower(e.Path())] = true
	}
	for _, e := range entries {
		if (!deep && e.Dir != dir) || !likelyStream(e) {
			continue
		}
		if names[strings.ToLower(vault.JoinPath(e.Dir, mkvName(e.Name)))] {
			taken++
			continue
		}
		convert = append(convert, e)
	}
	sort.Slice(convert, func(i, j int) bool { return convert[i].Path() < convert[j].Path() })
	return convert, taken
}

// folderMkvCount is what a conversion of a folder would take on.
type folderMkvCount struct {
	// Streams is how many files would be queued, and Bytes what they come to.
	Streams int   `json:"streams"`
	Bytes   int64 `json:"bytes"`
	// Taken is how many streams would be left alone because the MKV each
	// would make is already beside it.
	Taken int `json:"taken"`
}

func countStreams(entries []*vault.Entry, dir string, deep bool) folderMkvCount {
	convert, taken := streamsUnder(entries, dir, deep)
	count := folderMkvCount{Streams: len(convert), Taken: taken}
	for _, e := range convert {
		count.Bytes += e.Size
	}
	return count
}

// folderMkvPlan is what converting a folder would do, before it is asked for.
type folderMkvPlan struct {
	Path string `json:"path"`
	// Available is whether ffmpeg was found, and Reason why not.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Here counts the streams directly in the folder, and All those in it
	// and in every folder below.
	Here folderMkvCount `json:"here"`
	All  folderMkvCount `json:"all"`
}

// handleFolderMkvPlan answers how many transport streams are in ?path= (and
// ?vault=), and under it, that converting the folder would queue. Read-only,
// and from the index alone.
func (s *Server) handleFolderMkvPlan(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	dir := vault.CleanDir(r.URL.Query().Get("path"))
	entries, err := v.Descendants(requestScope(r), dir)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	status := s.mkvStatus()
	writeJSON(w, http.StatusOK, folderMkvPlan{
		Path:      dir,
		Available: status.Available,
		Reason:    status.Reason,
		Here:      countStreams(entries, dir, false),
		All:       countStreams(entries, dir, true),
	})
}

type folderMkvRequest struct {
	Path string `json:"path"`
	// Deep is whether the folders below are converted too.
	Deep bool `json:"deep"`
}

// folderMkvResponse is the conversions' status once a folder has been
// queued, and how many of its files that added.
type folderMkvResponse struct {
	// Queued is how many files this ask put in the queue; a stream already
	// running or waiting is not counted again.
	Queued int `json:"queued"`
	// Taken is how many streams were left alone: their MKV is already there.
	Taken int `json:"taken"`
	mkvStatusResponse
}

// handleFolderMkvStart queues every transport stream in {path} (and ?vault=)
// for converting to MKV, with {deep} those in the folders below as well. 202
// when it queued any, 200 when all of them were already running or waiting,
// 422 when the folder has no stream to convert, 501 when the machine has no
// ffmpeg.
func (s *Server) handleFolderMkvStart(w http.ResponseWriter, r *http.Request) {
	var req folderMkvRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	dir := vault.CleanDir(req.Path)
	entries, err := v.Descendants(requestScope(r), dir)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if status := s.mkvStatus(); !status.Available {
		writeError(w, http.StatusNotImplemented, status.Reason, "NO_FFMPEG")
		return
	}
	convert, taken := streamsUnder(entries, dir, req.Deep)
	if len(convert) == 0 {
		writeError(w, http.StatusUnprocessableEntity,
			"There is no transport stream (a .ts film) here to convert to MKV.", "NOTHING_TO_CONVERT")
		return
	}

	// Under the pump's lock, so that a file the pump has taken off the queue
	// and not yet started — neither waiting nor running for that moment — is
	// not queued a second time.
	queued := 0
	s.mkvPump.Lock()
	running := s.mkvs.status()
	for _, e := range convert {
		if running.Running && running.Scope == e.ID {
			continue
		}
		if s.mkvQueue.add(mkvWaiting{ID: e.ID, File: e.Path()}) {
			queued++
		}
	}
	s.mkvPump.Unlock()
	// Starts the first when nothing is running; each run that ends takes the
	// next (see pumpMkv).
	go s.pumpMkv()

	code := http.StatusAccepted
	if queued == 0 {
		code = http.StatusOK
	}
	writeJSON(w, code, folderMkvResponse{Queued: queued, Taken: taken, mkvStatusResponse: s.mkvStatus()})
}

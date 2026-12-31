package immich

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Options is what a Handler is built from.
type Options struct {
	// Library is the pictures, and Sessions who may see them. Both are
	// required.
	Library  Library
	Sessions Sessions

	// Web is Immich's web client as built — the folder holding its
	// index.html — served at the root beside the API. Nil serves the API
	// alone, which is all an app on a phone asks for.
	Web fs.FS

	// Build names the server answering, for the About box: Immich's clients
	// show where the software came from, and this is not Immich's server.
	Build string

	// OwnerName is the name the one account goes by. Immich's phone app
	// shows nothing of Build, and what it shows as the server's version has
	// to be the version of Immich's API that is spoken — the app chooses how
	// to talk by it — so the name is where a server says which it is. Empty
	// means "SAND Vault".
	OwnerName string

	// Images and Videos are the file extensions the library takes, each with
	// its dot. A client offers only these to upload.
	Images, Videos []string

	// MaxUpload caps one uploaded file. Zero is DefaultMaxUpload.
	MaxUpload int64

	// Secure reports whether a request arrived over TLS, so that cookies are
	// marked Secure only where that would work. Nil means never.
	Secure func(*http.Request) bool

	// Logf, when set, is told of every request for a part of Immich's API
	// that is not here — which is how to find out what a new client version
	// has started asking for.
	Logf func(format string, args ...any)
}

// DefaultMaxUpload is the largest file one upload request may carry when
// Options does not say.
const DefaultMaxUpload = 4 << 30

// api is a Handler's state: its options and the realtime channel.
type api struct {
	Options
	mux    *http.ServeMux
	socket *socketHub
	sync   syncBook
}

// changed tells the apps that keep their own copy of the library that it has
// changed, which is their cue to ask what did. Immich's server sends this
// event for a change to an album; its phone app takes it, as it takes
// several others, to mean "sync now", and its web page does not listen for
// it at all. Every handler that changes the library calls it, pictures and
// albums alike.
func (a *api) changed() {
	a.socket.emit(a.Sessions, "on_album_update", OwnerID)
}

// Handler serves Immich's API under /api, and its web client at the root
// when Options has one.
type Handler struct {
	api   *api
	serve http.Handler
}

// NewHandler builds a Handler from its options.
func NewHandler(o Options) *Handler {
	a := newAPI(o)
	return &Handler{api: a, serve: a.handler()}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.serve.ServeHTTP(w, r) }

// Changed tells the signed-in apps that the Library has changed by some
// other hand than this Handler's — an album made in another front end to
// the same library — so that they ask for it again. A change made through
// the Handler itself is announced without being asked. It is safe to call
// from any goroutine, and costs nothing when no app is listening.
func (h *Handler) Changed() { h.api.changed() }

func newAPI(o Options) *api {
	if o.MaxUpload <= 0 {
		o.MaxUpload = DefaultMaxUpload
	}
	a := &api{Options: o, mux: http.NewServeMux(), socket: newSocketHub()}
	a.routes()
	return a
}

func (a *api) handler() http.Handler { return a.sameOrigin(a.mux) }

// errorDTO is how Immich words a refusal.
type errorDTO struct {
	Message       string `json:"message"`
	Error         string `json:"error"`
	StatusCode    int    `json:"statusCode"`
	CorrelationID string `json:"correlationId"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorDTO{
		Message: message, Error: http.StatusText(status), StatusCode: status, CorrelationID: "sand",
	})
}

// unsupported refuses a change SAND Vault has no way to keep. It is refused
// rather than accepted and dropped: a favourite that shows as set and is gone
// on the next visit is worse than being told there are none.
func unsupported(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusBadRequest, "SAND Vault does not keep "+what)
	}
}

// libraryError answers for an error out of the Library.
func libraryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrLocked):
		fail(w, http.StatusUnauthorized, "Authentication required")
	case errors.Is(err, ErrNotFound):
		// Immich answers 400 for a thing that is not there or not yours, and
		// its clients are written to that.
		fail(w, http.StatusBadRequest, "Not found or no access")
	case errors.Is(err, ErrNoPicture):
		fail(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrNotElevated):
		// Immich's own words and status, which send its clients to ask for
		// the PIN rather than to sign in again.
		fail(w, http.StatusUnauthorized, "Elevated permission is required")
	case errors.Is(err, ErrWrongPIN):
		fail(w, http.StatusBadRequest, "Wrong PIN code")
	case errors.Is(err, ErrQuota):
		// Immich's own words and status for it, which its clients show.
		fail(w, http.StatusBadRequest, "Quota has been exceeded!")
	case errors.Is(err, ErrExists), errors.Is(err, ErrInvalid):
		fail(w, http.StatusBadRequest, err.Error())
	default:
		fail(w, http.StatusInternalServerError, err.Error())
	}
}

// readJSON decodes a request body of at most a megabyte into out.
func readJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(out); err != nil {
		fail(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

// authed runs a handler under the session a request carries, holding the
// session for as long as the handler runs and naming it in the context the
// Library is called with.
func (a *api) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := tokenOf(r)
		release, ok := a.Sessions.Acquire(token)
		if !ok {
			fail(w, http.StatusUnauthorized, "Authentication required")
			return
		}
		defer release()
		next(w, r.WithContext(WithSession(r.Context(), token)))
	}
}

// answer is a handler that always says the same thing: the reply to a
// question about something a library does not have.
func answer(status int, payload any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if payload == nil {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, payload)
	}
}

// secure reports whether cookies for this request should be marked Secure.
func (a *api) secure(r *http.Request) bool {
	return a.Secure != nil && a.Secure(r)
}

// sameOrigin refuses a change asked for by a page from somewhere else. An
// app sends no Origin and is let through; a browser always sends one on a
// request that is not a plain GET.
func (a *api) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if origin := r.Header.Get("Origin"); origin != "" && !originIsHost(origin, r.Host) {
				fail(w, http.StatusForbidden, "cross-origin request rejected")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// originIsHost reports whether an Origin header names the host a request was
// sent to, a missing port aside.
func originIsHost(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return hostname(u.Host) == hostname(host)
}

func hostname(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(hostport)
}

// notHere answers for the parts of Immich's API this package does not have.
func (a *api) notHere(w http.ResponseWriter, r *http.Request) {
	if a.Logf != nil {
		a.Logf("immich: no answer for %s %s", r.Method, r.URL.Path)
	}
	fail(w, http.StatusNotFound, "Cannot "+r.Method+" "+r.URL.Path)
}

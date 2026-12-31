package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/autolock"
)

// A fresh install locks after what the server was started with, and the page
// is told the range it may choose from.
func TestAutoLockStartsOnTheServersTimeout(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 0)

	w, body := c.json(http.MethodGet, "/api/autolock", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/autolock: %d %v", w.Code, body)
	}
	want := map[string]any{
		"idle_timeout_seconds": float64(1800),
		"custom":               false,
		"server_seconds":       float64(1800),
		"min_seconds":          float64(60),
		"max_seconds":          float64(86400),
	}
	for key, value := range want {
		if body[key] != value {
			t.Errorf("%s = %v, want %v", key, body[key], value)
		}
	}
}

// Choosing a timeout saves it beside the vault and applies it at once, over
// whatever the server was started with; removing it goes back to that.
func TestChoosingAnAutoLockTimeoutSavesAndApplies(t *testing.T) {
	c := newTestClientOf(t, &Server{IdleTimeout: 720 * time.Hour})
	c.setup("pw", 0)

	w, body := c.json(http.MethodPut, "/api/autolock", map[string]any{"idle_timeout_seconds": 7200})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/autolock: %d %v", w.Code, body)
	}
	if body["idle_timeout_seconds"] != float64(7200) || body["custom"] != true {
		t.Errorf("after choosing two hours the page is told %v", body)
	}
	if body["server_seconds"] != float64(720*3600) {
		t.Errorf("server_seconds = %v, want the flag's 720h", body["server_seconds"])
	}
	if got := c.server.idleTimeout(); got != 2*time.Hour {
		t.Errorf("the server runs %v, want 2h", got)
	}
	if got := c.server.sessions.idleTimeout; got != 2*time.Hour {
		t.Errorf("sessions last %v, want 2h", got)
	}
	path := autolock.PathFor(c.server.VaultPath)
	if saved, err := autolock.Load(path); err != nil || saved != autolock.Of(2*time.Hour) {
		t.Errorf("saved as %+v, %v", saved, err)
	}

	w, body = c.json(http.MethodDelete, "/api/autolock", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE /api/autolock: %d %v", w.Code, body)
	}
	if body["idle_timeout_seconds"] != float64(720*3600) || body["custom"] != false {
		t.Errorf("after removing the choice the page is told %v", body)
	}
	if got := c.server.sessions.idleTimeout; got != 720*time.Hour {
		t.Errorf("sessions last %v, want the flag's 720h back", got)
	}
}

// A day is the most the page may choose, and a minute the least; anything
// else is refused and changes nothing.
func TestAutoLockRefusesOutsideOneMinuteToOneDay(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 0)

	for _, seconds := range []int64{0, -1, 59, 86401, 720 * 3600} {
		w, body := c.json(http.MethodPut, "/api/autolock", map[string]any{"idle_timeout_seconds": seconds})
		if w.Code != http.StatusBadRequest || body["code"] != "OUT_OF_RANGE" {
			t.Errorf("%d seconds: %d %v, want 400 OUT_OF_RANGE", seconds, w.Code, body)
		}
	}
	for _, seconds := range []int64{60, 86400} {
		w, body := c.json(http.MethodPut, "/api/autolock", map[string]any{"idle_timeout_seconds": seconds})
		if w.Code != http.StatusOK {
			t.Errorf("%d seconds refused: %d %v", seconds, w.Code, body)
		}
	}
	if got := c.server.idleTimeout(); got != 24*time.Hour {
		t.Errorf("the server runs %v, want the last accepted choice of a day", got)
	}
}

// The choice outlives the process: a server opening the same vault reads it.
func TestAutoLockChoiceIsReadWhenTheVaultIsOpened(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 0)
	if w, body := c.json(http.MethodPut, "/api/autolock", map[string]any{"idle_timeout_seconds": 300}); w.Code != http.StatusOK {
		t.Fatalf("PUT /api/autolock: %d %v", w.Code, body)
	}

	again := &Server{VaultPath: c.server.VaultPath}
	if _, err := again.Handler(); err != nil {
		t.Fatalf("Handler: %v", err)
	}
	if got := again.sessions.idleTimeout; got != 5*time.Minute {
		t.Errorf("a restarted server gives sessions %v, want the saved 5m", got)
	}
}

// A file edited past a day is not obeyed: the server's own timeout applies.
func TestAutoLockIgnoresAFileOutOfRange(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, autolock.FileName), []byte(`{"idle_timeout_seconds": 2592000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{VaultPath: filepath.Join(dir, "vault.sand"), IdleTimeout: time.Hour}
	if _, err := s.Handler(); err != nil {
		t.Fatalf("Handler: %v", err)
	}
	if got := s.idleTimeout(); got != time.Hour {
		t.Errorf("the server runs %v, want its own 1h", got)
	}
}

// Changing the timeout is not open to somebody without a session.
func TestAutoLockNeedsASession(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 0)
	if w := c.do(http.MethodPost, "/api/vault/lock", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("lock: %d %s", w.Code, w.Body.String())
	}
	w, _ := c.json(http.MethodPut, "/api/autolock", map[string]any{"idle_timeout_seconds": 86400})
	if w.Code != http.StatusUnauthorized {
		t.Errorf("PUT without a session: %d, want 401", w.Code)
	}
}

// A shorter timeout reaches the sessions already live: one last used longer
// ago than the new timeout lapses now, not when the old one would have.
func TestShorteningTheTimeoutReachesLiveSessions(t *testing.T) {
	store := newSessionStore(time.Hour)
	token, err := store.issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	store.setIdleTimeout(50 * time.Millisecond)
	if store.peek(token) {
		t.Error("a session idle past the new timeout is still live")
	}
}

// And a longer one reaches them too, without waiting for their next request.
func TestLengtheningTheTimeoutReachesLiveSessions(t *testing.T) {
	store := newSessionStore(50 * time.Millisecond)
	token, err := store.issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	store.setIdleTimeout(time.Hour)
	time.Sleep(100 * time.Millisecond)
	if !store.peek(token) {
		t.Error("a session lapsed on the old timeout after a longer one was set")
	}
	if got := store.idleTimeout; got != time.Hour {
		t.Errorf("idleTimeout = %v", got)
	}
}

// A session with a timeout of its own keeps it through a change of the
// store's, in both directions, and is renewed on that timeout when used.
func TestAPinnedSessionKeepsItsOwnTimeout(t *testing.T) {
	store := newSessionStore(time.Hour)
	pinned, err := store.issuePinned(150 * time.Millisecond)
	if err != nil {
		t.Fatalf("issuePinned: %v", err)
	}
	follows, err := store.issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	// Shorter for everybody else: the pinned one is still live after it.
	store.setIdleTimeout(20 * time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	if store.peek(follows) {
		t.Error("an ordinary session outlived the shortened timeout")
	}
	if !store.validate(pinned) {
		t.Fatal("a pinned session lapsed on the store's shortened timeout")
	}

	// Longer for everybody else: the pinned one still lapses on its own.
	store.setIdleTimeout(time.Hour)
	time.Sleep(250 * time.Millisecond)
	if store.peek(pinned) {
		t.Error("a pinned session was lengthened with the store's timeout")
	}
}

// Immich's apps are not reached by the setting: a session opened through
// Immich's API keeps the timeout the server was started with, and the vault
// stays open under it, however short a timeout the page then chooses.
func TestAutoLockSettingDoesNotReachImmichSessions(t *testing.T) {
	c := newTestClientOf(t, &Server{IdleTimeout: 720 * time.Hour, ImmichPort: 8125})
	c.setup("pw", 0)

	token, err := immichSessions{c.server}.Login("pw")
	if err != nil {
		t.Fatalf("Immich login: %v", err)
	}

	w, body := c.json(http.MethodPut, "/api/autolock", map[string]any{"idle_timeout_seconds": 60})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/autolock: %d %v", w.Code, body)
	}
	if body["immich_seconds"] != float64(720*3600) {
		t.Errorf("the page is told Immich's apps get %v seconds, want the flag's 720h", body["immich_seconds"])
	}

	store := c.server.sessions
	store.mu.Lock()
	sess := store.sessions[token]
	left := time.Until(sess.expiry)
	store.mu.Unlock()
	if left < 719*time.Hour {
		t.Errorf("Immich's session has %v left after a one-minute auto-lock was chosen, want about 720h", left)
	}

	// And one opened after the choice is on the server's timeout too.
	later, err := immichSessions{c.server}.Login("pw")
	if err != nil {
		t.Fatalf("Immich login: %v", err)
	}
	store.mu.Lock()
	left = time.Until(store.sessions[later].expiry)
	store.mu.Unlock()
	if left < 719*time.Hour {
		t.Errorf("an Immich session opened after the choice has %v, want about 720h", left)
	}
}

// Without Immich's API served, the page is told nothing about it.
func TestAutoLockViewLeavesImmichOutWhenItIsNotServed(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 0)
	_, body := c.json(http.MethodGet, "/api/autolock", nil)
	if _, present := body["immich_seconds"]; present {
		t.Errorf("immich_seconds = %v on a server not serving Immich", body["immich_seconds"])
	}
}

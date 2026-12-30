package immich

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// socketRig is a Handler on a real listener, which a WebSocket needs.
type socketRig struct {
	*rig
	api    *api
	server *httptest.Server
}

func newSocketRig(t *testing.T) *socketRig {
	t.Helper()
	r := newRig(t)
	a := newAPI(Options{Library: r.lib, Sessions: r.sessions})
	r.handler = a.handler()
	server := httptest.NewServer(r.handler)
	t.Cleanup(server.Close)
	return &socketRig{rig: r, api: a, server: server}
}

// dial opens the socket the way Immich's page does: straight to a WebSocket,
// with the session in a cookie.
func (s *socketRig) dial(token, origin string) (*websocket.Conn, error) {
	url := "ws" + strings.TrimPrefix(s.server.URL, "http") + "/api/socket.io/?EIO=4&transport=websocket"
	cfg, err := websocket.NewConfig(url, origin)
	if err != nil {
		s.t.Fatal(err)
	}
	cfg.Header.Set("Cookie", cookieAccessToken+"="+token)
	return websocket.DialConfig(cfg)
}

func receive(t *testing.T, ws *websocket.Conn) string {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var packet string
	if err := websocket.Message.Receive(ws, &packet); err != nil {
		t.Fatalf("receiving: %v", err)
	}
	return packet
}

// connect dials and goes through the handshake a socket.io client does.
func (s *socketRig) connect() *websocket.Conn {
	s.t.Helper()
	ws, err := s.dial(s.token, s.server.URL)
	if err != nil {
		s.t.Fatalf("dial: %v", err)
	}
	s.t.Cleanup(func() { ws.Close() })

	open := receive(s.t, ws)
	var hello struct {
		SID          string   `json:"sid"`
		Upgrades     []string `json:"upgrades"`
		PingInterval int      `json:"pingInterval"`
	}
	if !strings.HasPrefix(open, "0") || json.Unmarshal([]byte(open[1:]), &hello) != nil || hello.SID == "" || hello.PingInterval <= 0 {
		s.t.Fatalf("the open packet: %s", open)
	}
	if err := websocket.Message.Send(ws, socketConnect); err != nil {
		s.t.Fatal(err)
	}
	if ack := receive(s.t, ws); !strings.HasPrefix(ack, socketConnect+`{"sid":"`) {
		s.t.Fatalf("the connect ack: %s", ack)
	}
	return ws
}

func TestThePageIsToldTheVersionAndOfAnUpload(t *testing.T) {
	s := newSocketRig(t)
	ws := s.connect()

	var version []json.RawMessage
	if packet := receive(t, ws); !strings.HasPrefix(packet, socketEvent) ||
		json.Unmarshal([]byte(packet[2:]), &version) != nil || string(version[0]) != `"on_server_version"` {
		t.Fatalf("first event: %s", packet)
	}

	w := s.upload("lake.jpg", "lake", map[string]string{"fileCreatedAt": "2026-12-19T16:30:00.000Z"})
	id := decode[map[string]string](t, w, http.StatusCreated)["id"]
	var event []json.RawMessage
	packet := receive(t, ws)
	if json.Unmarshal([]byte(strings.TrimPrefix(packet, socketEvent)), &event) != nil || string(event[0]) != `"on_upload_success"` {
		t.Fatalf("after an upload: %s", packet)
	}
	var asset assetDTO
	if json.Unmarshal(event[1], &asset) != nil || asset.ID != id || asset.OriginalFileName != "lake.jpg" {
		t.Errorf("the event carried %s", event[1])
	}

	// And the apps that keep their own copy are told to come and ask.
	if packet := receive(t, ws); !strings.Contains(packet, `"on_album_update"`) {
		t.Errorf("after an upload: %s", packet)
	}

	// A heartbeat from the page is answered.
	websocket.Message.Send(ws, enginePing)
	if got := receive(t, ws); got != enginePong {
		t.Errorf("a ping was answered %q", got)
	}
}

func TestASocketIsOnlyForALiveSessionFromThePage(t *testing.T) {
	s := newSocketRig(t)
	if _, err := s.dial("not-a-token", s.server.URL); err == nil {
		t.Error("a socket opened with no session")
	}
	if _, err := s.dial(s.token, "http://elsewhere.example"); err == nil {
		t.Error("a socket opened from another origin")
	}
	// Asked for as anything but a WebSocket, it is refused in words.
	req, _ := http.NewRequest(http.MethodGet, s.server.URL+"/api/socket.io/?EIO=4&transport=polling", nil)
	req.Header.Set(headerUserToken, s.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("long polling: %d", res.StatusCode)
	}
}

func TestASocketClosesWhenItsSessionEnds(t *testing.T) {
	s := newSocketRig(t)
	s.api.socket.pingEvery = 20 * time.Millisecond
	ws := s.connect()
	receive(t, ws) // the version

	s.sessions.Logout(s.token)
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var packet string
		if err := websocket.Message.Receive(ws, &packet); err != nil {
			break // closed, which is what was wanted
		}
		if packet != enginePing {
			t.Fatalf("a page whose session ended was sent %s", packet)
		}
	}

	// And an event after that reaches nobody.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.api.socket.mu.Lock()
		open := len(s.api.socket.conns)
		s.api.socket.mu.Unlock()
		if open == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the socket is still held after its session ended")
}

// events reads a socket until it has been quiet for a moment and answers
// with the names of the events that came.
func events(t *testing.T, ws *websocket.Conn) []string {
	t.Helper()
	var names []string
	for {
		_ = ws.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		var packet string
		if err := websocket.Message.Receive(ws, &packet); err != nil {
			return names
		}
		var event []json.RawMessage
		if json.Unmarshal([]byte(strings.TrimPrefix(packet, socketEvent)), &event) != nil || len(event) == 0 {
			t.Fatalf("not an event: %s", packet)
		}
		names = append(names, strings.Trim(string(event[0]), `"`))
	}
}

func TestAppsAreToldOfEveryChangeToAnAlbum(t *testing.T) {
	s := newSocketRig(t)
	ws := s.connect()
	if got := events(t, ws); len(got) != 1 || got[0] != "on_server_version" {
		t.Fatalf("on connecting: %v", got)
	}
	lake := decode[map[string]string](t, s.upload("lake.jpg", "lake", nil), http.StatusCreated)["id"]
	events(t, ws) // the upload's own

	told := func(what string, w *httptest.ResponseRecorder, status int, want bool) {
		t.Helper()
		if w.Code != status {
			t.Fatalf("%s: %d %s", what, w.Code, w.Body.String())
		}
		got := events(t, ws)
		if want && (len(got) != 1 || got[0] != "on_album_update") {
			t.Errorf("%s: the apps were sent %v", what, got)
		}
		if !want && len(got) != 0 {
			t.Errorf("%s changed nothing, and the apps were sent %v", what, got)
		}
	}

	w := s.json(http.MethodPost, "/api/albums", `{"albumName":"Tahoe"}`)
	told("making an album", w, http.StatusCreated, true)
	id := decode[albumDTO](t, w, http.StatusCreated).ID

	told("renaming it", s.json(http.MethodPatch, "/api/albums/"+id, `{"albumName":"Tahoe 2026"}`), http.StatusOK, true)
	told("adding a picture", s.json(http.MethodPut, "/api/albums/"+id+"/assets", `{"ids":["`+lake+`"]}`), http.StatusOK, true)
	told("adding it again", s.json(http.MethodPut, "/api/albums/"+id+"/assets", `{"ids":["`+lake+`"]}`), http.StatusOK, false)
	told("adding it to several", s.json(http.MethodPut, "/api/albums/assets", `{"albumIds":["`+id+`"],"assetIds":["`+lake+`"]}`), http.StatusOK, false)
	told("taking it out", s.json(http.MethodDelete, "/api/albums/"+id+"/assets", `{"ids":["`+lake+`"]}`), http.StatusOK, true)
	told("taking it out again", s.json(http.MethodDelete, "/api/albums/"+id+"/assets", `{"ids":["`+lake+`"]}`), http.StatusOK, false)
	told("adding it to several", s.json(http.MethodPut, "/api/albums/assets", `{"albumIds":["`+id+`"],"assetIds":["`+lake+`"]}`), http.StatusOK, true)
	told("a refused change", s.json(http.MethodPatch, "/api/albums/"+id, `{"description":"the lake"}`), http.StatusBadRequest, false)
	told("deleting it", s.json(http.MethodDelete, "/api/albums/"+id, ""), http.StatusNoContent, true)
}

func TestAChangeMadeElsewhereIsAnnouncedOnRequest(t *testing.T) {
	r := newRig(t)
	h := NewHandler(Options{Library: r.lib, Sessions: r.sessions})
	h.Changed() // nobody listening: nothing to do, and no harm
	r.handler = h
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	s := &socketRig{rig: r, api: h.api, server: server}
	ws := s.connect()
	events(t, ws)

	h.Changed()
	if got := events(t, ws); len(got) != 1 || got[0] != "on_album_update" {
		t.Errorf("after Changed the apps were sent %v", got)
	}
}

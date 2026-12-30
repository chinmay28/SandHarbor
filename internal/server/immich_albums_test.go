package server

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// phone is Immich's phone app as far as albums go: the socket it listens
// on for "something changed", and the copy of the library it keeps from the
// sync feed. Unlike synced, it does not start afresh each time: it is sent
// what changed since it last asked, as a phone that stays signed in is.
type phone struct {
	t  *testing.T
	i  *immichClient
	ws *websocket.Conn
	// albums are the names of the albums it holds, by ID, and links the
	// pictures in each, as "album/asset".
	albums map[string]string
	links  map[string]bool
}

// newPhone signs a phone's socket in to the Immich API, which has to be on
// a real listener for that.
func newPhone(t *testing.T, i *immichClient) *phone {
	t.Helper()
	server := httptest.NewServer(i.handler)
	t.Cleanup(server.Close)
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(server.URL, "http")+"/api/socket.io/?EIO=4&transport=websocket", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Header.Set("Cookie", "immich_access_token="+i.token)
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatalf("the phone's socket: %v", err)
	}
	t.Cleanup(func() { ws.Close() })
	p := &phone{t: t, i: i, ws: ws, albums: map[string]string{}, links: map[string]bool{}}
	var open string
	if err := websocket.Message.Receive(ws, &open); err != nil || !strings.HasPrefix(open, "0") {
		t.Fatalf("the socket's open packet: %q %v", open, err)
	}
	if err := websocket.Message.Send(ws, "40"); err != nil {
		t.Fatal(err)
	}
	p.heard() // the connect's answer and the server's version
	return p
}

// heard reads the socket until it has been quiet for a moment and reports
// whether the phone was told to sync.
func (p *phone) heard() bool {
	p.t.Helper()
	told := false
	for {
		_ = p.ws.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		var packet string
		if err := websocket.Message.Receive(p.ws, &packet); err != nil {
			return told
		}
		told = told || strings.Contains(packet, `"on_album_update"`)
	}
}

// sync asks for what changed, applies it, and acknowledges it.
func (p *phone) sync() {
	p.t.Helper()
	w := p.i.send(http.MethodPost, "/api/sync/stream", strings.NewReader(
		`{"types":["AuthUsersV2","UsersV1","AssetsV2","AssetExifsV1","AlbumsV3","AlbumUsersV1","AlbumToAssetsV1"]}`), "application/json")
	if w.Code != http.StatusOK {
		p.t.Fatalf("sync: %d %s", w.Code, w.Body.String())
	}
	var acks []string
	lines := bufio.NewScanner(w.Body)
	for lines.Scan() {
		var line struct {
			Type string
			Ack  string
			Data struct{ ID, Name, AlbumID, AssetID string }
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			p.t.Fatalf("not a sync line: %s", lines.Text())
		}
		switch line.Type {
		case "AlbumV3":
			p.albums[line.Data.ID] = line.Data.Name
		case "AlbumDeleteV1":
			delete(p.albums, line.Data.AlbumID)
			for link := range p.links {
				if strings.HasPrefix(link, line.Data.AlbumID+"/") {
					delete(p.links, link)
				}
			}
		case "AlbumToAssetV1":
			p.links[line.Data.AlbumID+"/"+line.Data.AssetID] = true
		case "AlbumToAssetDeleteV1":
			delete(p.links, line.Data.AlbumID+"/"+line.Data.AssetID)
		}
		acks = append(acks, line.Ack)
	}
	body, _ := json.Marshal(map[string][]string{"acks": acks})
	if w := p.i.send(http.MethodPost, "/api/sync/ack", strings.NewReader(string(body)), "application/json"); w.Code != http.StatusNoContent {
		p.t.Fatalf("ack: %d %s", w.Code, w.Body.String())
	}
}

// album is the ID the phone knows an album of this name by, or "".
func (p *phone) album(name string) string {
	for id, n := range p.albums {
		if n == name {
			return id
		}
	}
	return ""
}

// An album changed in SAND Gallery reaches an Immich app that is already
// signed in: the app is told to ask, and what it is then sent is the change.
func TestAnAlbumChangedInSandGalleryReachesASignedInImmichApp(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	lake, _, _ := i.upload("lake.jpg", picture(t, 30, 20, 1), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))
	p := newPhone(t, i)
	p.sync()
	if len(p.albums) != 0 {
		t.Fatalf("a phone with albums before there are any: %v", p.albums)
	}

	// step makes a change in SAND Gallery and has the phone do what it does
	// on being told of one.
	step := func(what, method, path string, payload any, status int) map[string]any {
		t.Helper()
		w, body := c.json(method, path, payload)
		if w.Code != status {
			t.Fatalf("%s: %d %s", what, w.Code, w.Body.String())
		}
		if !p.heard() {
			t.Errorf("%s in SAND Gallery: the Immich app was not told", what)
		}
		p.sync()
		return body
	}
	galleryID := func(body map[string]any, name string) string {
		for _, a := range body["albums"].([]any) {
			if a := a.(map[string]any); a["name"] == name {
				return a["id"].(string)
			}
		}
		t.Fatalf("no album called %s in %v", name, body)
		return ""
	}

	body := step("making an album", http.MethodPost, "/api/gallery/albums", map[string]any{"name": "Family"}, http.StatusCreated)
	family := galleryID(body, "Family")
	id := p.album("Family")
	if id == "" || len(p.links) != 0 {
		t.Fatalf("after an album was made the phone holds %v %v", p.albums, p.links)
	}

	step("adding a picture", http.MethodPost, "/api/gallery/albums/"+family+"/items", map[string]any{"add": []string{lake}}, http.StatusOK)
	if !p.links[id+"/"+lake] {
		t.Errorf("after a picture was added the phone holds %v", p.links)
	}

	step("renaming it", http.MethodPatch, "/api/gallery/albums/"+family, map[string]any{"name": "Family 2026"}, http.StatusOK)
	if p.album("Family 2026") != id || len(p.albums) != 1 {
		t.Errorf("after a rename the phone holds %v", p.albums)
	}

	step("taking the picture out", http.MethodPost, "/api/gallery/albums/"+family+"/items", map[string]any{"remove": []string{lake}}, http.StatusOK)
	if len(p.links) != 0 {
		t.Errorf("after a picture was taken out the phone holds %v", p.links)
	}

	step("deleting it", http.MethodDelete, "/api/gallery/albums/"+family, nil, http.StatusOK)
	if len(p.albums) != 0 {
		t.Errorf("after the album was deleted the phone holds %v", p.albums)
	}

	// A change that is refused changes nothing, and nobody is told.
	if w, _ := c.json(http.MethodPatch, "/api/gallery/albums/nothing", map[string]any{"name": "x"}); w.Code != http.StatusNotFound {
		t.Fatalf("renaming an album that is not there: %d", w.Code)
	}
	if p.heard() {
		t.Error("the Immich app was told of a change that was refused")
	}
}

// With Immich's API not served there is nobody to tell, and album changes
// go on as before.
func TestAlbumChangesNeedNoImmich(t *testing.T) {
	c := newTestClient(t)
	c.setup(immichPassword, 3)
	if w, _ := c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"}); w.Code != http.StatusOK {
		t.Fatalf("setting the gallery up: %d %s", w.Code, w.Body.String())
	}
	if w, _ := c.json(http.MethodPost, "/api/gallery/albums", map[string]any{"name": "Family"}); w.Code != http.StatusCreated {
		t.Fatalf("an album: %d %s", w.Code, w.Body.String())
	}
}

package immich

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// phone is an Immich app's copy of the library, kept the way the app keeps
// it: lines are taken a run of one kind at a time, each run is applied and
// then its last line acknowledged.
type phone struct {
	t     *testing.T
	r     *rig
	users map[string]bool
	// names is every name a user has been sent under.
	names  map[string]bool
	assets map[string]syncAssetDTO
	exifs  map[string]syncExifDTO
	albums map[string]syncAlbumDTO
	owners map[string]string
	links  map[string]bool
	meta   map[string]bool
	// lines counts what each sync was sent, by kind.
	lines map[string]int
	// stopAfter has the phone stop — the app killed, the network gone —
	// once it has applied this many runs, without acknowledging the last.
	stopAfter int
	complete  bool
}

func newPhone(t *testing.T, r *rig) *phone {
	return &phone{
		t: t, r: r, users: map[string]bool{},
		assets: map[string]syncAssetDTO{}, exifs: map[string]syncExifDTO{},
		albums: map[string]syncAlbumDTO{}, owners: map[string]string{},
		links: map[string]bool{}, meta: map[string]bool{},
	}
}

// phoneAsks is what Immich's app asks for, every kind it knows.
var phoneAsks = []string{
	"AuthUsersV2", "UsersV1", "AssetsV2", "AssetExifsV1", "AssetEditsV1", "AssetMetadataV1",
	"PartnersV1", "PartnerAssetsV2", "PartnerAssetExifsV1", "AlbumsV3", "AlbumUsersV1",
	"AlbumAssetsV2", "AlbumAssetExifsV1", "AlbumToAssetsV1", "MemoriesV2", "MemoryToAssetsV2",
	"StacksV1", "PartnerStacksV1", "UserMetadataV1", "PeopleV1", "AssetFacesV3", "AssetOcrV1", "PendingResetV1",
}

type syncLine struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
	Ack  string          `json:"ack"`
}

// sync asks for what has changed and takes it in.
func (p *phone) sync() {
	p.t.Helper()
	body, _ := json.Marshal(map[string]any{"types": phoneAsks})
	w := p.r.do(http.MethodPost, "/api/sync/stream", bytes.NewReader(body), "Content-Type", "application/json")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/jsonlines+json" {
		p.t.Fatalf("sync: %d %s %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	p.lines, p.complete = map[string]int{}, false
	var run []syncLine
	runs := 0
	finish := func() bool {
		if len(run) == 0 {
			return true
		}
		for _, line := range run {
			p.apply(line)
		}
		if runs++; p.stopAfter > 0 && runs >= p.stopAfter {
			return false
		}
		ack, _ := json.Marshal(map[string]any{"acks": []string{run[len(run)-1].Ack}})
		if w := p.r.do(http.MethodPost, "/api/sync/ack", bytes.NewReader(ack), "Content-Type", "application/json"); w.Code != http.StatusNoContent {
			p.t.Fatalf("ack: %d %s", w.Code, w.Body.String())
		}
		run = run[:0]
		return true
	}
	lines := bufio.NewScanner(w.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var line syncLine
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil || line.Type == "" || line.Ack == "" {
			p.t.Fatalf("not a sync line: %s", lines.Text())
		}
		p.lines[line.Type]++
		if len(run) > 0 && run[0].Type != line.Type && !finish() {
			return
		}
		run = append(run, line)
	}
	finish()
}

func (p *phone) apply(line syncLine) {
	p.t.Helper()
	read := func(out any) {
		dec := json.NewDecoder(bytes.NewReader(line.Data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(out); err != nil {
			p.t.Fatalf("%s: %v: %s", line.Type, err, line.Data)
		}
	}
	var ref struct{ AssetID, AlbumID, UserID, Role, Key string }
	switch line.Type {
	case syncAuthUserV2, syncUserV1:
		var u struct{ ID, Name string }
		json.Unmarshal(line.Data, &u)
		p.users[u.ID] = true
		if p.names == nil {
			p.names = map[string]bool{}
		}
		p.names[u.Name] = true
	case syncAssetV2:
		var a syncAssetDTO
		read(&a)
		// The app's database holds one asset to a checksum, and refuses the
		// whole batch — and with it the sync — for a second.
		for id, held := range p.assets {
			if id != a.ID && held.Checksum == a.Checksum {
				p.t.Fatalf("the phone was sent %s with the checksum it holds %s under: its database refuses that", a.ID, id)
			}
		}
		p.assets[a.ID] = a
	case syncAssetDeleteV1:
		json.Unmarshal(line.Data, &ref)
		// An app drops an asset's details and its places in albums with it.
		delete(p.assets, ref.AssetID)
		delete(p.exifs, ref.AssetID)
		for link := range p.links {
			if strings.HasSuffix(link, "/"+ref.AssetID) {
				delete(p.links, link)
			}
		}
	case syncAssetExifV1:
		var x syncExifDTO
		read(&x)
		if _, ok := p.assets[x.AssetID]; !ok {
			p.t.Errorf("details of %s arrived before the asset", x.AssetID)
		}
		p.exifs[x.AssetID] = x
	case syncAlbumV3:
		var a syncAlbumDTO
		read(&a)
		p.albums[a.ID] = a
	case syncAlbumDeleteV1:
		json.Unmarshal(line.Data, &ref)
		delete(p.albums, ref.AlbumID)
		delete(p.owners, ref.AlbumID)
		for link := range p.links {
			if strings.HasPrefix(link, ref.AlbumID+"/") {
				delete(p.links, link)
			}
		}
	case syncAlbumUserV1:
		json.Unmarshal(line.Data, &ref)
		if _, ok := p.albums[ref.AlbumID]; !ok || !p.users[ref.UserID] {
			p.t.Errorf("a member of %s arrived before the album or the user", ref.AlbumID)
		}
		p.owners[ref.AlbumID] = ref.UserID + " " + ref.Role
	case syncAlbumToAssetV1:
		json.Unmarshal(line.Data, &ref)
		if _, ok := p.albums[ref.AlbumID]; !ok {
			p.t.Errorf("a picture arrived in %s before the album", ref.AlbumID)
		}
		if _, ok := p.assets[ref.AssetID]; !ok {
			p.t.Errorf("%s arrived in an album before it arrived", ref.AssetID)
		}
		p.links[ref.AlbumID+"/"+ref.AssetID] = true
	case syncAlbumToAssetDelete:
		json.Unmarshal(line.Data, &ref)
		delete(p.links, ref.AlbumID+"/"+ref.AssetID)
	case syncUserMetadataV1:
		json.Unmarshal(line.Data, &ref)
		p.meta[ref.Key] = true
	case syncCompleteV1:
		p.complete = true
	default:
		p.t.Errorf("a line of a kind the app was not expected to be sent: %s", line.Type)
	}
}

// agrees checks the phone's copy against the library itself.
func (p *phone) agrees() {
	p.t.Helper()
	snap, _ := p.r.lib.Snapshot(nil)
	sums, _ := syncChecksums(snap.Assets)
	if len(p.assets) != len(snap.Assets) || len(p.exifs) != len(snap.Assets) {
		p.t.Errorf("the phone has %d assets and %d details; the library has %d", len(p.assets), len(p.exifs), len(snap.Assets))
	}
	for _, a := range snap.Assets {
		if got, want := p.assets[a.ID], syncAssetOf(a, sums[a.ID]); !jsonEqual(got, want) {
			p.t.Errorf("asset %s: the phone has %+v, the library %+v", a.ID, got, want)
		}
	}
	links := 0
	if len(p.albums) != len(snap.Albums) {
		p.t.Errorf("the phone has %d albums; the library has %d", len(p.albums), len(snap.Albums))
	}
	for _, a := range snap.Albums {
		if got, want := p.albums[a.ID], syncAlbumOf(a.Album); !jsonEqual(got, want) {
			p.t.Errorf("album %s: the phone has %+v, the library %+v", a.ID, got, want)
		}
		if p.owners[a.ID] != OwnerID+" owner" {
			p.t.Errorf("album %s is owned by %q", a.ID, p.owners[a.ID])
		}
		for _, item := range a.Items {
			links++
			if !p.links[a.ID+"/"+item] {
				p.t.Errorf("the phone does not have %s in album %s", item, a.ID)
			}
		}
	}
	if len(p.links) != links {
		p.t.Errorf("the phone has %d pictures in albums; the library has %d", len(p.links), links)
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestAPhoneIsSentTheLibraryAndThenOnlyWhatChanges(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	clip := r.lib.add("clip.mp4", dec18, "clip")
	old := r.lib.add("old.jpg", jul04, "old")
	album := decode[albumDTO](t, r.json(http.MethodPost, "/api/albums", `{"albumName":"Tahoe","assetIds":["`+lake+`","`+clip+`"]}`), http.StatusCreated)

	p := newPhone(t, r)
	p.sync()
	p.agrees()
	if !p.complete || !p.users[OwnerID] || !p.meta["preferences"] {
		t.Errorf("first sync: complete %v, users %v, metadata %v", p.complete, p.users, p.meta)
	}
	if p.lines[syncAssetV2] != 3 || p.lines[syncAlbumV3] != 1 || p.lines[syncAlbumToAssetV1] != 2 {
		t.Errorf("first sync sent %v", p.lines)
	}
	if a := p.assets[clip]; a.Type != "VIDEO" || a.OwnerID != OwnerID || a.Visibility != "timeline" || a.FileCreatedAt != "2026-12-18T09:10:00.000Z" {
		t.Errorf("the video as the phone has it: %+v", a)
	}

	// Nothing has changed, and nothing is said but that.
	p.sync()
	if len(p.lines) != 1 || p.lines[syncCompleteV1] != 1 {
		t.Errorf("a sync with nothing new sent %v", p.lines)
	}

	// One picture added, one measured, one deleted, one taken out of the
	// album, the album renamed.
	hill := r.lib.add("hill.jpg", dec19.Add(time.Hour), "hill")
	a := r.lib.assets[lake]
	a.Width, a.Height, a.SHA1 = 1600, 1067, "da39a3ee5e6b4b0d3255bfef95601890afd80709"
	r.lib.assets[lake] = a
	r.json(http.MethodDelete, "/api/assets", `{"ids":["`+old+`"]}`)
	r.json(http.MethodDelete, "/api/albums/"+album.ID+"/assets", `{"ids":["`+clip+`"]}`)
	r.json(http.MethodPatch, "/api/albums/"+album.ID, `{"albumName":"Tahoe 2026"}`)
	p.sync()
	p.agrees()
	want := map[string]int{
		syncAssetV2: 2, syncAssetExifV1: 2, syncAssetDeleteV1: 1,
		syncAlbumV3: 1, syncAlbumToAssetDelete: 1, syncCompleteV1: 1,
		// How much the owner has stored has changed with the library.
		syncAuthUserV2: 1,
	}
	if !jsonEqual(p.lines, want) {
		t.Errorf("the sync after the changes sent %v, want %v", p.lines, want)
	}
	if got := p.assets[lake]; got.Checksum != "2jmj7l5rSw0yVb/vlWAYkK/YBwk=" || *got.Width != 1600 {
		t.Errorf("the picture once measured: %+v", got)
	}
	_ = hill

	// The album goes, and what was in it with it.
	r.do(http.MethodDelete, "/api/albums/"+album.ID, nil)
	p.sync()
	p.agrees()
	if p.lines[syncAlbumDeleteV1] != 1 {
		t.Errorf("after the album was deleted: %v", p.lines)
	}
}

func TestAPhoneThatStopsHalfwayIsSentTheRestAgain(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 5; i++ {
		r.lib.add("p"+string(rune('a'+i))+".jpg", dec19.Add(time.Duration(i)*time.Hour), "x")
	}
	p := newPhone(t, r)
	// The app applies the users and the assets, and dies before it has
	// acknowledged the assets.
	p.stopAfter = 3
	p.sync()
	if len(p.assets) != 5 || p.complete {
		t.Fatalf("the interrupted sync: %d assets, complete %v", len(p.assets), p.complete)
	}
	// What it never acknowledged is sent again; what it did is not.
	p.stopAfter = 0
	p.sync()
	p.agrees()
	if p.lines[syncAssetV2] != 5 || p.lines[syncAuthUserV2] != 0 || p.lines[syncUserV1] != 0 {
		t.Errorf("the sync after an interrupted one sent %v", p.lines)
	}
	p.sync()
	if len(p.lines) != 1 {
		t.Errorf("and the one after that: %v", p.lines)
	}
}

func TestAPhoneCanAskForEverythingAgain(t *testing.T) {
	r := newRig(t)
	r.lib.add("lake.jpg", dec19, "lake")
	p := newPhone(t, r)
	p.sync()

	acks := decode[[]map[string]string](t, r.do(http.MethodGet, "/api/sync/ack", nil), http.StatusOK)
	kinds := []string{}
	for _, ack := range acks {
		kinds = append(kinds, ack["type"])
		if !strings.HasPrefix(ack["ack"], ack["type"]+"|") {
			t.Errorf("ack %v", ack)
		}
	}
	sort.Strings(kinds)
	if strings.Join(kinds, " ") != "AssetExifV1 AssetV2 AuthUserV2 SyncCompleteV1 UserMetadataV1 UserV1" {
		t.Errorf("acknowledged: %v", kinds)
	}

	// One kind forgotten is that kind sent again.
	if w := r.json(http.MethodDelete, "/api/sync/ack", `{"types":["AssetV2","AssetV1"]}`); w.Code != http.StatusNoContent {
		t.Fatalf("delete acks: %d", w.Code)
	}
	p.sync()
	if p.lines[syncAssetV2] != 1 || p.lines[syncAssetExifV1] != 0 {
		t.Errorf("after forgetting the assets: %v", p.lines)
	}
	// Everything forgotten — by any of the three ways an app says so — is
	// everything sent again.
	for name, forget := range map[string]func(){
		"no types":      func() { r.do(http.MethodDelete, "/api/sync/ack", nil) },
		"a reset ack":   func() { r.json(http.MethodPost, "/api/sync/ack", `{"acks":["SyncResetV1|reset"]}`) },
		"a stale ack":   func() { r.json(http.MethodPost, "/api/sync/ack", `{"acks":["AssetV2|1-0","nonsense","AssetV2|x-y"]}`) },
		"reset: true":   nil,
		"a new sign-in": nil,
	} {
		before := p.lines
		switch name {
		case "reset: true":
			r.json(http.MethodPost, "/api/sync/stream", `{"types":["AssetsV2"],"reset":true}`)
		case "a new sign-in":
			r.token, _ = r.sessions.Login(rigPassword)
		default:
			forget()
		}
		p.sync()
		sentAll := p.lines[syncAssetV2] == 1 && p.lines[syncUserV1] == 1
		if name == "a stale ack" {
			// An acknowledgement of a line this stream never sent changes
			// nothing.
			if sentAll {
				t.Errorf("after %s everything was sent again: %v", name, p.lines)
			}
			continue
		}
		if !sentAll {
			t.Errorf("after %s: %v (before: %v)", name, p.lines, before)
		}
	}
	// States of sessions that have ended are not kept.
	r.sessions.Logout(r.token)
	r.token, _ = r.sessions.Login(rigPassword)
	p.sync()
	api := r.api
	api.sync.mu.Lock()
	held := len(api.sync.states)
	api.sync.mu.Unlock()
	if held > 2 {
		t.Errorf("%d sessions' states are held", held)
	}
}

func TestSyncNeedsASessionAndALibrary(t *testing.T) {
	r := newRig(t)
	r.token = "nobody"
	if w := r.json(http.MethodPost, "/api/sync/stream", `{"types":["AssetsV2"]}`); w.Code != http.StatusUnauthorized {
		t.Errorf("sync with no session: %d", w.Code)
	}
}

func TestFoldersAreTheFoldersThatHoldPictures(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	r.lib.add("hill.jpg", dec18, "hill")
	a := r.lib.assets[lake]
	a.Path = "/Photos/Trips/Tahoe/lake.jpg"
	r.lib.assets[lake] = a

	folders := decode[[]string](t, r.do(http.MethodGet, "/api/view/folder/unique-paths", nil), http.StatusOK)
	if strings.Join(folders, " ") != "/Photos /Photos/Trips/Tahoe" {
		t.Errorf("folders: %v", folders)
	}
	// Immich's page asks with or without the slashes.
	for _, asked := range []string{"/Photos/Trips/Tahoe", "Photos/Trips/Tahoe/"} {
		in := decode[[]assetDTO](t, r.do(http.MethodGet, "/api/view/folder?path="+asked, nil), http.StatusOK)
		if len(in) != 1 || in[0].ID != lake {
			t.Errorf("folder %s: %+v", asked, in)
		}
	}
	// A folder with only folders in it holds no pictures itself.
	if in := decode[[]assetDTO](t, r.do(http.MethodGet, "/api/view/folder?path=/Photos/Trips", nil), http.StatusOK); len(in) != 0 {
		t.Errorf("a folder of folders: %+v", in)
	}
	prefs := decode[map[string]map[string]any](t, r.do(http.MethodGet, "/api/users/me/preferences", nil), http.StatusOK)
	if prefs["folders"]["enabled"] != true {
		t.Errorf("the folder view is off: %v", prefs["folders"])
	}
}

func TestSeveralPicturesDownloadAsOneArchive(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("IMG_1.jpg", dec19, "the lake")
	hill := r.lib.add("IMG_1.jpg", dec18, "the hill, which is larger")
	album := decode[albumDTO](t, r.json(http.MethodPost, "/api/albums", `{"albumName":"Tahoe","assetIds":["`+lake+`"]}`), http.StatusCreated)

	type plan struct {
		TotalSize int64
		Archives  []struct {
			AssetIDs []string
			Size     int64
		}
	}
	all := decode[plan](t, r.json(http.MethodPost, "/api/download/info", `{"assetIds":["`+lake+`","`+hill+`","nothing"]}`), http.StatusCreated)
	if all.TotalSize != 33 || len(all.Archives) != 1 || len(all.Archives[0].AssetIDs) != 2 {
		t.Errorf("the plan: %+v", all)
	}
	// An archive is no larger than the client says it can take.
	split := decode[plan](t, r.json(http.MethodPost, "/api/download/info", `{"userId":"`+OwnerID+`","archiveSize":10}`), http.StatusCreated)
	if len(split.Archives) != 2 {
		t.Errorf("split at ten bytes: %+v", split)
	}
	ofAlbum := decode[plan](t, r.json(http.MethodPost, "/api/download/info", `{"albumId":"`+album.ID+`"}`), http.StatusCreated)
	if ofAlbum.TotalSize != 8 {
		t.Errorf("the album's plan: %+v", ofAlbum)
	}
	if w := r.json(http.MethodPost, "/api/download/info", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("a plan of nothing: %d", w.Code)
	}

	w := r.json(http.MethodPost, "/api/download/archive", `{"assetIds":["`+lake+`","`+hill+`"]}`)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("the archive: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("not a zip: %v", err)
	}
	got := map[string]string{}
	for _, f := range archive.File {
		src, _ := f.Open()
		data, _ := io.ReadAll(src)
		got[f.Name] = string(data)
	}
	// Two files of one name are both there.
	if len(got) != 2 || got["IMG_1.jpg"] != "the lake" || got["IMG_1+1.jpg"] != "the hill, which is larger" {
		t.Errorf("the archive holds %v", got)
	}
	if w := r.json(http.MethodPost, "/api/download/archive", `{"assetIds":["nothing"]}`); w.Code != http.StatusBadRequest {
		t.Errorf("an archive of what is not there: %d", w.Code)
	}
}

// A vault may hold the same picture under two names, in two folders. Immich
// never does, and its app's database is built on that: two assets with one
// checksum are refused, and the sync with them.
func TestAPhoneIsNeverSentOneChecksumTwice(t *testing.T) {
	r := newRig(t)
	first := r.lib.add("lake.jpg", dec19, "the same bytes")
	second := r.lib.add("lake (copy).jpg", dec19, "the same bytes")
	third := r.lib.add("lake (another).jpg", dec19, "the same bytes")
	r.lib.add("hill.jpg", dec19, "other bytes")
	p := newPhone(t, r)
	p.sync()
	p.agrees()
	if len(p.assets) != 4 {
		t.Fatalf("the phone holds %d assets, want all 4", len(p.assets))
	}
	// One of them carries the bytes' own checksum, which is the one the
	// phone knows its copy of the picture by.
	own := wireChecksum(r.lib.assets[first])
	if p.assets[first].Checksum != own || p.assets[second].Checksum == own || p.assets[third].Checksum == own {
		t.Errorf("checksums: %s %s %s, want only the first to be %s",
			p.assets[first].Checksum, p.assets[second].Checksum, p.assets[third].Checksum, own)
	}

	// The one that carried it goes, and another carries it from then on.
	r.do(http.MethodDelete, "/api/assets", strings.NewReader(`{"ids":["`+first+`"]}`))
	p.sync()
	p.agrees()
	if p.assets[second].Checksum != own {
		t.Errorf("after the first was deleted the second has %s", p.assets[second].Checksum)
	}

	// A file that sorts before it turns up with the same bytes — stored
	// through the vault, which refuses nothing — and takes the checksum
	// over. The phone is told of the one giving it up first.
	r.lib.mu.Lock()
	early := r.lib.assets[second]
	early.ID, early.Name = "00000000-0000-4000-8000-000000000000", "lake (first).jpg"
	r.lib.assets[early.ID] = early
	r.lib.mu.Unlock()
	p.sync()
	p.agrees()
	if p.assets[early.ID].Checksum != own || p.assets[second].Checksum == own {
		t.Errorf("after an earlier file arrived: %s and %s", p.assets[early.ID].Checksum, p.assets[second].Checksum)
	}
}

// Immich's app has one place a server can say which server it is: the name
// of the account. The version it shows as the server's is Immich's.
func TestTheAccountIsNamedForTheServerAnswering(t *testing.T) {
	r := newRig(t)
	const name = "SAND Vault v2026.12.1"

	var me struct{ Name string }
	read := func(path string, out any) {
		t.Helper()
		if err := json.Unmarshal(r.do(http.MethodGet, path, nil).Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	read("/api/users/me", &me)
	if me.Name != name {
		t.Errorf("users/me is named %q", me.Name)
	}
	var version struct{ Major, Minor, Patch int }
	read("/api/server/version", &version)
	if got := fmt.Sprintf("%d.%d.%d", version.Major, version.Minor, version.Patch); got != APIVersion {
		t.Errorf("the server's version is %s, want Immich's %s", got, APIVersion)
	}

	// A phone is sent the name, and sent it again when the server is a
	// newer one.
	p := newPhone(t, r)
	p.sync()
	if !p.names[name] {
		t.Errorf("the phone was told of %v", p.names)
	}
	r.api.OwnerName = "SAND Vault v2026.12.2"
	p.sync()
	if !p.names["SAND Vault v2026.12.2"] || p.lines[syncUserV1] != 1 {
		t.Errorf("after an upgrade the phone was told of %v in %v", p.names, p.lines)
	}

	// With no name given, it is the plain one.
	r.api.OwnerName = ""
	read("/api/users/me", &me)
	if me.Name != ownerName {
		t.Errorf("with no name given, users/me is named %q", me.Name)
	}
}

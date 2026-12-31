package immich

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// decode reads a JSON answer, failing the test if it is not the status
// expected.
func decode[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var out T
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("answer is not JSON: %v: %s", err, w.Body.String())
	}
	return out
}

var (
	dec19 = time.Date(2026, 12, 19, 16, 30, 0, 0, time.UTC)
	dec18 = time.Date(2026, 12, 18, 9, 10, 0, 0, time.UTC)
	jul04 = time.Date(2019, 7, 4, 12, 0, 0, 0, time.UTC)
)

func TestSigningInOpensASessionAndSaysSoThreeWays(t *testing.T) {
	r := newRig(t)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"email":"whoever@example.com","password":"`+rigPassword+`"}`))
	w := httptest.NewRecorder()
	r.handler.ServeHTTP(w, req)
	got := decode[map[string]any](t, w, http.StatusCreated)
	token, _ := got["accessToken"].(string)
	if token == "" || got["userId"] != OwnerID {
		t.Fatalf("login answered %v", got)
	}

	cookies := map[string]*http.Cookie{}
	for _, c := range w.Result().Cookies() {
		cookies[c.Name] = c
	}
	if c := cookies[cookieAccessToken]; c == nil || c.Value != token || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("the token cookie: %+v", c)
	}
	// The page reads this one to know it is signed in, so a script must be
	// able to.
	if c := cookies[cookieIsAuthenticated]; c == nil || c.Value != "true" || c.HttpOnly {
		t.Errorf("the is-authenticated cookie: %+v", c)
	}

	// The same token is good as a cookie, as either header, as a bearer
	// token, and in the query an <img> uses.
	for name, dress := range map[string]func(*http.Request){
		"cookie":         func(q *http.Request) { q.AddCookie(&http.Cookie{Name: cookieAccessToken, Value: token}) },
		"user header":    func(q *http.Request) { q.Header.Set(headerUserToken, token) },
		"session header": func(q *http.Request) { q.Header.Set(headerSessionToken, token) },
		"bearer":         func(q *http.Request) { q.Header.Set("Authorization", "Bearer "+token) },
		"query":          func(q *http.Request) { q.URL.RawQuery = querySessionKey + "=" + token },
	} {
		q := httptest.NewRequest(http.MethodGet, "/api/users/me", nil)
		dress(q)
		rec := httptest.NewRecorder()
		r.handler.ServeHTTP(rec, q)
		if rec.Code != http.StatusOK {
			t.Errorf("token as %s: %d", name, rec.Code)
		}
	}
}

func TestTheWrongPasswordAndNoSessionAreTurnedAway(t *testing.T) {
	r := newRig(t)
	w := httptest.NewRecorder()
	r.handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"email":"a@b.c","password":"guess"}`)))
	if got := decode[errorDTO](t, w, http.StatusUnauthorized); got.StatusCode != http.StatusUnauthorized || got.Message == "" {
		t.Errorf("a wrong password answered %+v", got)
	}
	if len(w.Result().Cookies()) != 0 {
		t.Error("a wrong password was given cookies")
	}

	for _, path := range []string{"/api/users/me", "/api/timeline/buckets", "/api/albums", "/api/assets/x/original"} {
		w := httptest.NewRecorder()
		r.handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with no session: %d", path, w.Code)
		}
	}
	// What a client asks before it has signed in is answered to anybody.
	for _, path := range []string{"/api/server/ping", "/api/server/version", "/api/server/features", "/api/server/config", "/api/public/config", "/.well-known/immich"} {
		w := httptest.NewRecorder()
		r.handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Errorf("GET %s with no session: %d", path, w.Code)
		}
	}
}

func TestSigningOutEndsTheSession(t *testing.T) {
	r := newRig(t)
	if w := r.do(http.MethodPost, "/api/auth/logout", nil); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := r.do(http.MethodGet, "/api/users/me", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", w.Code)
	}
}

func TestARequestHoldsItsSessionOnlyWhileItRuns(t *testing.T) {
	r := newRig(t)
	r.do(http.MethodGet, "/api/albums", nil)
	if r.sessions.inFlight != 0 {
		t.Errorf("%d requests still held after the answer", r.sessions.inFlight)
	}
}

func TestAChangeFromAnotherSiteIsRefused(t *testing.T) {
	r := newRig(t)
	id := r.lib.add("lake.jpg", dec19, "lake")
	body := `{"ids":["` + id + `"]}`

	w := r.do(http.MethodDelete, "/api/assets", strings.NewReader(body), "Origin", "http://elsewhere.example")
	if w.Code != http.StatusForbidden || len(r.lib.deleted) != 0 {
		t.Fatalf("a delete from another origin: %d, deleted %v", w.Code, r.lib.deleted)
	}
	// The page's own origin, whatever its port, and an app that sends none.
	req := httptest.NewRequest(http.MethodDelete, "/api/assets", strings.NewReader(body))
	req.Host = "vault.local:2283"
	req.Header.Set("Origin", "http://vault.local:2283")
	req.Header.Set(headerUserToken, r.token)
	rec := httptest.NewRecorder()
	r.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("a delete from the page's own origin: %d", rec.Code)
	}
}

func TestTheTimelineIsMonthsThenAMonthInColumns(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	clip := r.lib.add("clip.mp4", dec18, "clip")
	r.lib.add("old.jpg", jul04, "old")
	a := r.lib.assets[lake]
	a.Width, a.Height = 1600, 1067
	r.lib.assets[lake] = a

	buckets := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets", nil), http.StatusOK)
	if len(buckets) != 2 || buckets[0] != (bucketCountDTO{"2026-12-01", 2}) || buckets[1] != (bucketCountDTO{"2019-07-01", 1}) {
		t.Fatalf("buckets: %+v", buckets)
	}
	oldest := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets?order=asc", nil), http.StatusOK)
	if oldest[0].TimeBucket != "2019-07-01" {
		t.Errorf("oldest first: %+v", oldest)
	}

	// A client sends back the bucket name it was given, sometimes as a time.
	for _, name := range []string{"2026-12-01", "2026-12-01T00:00:00.000Z"} {
		b := decode[bucketDTO](t, r.do(http.MethodGet, "/api/timeline/bucket?timeBucket="+name, nil), http.StatusOK)
		if len(b.ID) != 2 || b.ID[0] != lake || b.ID[1] != clip {
			t.Fatalf("bucket %s: %+v", name, b.ID)
		}
		if !b.IsImage[0] || b.IsImage[1] {
			t.Errorf("isImage: %v", b.IsImage)
		}
		if b.FileCreatedAt[0] != "2026-12-19T16:30:00.000Z" || b.OwnerID[0] != OwnerID || b.Visibility[0] != "timeline" {
			t.Errorf("first row: %s %s %s", b.FileCreatedAt[0], b.OwnerID[0], b.Visibility[0])
		}
		// The shape that is known, and a square for the one that is not.
		if got := b.Ratio[0]; got < 1.49 || got > 1.51 {
			t.Errorf("ratio of a 1600×1067 picture: %v", got)
		}
		if b.Ratio[1] != 1 {
			t.Errorf("ratio of a picture of unknown shape: %v", b.Ratio[1])
		}
		// Every column is as long as the month, the ones with nothing to say
		// included: a client indexes them all by row.
		for name, n := range map[string]int{
			"thumbhash": len(b.Thumbhash), "duration": len(b.Duration), "city": len(b.City),
			"stack": len(b.Stack), "livePhotoVideoId": len(b.LivePhotoVideoID), "isTrashed": len(b.IsTrashed),
			"localOffsetHours": len(b.LocalOffsetHours), "createdAt": len(b.CreatedAt),
		} {
			if n != 2 {
				t.Errorf("column %s has %d rows", name, n)
			}
		}
	}

	if w := r.do(http.MethodGet, "/api/timeline/bucket?timeBucket=soon", nil); w.Code != http.StatusBadRequest {
		t.Errorf("a bucket that is not a date: %d", w.Code)
	}
	empty := decode[bucketDTO](t, r.do(http.MethodGet, "/api/timeline/bucket?timeBucket=2001-01-01", nil), http.StatusOK)
	if empty.ID == nil || len(empty.ID) != 0 {
		t.Errorf("an empty month should be empty columns, not null: %+v", empty.ID)
	}
}

func TestTimelinesALibraryNeverHasAreEmptyWithoutAskingIt(t *testing.T) {
	r := newRig(t)
	r.lib.add("lake.jpg", dec19, "lake")
	for _, query := range []string{
		"isFavorite=true", "isTrashed=true", "visibility=archive", "visibility=hidden",
		"visibility=locked&albumId=a",
		"personId=p", "tagId=t", "userId=somebody-else",
	} {
		buckets := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets?"+query, nil), http.StatusOK)
		if len(buckets) != 0 {
			t.Errorf("buckets?%s: %+v", query, buckets)
		}
		b := decode[bucketDTO](t, r.do(http.MethodGet, "/api/timeline/bucket?timeBucket=2026-12-01&"+query, nil), http.StatusOK)
		if len(b.ID) != 0 {
			t.Errorf("bucket?%s: %+v", query, b.ID)
		}
	}
	if r.lib.calls["Months"]+r.lib.calls["Month"] != 0 {
		t.Errorf("the library was asked: %v", r.lib.calls)
	}
	// The owner's own timeline, asked for by name, is the timeline.
	buckets := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets?visibility=timeline&userId="+OwnerID, nil), http.StatusOK)
	if len(buckets) != 1 {
		t.Errorf("the owner's timeline: %+v", buckets)
	}
}

func TestAnAssetCarriesWhatIsKnownAndNullForWhatIsNot(t *testing.T) {
	r := newRig(t)
	// Taken at half past eleven at night, eight hours west of UTC.
	west := time.FixedZone("west", -8*3600)
	id := r.lib.add("lake.jpg", time.Date(2026, 12, 31, 23, 30, 0, 0, west), "lake")

	got := decode[map[string]any](t, r.do(http.MethodGet, "/api/assets/"+id, nil), http.StatusOK)
	for field, want := range map[string]any{
		"id": id, "type": "IMAGE", "originalFileName": "lake.jpg", "originalPath": "/Photos/lake.jpg",
		"ownerId": OwnerID, "visibility": "timeline",
		// The instant, and the clock on the wall where it was taken.
		"fileCreatedAt": "2027-01-01T07:30:00.000Z", "localDateTime": "2026-12-31T23:30:00.000Z",
		"isFavorite": false, "isTrashed": false, "isArchived": false,
	} {
		if got[field] != want {
			t.Errorf("%s = %v, want %v", field, got[field], want)
		}
	}
	// A size nobody measured is null, not zero and not a guess.
	for _, field := range []string{"width", "height", "thumbhash", "duration", "livePhotoVideoId", "stack"} {
		if v, present := got[field]; !present || v != nil {
			t.Errorf("%s = %v, want null", field, v)
		}
	}
	exif := got["exifInfo"].(map[string]any)
	if exif["fileSizeInByte"] != float64(4) || exif["exifImageWidth"] != nil {
		t.Errorf("exifInfo: %v", exif)
	}

	b := decode[bucketDTO](t, r.do(http.MethodGet, "/api/timeline/bucket?timeBucket=2026-12-01", nil), http.StatusOK)
	if len(b.LocalOffsetHours) != 1 || b.LocalOffsetHours[0] != -8 {
		t.Errorf("localOffsetHours: %v", b.LocalOffsetHours)
	}

	if w := r.do(http.MethodGet, "/api/assets/nothing", nil); w.Code != http.StatusBadRequest {
		t.Errorf("an asset that is not there: %d", w.Code)
	}
}

func TestPicturesComeInTwoSizesAndAreNotForCaches(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	clip := r.lib.add("clip.mp4", dec18, "clip")

	for query, want := range map[string]string{
		"": "thumbnail of lake.jpg", "?size=thumbnail": "thumbnail of lake.jpg",
		"?size=preview": "preview of lake.jpg", "?size=fullsize": "preview of lake.jpg",
	} {
		w := r.do(http.MethodGet, "/api/assets/"+lake+"/thumbnail"+query, nil)
		if w.Code != http.StatusOK || w.Body.String() != want {
			t.Errorf("thumbnail%s: %d %q", query, w.Code, w.Body.String())
		}
		if h := w.Header(); h.Get("Content-Type") != "image/jpeg" || h.Get("Cache-Control") != "private, no-store" ||
			h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("thumbnail%s headers: %v", query, h)
		}
	}
	if w := r.do(http.MethodGet, "/api/assets/"+clip+"/thumbnail", nil); w.Code != http.StatusNotFound {
		t.Errorf("a file no picture can be made of: %d", w.Code)
	}
}

func TestTheOriginalIsServedInRanges(t *testing.T) {
	r := newRig(t)
	clip := r.lib.add("clip.mp4", dec18, "0123456789")
	for _, path := range []string{"/original", "/video/playback"} {
		w := r.do(http.MethodGet, "/api/assets/"+clip+path, nil, "Range", "bytes=2-5")
		if w.Code != http.StatusPartialContent || w.Body.String() != "2345" {
			t.Errorf("%s in a range: %d %q", path, w.Code, w.Body.String())
		}
		if got := w.Header().Get("Content-Type"); got != "video/mp4" {
			t.Errorf("%s content type: %s", path, got)
		}
		if got := w.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline") {
			t.Errorf("%s disposition: %s", path, got)
		}
	}

	// Something that is not a picture or a video is never drawn in the
	// page's origin.
	odd := r.lib.add("page.jpg", dec18, "<script>")
	a := r.lib.assets[odd]
	a.MIME = "image/svg+xml"
	r.lib.assets[odd] = a
	w := r.do(http.MethodGet, "/api/assets/"+odd+"/original", nil)
	if got := w.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Errorf("an SVG is served %s", got)
	}
	if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") {
		t.Errorf("content security policy: %q", got)
	}
}

// upload posts one file the way Immich's clients do.
func (r *rig) upload(name, body string, fields map[string]string) *httptest.ResponseRecorder {
	r.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("assetData", name)
	if err != nil {
		r.t.Fatal(err)
	}
	part.Write([]byte(body))
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	mw.Close()
	return r.do(http.MethodPost, "/api/assets", &buf, "Content-Type", mw.FormDataContentType())
}

func TestAnUploadIsStoredOnceAndASecondIsADuplicate(t *testing.T) {
	r := newRig(t)
	fields := map[string]string{
		"fileCreatedAt": "2026-12-19T16:30:00.000Z", "fileModifiedAt": "2026-12-19T16:30:00.000Z",
		"deviceAssetId": "web-lake.jpg-1", "deviceId": "WEB",
	}
	first := decode[map[string]string](t, r.upload("lake.jpg", "lake", fields), http.StatusCreated)
	if first["status"] != "created" || first["id"] == "" {
		t.Fatalf("first upload: %v", first)
	}
	if len(r.lib.stored) != 1 {
		t.Fatalf("stored %d uploads", len(r.lib.stored))
	}
	if up := r.lib.stored[0]; up.Name != "lake.jpg" || up.Size != 4 || !up.Taken.Equal(dec19) {
		t.Errorf("the library was given %+v", up)
	}

	again := decode[map[string]string](t, r.upload("lake-copy.jpg", "lake", fields), http.StatusOK)
	if again["status"] != "duplicate" || again["id"] != first["id"] {
		t.Errorf("second upload: %v", again)
	}

	// A file the library will not take is refused in the library's words.
	refused := decode[errorDTO](t, r.upload("notes.txt", "notes", fields), http.StatusBadRequest)
	if !strings.Contains(refused.Message, "notes.txt") {
		t.Errorf("refusal: %+v", refused)
	}
	// With no date, the library is told none was said.
	r.upload("undated.jpg", "undated", nil)
	if up := r.lib.stored[len(r.lib.stored)-1]; !up.Taken.IsZero() {
		t.Errorf("an undated upload was given the date %v", up.Taken)
	}
	if w := r.do(http.MethodPost, "/api/assets", strings.NewReader("x"), "Content-Type", "text/plain"); w.Code != http.StatusBadRequest {
		t.Errorf("an upload that is not a form: %d", w.Code)
	}
}

func TestAnUploadOverTheCeilingIsRefused(t *testing.T) {
	r := newRig(t, func(o *Options) { o.MaxUpload = 512 })
	if w := r.upload("big.jpg", strings.Repeat("x", 4096), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an upload over the ceiling: %d", w.Code)
	}
	if len(r.lib.stored) != 0 {
		t.Error("it was stored anyway")
	}
}

func TestTheUploadCheckRejectsWhatIsHeld(t *testing.T) {
	r := newRig(t)
	id := r.lib.add("lake.jpg", dec19, "lake")
	a := r.lib.assets[id]
	a.SHA1 = "da39a3ee5e6b4b0d3255bfef95601890afd80709"
	r.lib.assets[id] = a

	type result struct {
		ID, Action, Reason, AssetID string
	}
	// A client sends the SHA-1 in hex or in base64; one that is not a SHA-1
	// at all is simply not known.
	got := decode[struct{ Results []result }](t, r.json(http.MethodPost, "/api/assets/bulk-upload-check",
		`{"assets":[{"id":"hex","checksum":"DA39A3EE5E6B4B0D3255BFEF95601890AFD80709"},
		            {"id":"b64","checksum":"2jmj7l5rSw0yVb/vlWAYkK/YBwk="},
		            {"id":"new","checksum":"0000000000000000000000000000000000000000"},
		            {"id":"odd","checksum":"abc"}]}`), http.StatusOK)
	want := []result{
		{"hex", "reject", "duplicate", id}, {"b64", "reject", "duplicate", id},
		{"new", "accept", "", ""}, {"odd", "accept", "", ""},
	}
	if len(got.Results) != len(want) {
		t.Fatalf("upload check: %+v", got.Results)
	}
	for i := range want {
		if got.Results[i] != want[i] {
			t.Errorf("result %d = %+v, want %+v", i, got.Results[i], want[i])
		}
	}
}

func TestDeletingErasesWhatIsNamed(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	r.lib.add("hill.jpg", dec18, "hill")
	if w := r.json(http.MethodDelete, "/api/assets", `{"ids":["`+lake+`"],"force":false}`); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if len(r.lib.deleted) != 1 || r.lib.deleted[0] != lake || len(r.lib.assets) != 1 {
		t.Errorf("deleted %v, %d left", r.lib.deleted, len(r.lib.assets))
	}
	if w := r.json(http.MethodDelete, "/api/assets", `{"ids":[]}`); w.Code != http.StatusBadRequest {
		t.Errorf("a delete of nothing: %d", w.Code)
	}
}

func TestSearchIsByNameAndFolder(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	r.lib.add("hill.jpg", dec18, "hill")
	type found struct {
		Assets struct {
			Count int        `json:"count"`
			Items []assetDTO `json:"items"`
		} `json:"assets"`
	}
	// Immich's page sends plain words as "query" once smart search is off.
	for _, body := range []string{`{"query":"lake","page":1}`, `{"originalFileName":"lake"}`, `{"originalPath":"/Photos/lake"}`} {
		got := decode[found](t, r.json(http.MethodPost, "/api/search/metadata", body), http.StatusOK)
		if got.Assets.Count != 1 || got.Assets.Items[0].ID != lake {
			t.Errorf("search %s: %+v", body, got.Assets)
		}
	}
	// What a vault does not record finds nothing, and so does a second page.
	asked := r.lib.calls["Find"]
	for _, body := range []string{`{"description":"sunset"}`, `{"query":"lake","page":2}`, `{}`} {
		got := decode[found](t, r.json(http.MethodPost, "/api/search/metadata", body), http.StatusOK)
		if got.Assets.Count != 0 || got.Assets.Items == nil {
			t.Errorf("search %s: %+v", body, got.Assets)
		}
	}
	if r.lib.calls["Find"] != asked {
		t.Error("the library was asked to find what it does not record")
	}
}

func TestAlbumsAreMadeFilledRenamedAndRemoved(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	hill := r.lib.add("hill.jpg", dec18, "hill")

	album := decode[albumDTO](t, r.json(http.MethodPost, "/api/albums", `{"albumName":"Tahoe","assetIds":["`+lake+`"]}`), http.StatusCreated)
	if album.AlbumName != "Tahoe" || album.AssetCount != 1 || album.AlbumThumbnailAssetID == nil || *album.AlbumThumbnailAssetID != lake {
		t.Fatalf("created: %+v", album)
	}
	// Nothing is shared, and the owner is listed as the owner.
	if album.Shared || album.HasSharedLink || len(album.AlbumUsers) != 1 || album.AlbumUsers[0].Role != "owner" {
		t.Errorf("sharing: %+v", album)
	}
	if album.StartDate != "2026-12-19T16:30:00.000Z" || album.EndDate != album.StartDate {
		t.Errorf("dates: %s to %s", album.StartDate, album.EndDate)
	}
	path := "/api/albums/" + album.ID

	// One that is already in is a duplicate; one that is new is added.
	added := decode[[]bulkDTO](t, r.json(http.MethodPut, path+"/assets", `{"ids":["`+lake+`","`+hill+`"]}`), http.StatusOK)
	if added[0] != (bulkDTO{ID: lake, Error: "duplicate"}) || added[1] != (bulkDTO{ID: hill, Success: true}) {
		t.Errorf("adding: %+v", added)
	}

	// The album's own timeline, and the albums one picture is in.
	buckets := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets?albumId="+album.ID, nil), http.StatusOK)
	if len(buckets) != 1 || buckets[0].Count != 2 {
		t.Errorf("the album's timeline: %+v", buckets)
	}
	if w := r.do(http.MethodGet, "/api/timeline/buckets?albumId=nothing", nil); w.Code != http.StatusBadRequest {
		t.Errorf("the timeline of an album that is not there: %d", w.Code)
	}
	of := decode[[]albumDTO](t, r.do(http.MethodGet, "/api/albums?assetId="+hill, nil), http.StatusOK)
	if len(of) != 1 || of[0].ID != album.ID {
		t.Errorf("albums of a picture: %+v", of)
	}
	if shared := decode[[]albumDTO](t, r.do(http.MethodGet, "/api/albums?isShared=true", nil), http.StatusOK); len(shared) != 0 {
		t.Errorf("shared albums: %+v", shared)
	}
	stats := decode[map[string]int](t, r.do(http.MethodGet, "/api/albums/statistics", nil), http.StatusOK)
	if stats["owned"] != 1 || stats["shared"] != 0 || stats["notShared"] != 1 {
		t.Errorf("statistics: %v", stats)
	}

	renamed := decode[albumDTO](t, r.json(http.MethodPatch, path, `{"albumName":"Tahoe 2026","albumThumbnailAssetId":"`+hill+`"}`), http.StatusOK)
	if renamed.AlbumName != "Tahoe 2026" || *renamed.AlbumThumbnailAssetID != hill {
		t.Errorf("renamed: %+v", renamed)
	}

	removed := decode[[]bulkDTO](t, r.json(http.MethodDelete, path+"/assets", `{"ids":["`+lake+`","nothing"]}`), http.StatusOK)
	if removed[0] != (bulkDTO{ID: lake, Success: true}) || removed[1] != (bulkDTO{ID: "nothing", Error: "not_found"}) {
		t.Errorf("removing: %+v", removed)
	}

	second := decode[albumDTO](t, r.json(http.MethodPost, "/api/albums", `{"albumName":"Family"}`), http.StatusCreated)
	if w := r.json(http.MethodPut, "/api/albums/assets", `{"albumIds":["`+album.ID+`","`+second.ID+`"],"assetIds":["`+lake+`"]}`); w.Code != http.StatusOK {
		t.Errorf("adding to several albums: %d", w.Code)
	}
	if got := decode[albumDTO](t, r.do(http.MethodGet, "/api/albums/"+second.ID, nil), http.StatusOK); got.AssetCount != 1 {
		t.Errorf("the second album holds %d", got.AssetCount)
	}

	if w := r.json(http.MethodPost, "/api/albums", `{"albumName":"Family"}`); w.Code != http.StatusBadRequest {
		t.Errorf("a name that is taken: %d", w.Code)
	}
	if w := r.do(http.MethodDelete, path, nil); w.Code != http.StatusNoContent {
		t.Errorf("deleting the album: %d", w.Code)
	}
	if w := r.do(http.MethodGet, path, nil); w.Code != http.StatusBadRequest {
		t.Errorf("the album afterwards: %d", w.Code)
	}
	// Deleting an album deletes no picture.
	if len(r.lib.assets) != 2 {
		t.Errorf("%d pictures left", len(r.lib.assets))
	}
}

func TestWhatCannotBeKeptIsRefusedNotForgotten(t *testing.T) {
	r := newRig(t)
	lake := r.lib.add("lake.jpg", dec19, "lake")
	album := decode[albumDTO](t, r.json(http.MethodPost, "/api/albums", `{"albumName":"Tahoe"}`), http.StatusCreated)

	for name, w := range map[string]*httptest.ResponseRecorder{
		"a favourite":            r.json(http.MethodPatch, "/api/assets", `{"ids":["`+lake+`"],"isFavorite":true}`),
		"a description":          r.json(http.MethodPatch, "/api/assets/"+lake, `{"description":"the lake"}`),
		"an album description":   r.json(http.MethodPatch, "/api/albums/"+album.ID, `{"description":"winter"}`),
		"an album order":         r.json(http.MethodPatch, "/api/albums/"+album.ID, `{"order":"asc"}`),
		"a shared album":         r.json(http.MethodPost, "/api/albums", `{"albumName":"Ours","albumUsers":[{"userId":"u","role":"editor"}]}`),
		"an album made with one": r.json(http.MethodPost, "/api/albums", `{"albumName":"Told","description":"about"}`),
		"a sharing link":         r.json(http.MethodPost, "/api/shared-links", `{"type":"ALBUM"}`),
		"a stack":                r.json(http.MethodPost, "/api/stacks", `{"assetIds":["`+lake+`"]}`),
		"a preference":           r.json(http.MethodPatch, "/api/users/me/preferences", `{"memories":{"enabled":true}}`),
	} {
		got := decode[errorDTO](t, w, http.StatusBadRequest)
		if !strings.Contains(got.Message, "SAND Vault does not keep") {
			t.Errorf("%s was refused with %q", name, got.Message)
		}
	}
	// What it is asked to keep that it already does is not a refusal.
	if w := r.json(http.MethodPatch, "/api/albums/"+album.ID, `{"description":"","order":"desc","isActivityEnabled":false}`); w.Code != http.StatusOK {
		t.Errorf("an update that changes nothing: %d %s", w.Code, w.Body.String())
	}
	if len(r.lib.albums) != 1 {
		t.Errorf("%d albums: a refused one was made", len(r.lib.albums))
	}
}

func TestWhatALibraryDoesNotHaveIsOffAndEmpty(t *testing.T) {
	r := newRig(t)
	features := decode[map[string]bool](t, r.do(http.MethodGet, "/api/server/features", nil), http.StatusOK)
	for name, on := range features {
		if on != (name == "passwordLogin") {
			t.Errorf("feature %s = %v", name, on)
		}
	}
	// No bin: a delete is a delete, and the client has to be told so.
	config := decode[map[string]map[string]any](t, r.do(http.MethodGet, "/api/config", nil), http.StatusOK)
	if config["trash"]["enabled"] != false || config["passwordLogin"]["enabled"] != true || config["map"]["enabled"] != false {
		t.Errorf("config: %v", config)
	}

	for _, path := range []string{
		"/api/partners", "/api/memories", "/api/stacks", "/api/notifications", "/api/tags",
		"/api/shared-links", "/api/sessions", "/api/search/explore", "/api/duplicates",
	} {
		w := r.do(http.MethodGet, path, nil)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	people := decode[map[string]any](t, r.do(http.MethodGet, "/api/people", nil), http.StatusOK)
	if people["total"] != float64(0) {
		t.Errorf("people: %v", people)
	}
	types := decode[map[string][]string](t, r.do(http.MethodGet, "/api/server/media-types", nil), http.StatusOK)
	if len(types["image"]) != 1 || types["image"][0] != ".jpg" || types["video"][0] != ".mp4" || types["sidecar"] == nil {
		t.Errorf("media types: %v", types)
	}
}

func TestTheOwnerIsTheOnlyUser(t *testing.T) {
	r := newRig(t)
	r.lib.add("lake.jpg", dec19, "lake")
	me := decode[map[string]any](t, r.do(http.MethodGet, "/api/users/me", nil), http.StatusOK)
	if me["id"] != OwnerID || me["isAdmin"] != false || me["status"] != "active" || me["quotaUsageInBytes"] != float64(4) {
		t.Errorf("me: %v", me)
	}
	if v, present := me["quotaSizeInBytes"]; !present || v != nil {
		t.Errorf("a quota was reported: %v", v)
	}
	users := decode[[]map[string]any](t, r.do(http.MethodGet, "/api/users", nil), http.StatusOK)
	if len(users) != 1 || users[0]["id"] != OwnerID {
		t.Errorf("users: %v", users)
	}
	about := decode[map[string]any](t, r.do(http.MethodGet, "/api/server/about", nil), http.StatusOK)
	if about["build"] != "SAND Vault test" || about["version"] != "v"+APIVersion {
		t.Errorf("about: %v", about)
	}
	version := decode[map[string]any](t, r.do(http.MethodGet, "/api/server/version", nil), http.StatusOK)
	if version["major"] != float64(4) || version["minor"] != float64(0) || version["patch"] != float64(0) {
		t.Errorf("version: %v", version)
	}
}

func TestAPartOfTheAPIThatIsNotHereIsA404AndIsNoted(t *testing.T) {
	r := newRig(t)
	w := r.do(http.MethodGet, "/api/workflows", nil)
	if got := decode[errorDTO](t, w, http.StatusNotFound); got.StatusCode != http.StatusNotFound {
		t.Errorf("answer: %+v", got)
	}
	if len(r.missed) != 1 || !strings.Contains(r.missed[0], "GET /api/workflows") {
		t.Errorf("noted: %v", r.missed)
	}
}

func TestTheWebClientIsServedBesideTheAPI(t *testing.T) {
	web := fstest.MapFS{
		"index.html":                   {Data: []byte("<title>the app</title>")},
		"_app/immutable/chunks/abc.js": {Data: []byte("chunk")},
		"favicon.png":                  {Data: []byte("icon")},
	}
	r := newRig(t, func(o *Options) { o.Web = web })
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	// The app's own routes are all the app.
	for _, path := range []string{"/", "/photos", "/albums/5a4e4400-0000-4000-8000-000000000001", "/auth/login"} {
		if w := get(path); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "the app") {
			t.Errorf("GET %s: %d %q", path, w.Code, w.Body.String())
		} else if w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("GET %s is cached: %s", path, w.Header().Get("Cache-Control"))
		}
	}
	if w := get("/_app/immutable/chunks/abc.js"); w.Body.String() != "chunk" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("a built file: %q %s", w.Body.String(), w.Header().Get("Cache-Control"))
	}
	// A file that is not there is not the app.
	if w := get("/_app/immutable/chunks/gone.js"); w.Code != http.StatusNotFound {
		t.Errorf("a missing file: %d", w.Code)
	}
	// And the API is still the API.
	if w := get("/api/server/ping"); !strings.Contains(w.Body.String(), "pong") {
		t.Errorf("ping: %s", w.Body.String())
	}

	bare := newRig(t)
	w := httptest.NewRecorder()
	bare.handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "--immich-web") {
		t.Errorf("the root with no web client: %d %q", w.Code, w.Body.String())
	}
}

func TestWireHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-01": "2026-12", "2026-12-01T00:00:00.000Z": "2026-12", "+2026-12-01": "2026-12",
	} {
		if got, ok := monthOf(in); !ok || got != want {
			t.Errorf("monthOf(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "2026", "soon-ish", "2026-13-01"} {
		if got, ok := monthOf(in); ok {
			t.Errorf("monthOf(%q) = %q", in, got)
		}
	}
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 5 << 20: "5.0 MiB", 3 << 30: "3.0 GiB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
	// The SHA-1 where it is known, and the library's own digest otherwise.
	if got := wireChecksum(Asset{Checksum: "0a0b"}); got != "Cgs=" {
		t.Errorf("wireChecksum = %q", got)
	}
	if got := wireChecksum(Asset{Checksum: "0a0b", SHA1: "da39a3ee5e6b4b0d3255bfef95601890afd80709"}); got != "2jmj7l5rSw0yVb/vlWAYkK/YBwk=" {
		t.Errorf("wireChecksum with a SHA-1 = %q", got)
	}
	if got := wireChecksum(Asset{Checksum: "not hex"}); got != "" {
		t.Errorf("wireChecksum of nonsense = %q", got)
	}
}

// A library whose uploads are held to a quota tells a client the limit and
// how much of it is taken, and refuses what does not fit in Immich's words.
func TestAQuotaIsShownAndHeldTo(t *testing.T) {
	r := newRig(t)
	r.lib.add("lake.jpg", dec19, "lake")
	r.lib.quota = 10

	me := decode[map[string]any](t, r.do(http.MethodGet, "/api/users/me", nil), http.StatusOK)
	if me["quotaSizeInBytes"] != float64(10) || me["quotaUsageInBytes"] != float64(4) {
		t.Errorf("me: size %v, usage %v, want 10 and 4", me["quotaSizeInBytes"], me["quotaUsageInBytes"])
	}
	disk := decode[map[string]any](t, r.do(http.MethodGet, "/api/server/storage", nil), http.StatusOK)
	if disk["diskSizeRaw"] != float64(10) || disk["diskUseRaw"] != float64(4) || disk["diskAvailableRaw"] != float64(6) || disk["diskUsagePercentage"] != float64(40) {
		t.Errorf("storage: %v", disk)
	}

	if w := r.upload("hill.jpg", "a hill", nil); w.Code != http.StatusCreated {
		t.Fatalf("an upload that fits: %d %s", w.Code, w.Body.String())
	}
	w := r.upload("sea.jpg", "the sea", nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Quota has been exceeded!") {
		t.Fatalf("an upload past the quota: %d %s", w.Code, w.Body.String())
	}
	if n := len(r.lib.stored); n != 1 {
		t.Errorf("%d uploads were stored, want only the one that fitted", n)
	}
}

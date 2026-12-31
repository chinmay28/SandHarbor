package immich

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Immich's phone app does not ask for a timeline a month at a time. It keeps
// its own copy of the library and asks, each time it wakes, for what has
// changed since it last asked: POST /sync/stream answers with a line of JSON
// per change, each carrying an "ack" the app hands back (POST /sync/ack)
// once the change is safely in its copy.
//
// Immich's server answers from an audit log. A Library has none — it can
// say what it holds now, not what happened — so this keeps, for each
// session, what that session's app has acknowledged holding, and sends the
// difference between that and a Snapshot. Nothing is assumed to have
// arrived until it is acknowledged, so an app that stops halfway is sent the
// rest again; and the record lives exactly as long as the session, which is
// as long as the app can be signed in with it.

// Entity types, as they are named on the wire.
const (
	syncAuthUserV1         = "AuthUserV1"
	syncAuthUserV2         = "AuthUserV2"
	syncUserV1             = "UserV1"
	syncAssetV2            = "AssetV2"
	syncAssetDeleteV1      = "AssetDeleteV1"
	syncAssetExifV1        = "AssetExifV1"
	syncAlbumV2            = "AlbumV2"
	syncAlbumV3            = "AlbumV3"
	syncAlbumDeleteV1      = "AlbumDeleteV1"
	syncAlbumUserV1        = "AlbumUserV1"
	syncAlbumToAssetV1     = "AlbumToAssetV1"
	syncAlbumToAssetDelete = "AlbumToAssetDeleteV1"
	syncUserMetadataV1     = "UserMetadataV1"
	syncResetV1            = "SyncResetV1"
	syncCompleteV1         = "SyncCompleteV1"
)

// The kinds of thing a client holds, as the prefixes of the keys they are
// remembered under.
const (
	heldAuth   = "auth:"
	heldUser   = "user:"
	heldAsset  = "asset:"
	heldExif   = "exif:"
	heldAlbum  = "album:"
	heldMember = "member:"
	heldLink   = "link:"
	heldMeta   = "meta:"
)

// syncKinds says which held kind an entity type's acknowledgements cover,
// which is what DELETE /sync/ack is asked in.
var syncKinds = map[string]string{
	syncAuthUserV1: heldAuth, syncAuthUserV2: heldAuth, syncUserV1: heldUser,
	"AssetV1": heldAsset, syncAssetV2: heldAsset, syncAssetExifV1: heldExif,
	"AlbumV1": heldAlbum, syncAlbumV2: heldAlbum, syncAlbumV3: heldAlbum,
	syncAlbumUserV1: heldMember, syncAlbumToAssetV1: heldLink, syncUserMetadataV1: heldMeta,
}

// errSuperseded ends a stream whose session has started a newer one.
var errSuperseded = errors.New("a newer sync has started")

// syncChange is one line that was sent: what it would leave the client
// holding, once acknowledged.
type syncChange struct {
	key  string
	sum  uint64
	gone bool
}

// syncState is what one session's app is known to hold.
type syncState struct {
	mu sync.Mutex
	// run numbers the streams, so that an acknowledgement says which
	// stream's line it is for.
	run int
	// held is every thing the app has acknowledged, by key, with a digest of
	// the form it was sent in.
	held map[string]uint64
	// sent is the current stream's lines, in order; applied is how many of
	// them have been acknowledged.
	sent    []syncChange
	applied int
	// acks are the last acknowledgement of each entity type, as sent.
	acks map[string]string
}

func newSyncState() *syncState {
	return &syncState{held: map[string]uint64{}, acks: map[string]string{}}
}

// reset forgets everything: the app is starting from nothing.
func (s *syncState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held, s.acks = map[string]uint64{}, map[string]string{}
	s.sent, s.applied = nil, 0
	s.run++
}

// begin starts a stream and answers with its number. Lines of the stream
// before it that were never acknowledged are forgotten: they will be found
// missing, and sent again.
func (s *syncState) begin() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.run++
	s.sent, s.applied = nil, 0
	return s.run
}

// offer says whether a thing has to be sent — the app does not hold it in
// this form — and, if so, the acknowledgement to send it under.
func (s *syncState) offer(run int, kind string, c syncChange) (ack string, send bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run != s.run {
		return "", false, errSuperseded
	}
	if have, ok := s.held[c.key]; !c.gone && ok && have == c.sum {
		return "", false, nil
	}
	s.sent = append(s.sent, c)
	return fmt.Sprintf("%s|%d-%d", kind, run, len(s.sent)-1), true, nil
}

// missing lists what the app holds of one kind that is not wanted any more,
// in order.
func (s *syncState) missing(prefix string, wanted map[string]bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for key := range s.held {
		if strings.HasPrefix(key, prefix) && !wanted[key] {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// forget drops what the app holds of one kind that is not wanted any more,
// for kinds the app drops by itself when what they hang off goes.
func (s *syncState) forget(prefix string, wanted map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.held {
		if strings.HasPrefix(key, prefix) && !wanted[key] {
			delete(s.held, key)
		}
	}
}

// ack records an acknowledgement: every line of the current stream up to the
// one it names is now held.
func (s *syncState) ack(ack string) {
	kind, rest, _ := strings.Cut(ack, "|")
	if kind == syncResetV1 {
		s.reset()
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acks[kind] = ack
	runText, seqText, _ := strings.Cut(rest, "-")
	run, err1 := strconv.Atoi(runText)
	seq, err2 := strconv.Atoi(seqText)
	if err1 != nil || err2 != nil || run != s.run || seq >= len(s.sent) {
		return
	}
	for ; s.applied <= seq; s.applied++ {
		c := s.sent[s.applied]
		switch {
		case c.key == "":
		case c.gone:
			delete(s.held, c.key)
		default:
			s.held[c.key] = c.sum
		}
	}
}

// unack forgets what is held of the kinds some entity types cover, so that
// it is all sent again; with no types, of every kind.
func (s *syncState) unack(types []string) {
	if len(types) == 0 {
		s.reset()
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range types {
		delete(s.acks, t)
		prefix, ok := syncKinds[t]
		if !ok {
			continue
		}
		for key := range s.held {
			if strings.HasPrefix(key, prefix) {
				delete(s.held, key)
			}
		}
	}
}

func (s *syncState) acknowledged() []map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]string, 0, len(s.acks))
	for kind, ack := range s.acks {
		out = append(out, map[string]string{"type": kind, "ack": ack})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["type"] < out[j]["type"] })
	return out
}

// syncBook is every live session's state.
type syncBook struct {
	mu     sync.Mutex
	states map[string]*syncState
}

// of is a session's state, made on first use. States of sessions that have
// ended are dropped as it goes.
func (b *syncBook) of(token string, sessions Sessions) *syncState {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.states == nil {
		b.states = map[string]*syncState{}
	}
	for held := range b.states {
		if held != token && !sessions.Peek(held) {
			delete(b.states, held)
		}
	}
	state, ok := b.states[token]
	if !ok {
		state = newSyncState()
		b.states[token] = state
	}
	return state
}

// The things a sync sends, as Immich's apps read them.

type syncAuthUserDTO struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Email             string  `json:"email"`
	IsAdmin           bool    `json:"isAdmin"`
	AvatarColor       *string `json:"avatarColor"`
	HasProfileImage   bool    `json:"hasProfileImage"`
	ProfileChangedAt  string  `json:"profileChangedAt"`
	DeletedAt         *string `json:"deletedAt"`
	OAuthID           *string `json:"oauthId"`
	PinCode           *string `json:"pinCode"`
	QuotaSizeInBytes  *int64  `json:"quotaSizeInBytes"`
	QuotaUsageInBytes int64   `json:"quotaUsageInBytes"`
	StorageLabel      *string `json:"storageLabel"`
}

type syncUserDTO struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Email            string  `json:"email"`
	AvatarColor      *string `json:"avatarColor"`
	HasProfileImage  bool    `json:"hasProfileImage"`
	ProfileChangedAt string  `json:"profileChangedAt"`
	DeletedAt        *string `json:"deletedAt"`
}

type syncAssetDTO struct {
	ID               string  `json:"id"`
	OwnerID          string  `json:"ownerId"`
	OriginalFileName string  `json:"originalFileName"`
	Checksum         string  `json:"checksum"`
	Type             string  `json:"type"`
	Visibility       string  `json:"visibility"`
	CreatedAt        string  `json:"createdAt"`
	FileCreatedAt    string  `json:"fileCreatedAt"`
	FileModifiedAt   string  `json:"fileModifiedAt"`
	LocalDateTime    string  `json:"localDateTime"`
	DeletedAt        *string `json:"deletedAt"`
	Duration         *int    `json:"duration"`
	Width            *int    `json:"width"`
	Height           *int    `json:"height"`
	Thumbhash        *string `json:"thumbhash"`
	IsEdited         bool    `json:"isEdited"`
	IsFavorite       bool    `json:"isFavorite"`
	LibraryID        *string `json:"libraryId"`
	LivePhotoVideoID *string `json:"livePhotoVideoId"`
	StackID          *string `json:"stackId"`
}

func syncAssetOf(a Asset, checksum string) syncAssetDTO {
	w, h := shape(a)
	taken := stamp(a.Taken)
	return syncAssetDTO{
		ID: a.ID, OwnerID: OwnerID, OriginalFileName: a.Name, Checksum: checksum,
		Type: kindOf(a), Visibility: visibilityOf(a),
		CreatedAt: stamp(a.Added), FileCreatedAt: taken, FileModifiedAt: taken, LocalDateTime: localStamp(a.Taken),
		Duration: millis(a), Width: w, Height: h,
	}
}

// syncChecksums gives every asset a checksum no other asset has, which is
// what Immich's app requires of a library: its database holds one asset per
// checksum, and a batch with two of them is refused whole, taking the sync
// with it. Immich's own server never has two, because it refuses a duplicate
// upload. A vault can hold the same bytes under as many names as its owner
// likes, and each is a file on the timeline.
//
// So of the assets with the same bytes, one carries their checksum — the one
// with the lowest ID, so that it is the same one each time — and that is the
// one an app matches its own copy of the picture against. The others are
// sent with a stand-in made from their ID, and are named in standIns.
func syncChecksums(assets []Asset) (sums map[string]string, standIns map[string]bool) {
	carrier := make(map[string]string, len(assets))
	for _, a := range assets {
		sum := wireChecksum(a)
		if id, taken := carrier[sum]; sum != "" && (!taken || a.ID < id) {
			carrier[sum] = a.ID
		}
	}
	sums = make(map[string]string, len(assets))
	standIns = map[string]bool{}
	for _, a := range assets {
		sum := wireChecksum(a)
		if carrier[sum] != a.ID {
			digest := sha1.Sum([]byte("sand: another file of the same bytes: " + a.ID))
			sum = base64.StdEncoding.EncodeToString(digest[:])
			standIns[a.ID] = true
		}
		sums[a.ID] = sum
	}
	return sums, standIns
}

type syncExifDTO struct {
	AssetID            string   `json:"assetId"`
	City               *string  `json:"city"`
	Country            *string  `json:"country"`
	DateTimeOriginal   string   `json:"dateTimeOriginal"`
	Description        *string  `json:"description"`
	ExifImageHeight    *int     `json:"exifImageHeight"`
	ExifImageWidth     *int     `json:"exifImageWidth"`
	ExposureTime       *string  `json:"exposureTime"`
	FNumber            *float64 `json:"fNumber"`
	FileSizeInByte     int64    `json:"fileSizeInByte"`
	FocalLength        *float64 `json:"focalLength"`
	FPS                *float64 `json:"fps"`
	ISO                *int     `json:"iso"`
	Latitude           *float64 `json:"latitude"`
	LensModel          *string  `json:"lensModel"`
	Longitude          *float64 `json:"longitude"`
	Make               *string  `json:"make"`
	Model              *string  `json:"model"`
	ModifyDate         string   `json:"modifyDate"`
	Orientation        *string  `json:"orientation"`
	ProfileDescription *string  `json:"profileDescription"`
	ProjectionType     *string  `json:"projectionType"`
	Rating             *int     `json:"rating"`
	State              *string  `json:"state"`
	TimeZone           *string  `json:"timeZone"`
}

func syncExifOf(a Asset) syncExifDTO {
	w, h := shape(a)
	taken := stamp(a.Taken)
	return syncExifDTO{
		AssetID: a.ID, DateTimeOriginal: taken, ModifyDate: taken, FileSizeInByte: a.Size,
		ExifImageWidth: w, ExifImageHeight: h,
	}
}

type syncAlbumDTO struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Description       string  `json:"description"`
	ThumbnailAssetID  *string `json:"thumbnailAssetId"`
	CreatedAt         string  `json:"createdAt"`
	UpdatedAt         string  `json:"updatedAt"`
	IsActivityEnabled bool    `json:"isActivityEnabled"`
	IsPinned          bool    `json:"isPinned"`
	Order             string  `json:"order"`
}

func syncAlbumOf(a Album) syncAlbumDTO {
	out := syncAlbumDTO{ID: a.ID, Name: a.Name, CreatedAt: stamp(a.Created), UpdatedAt: stamp(a.Updated), Order: "desc"}
	if a.Cover != "" {
		out.ThumbnailAssetID = &a.Cover
	}
	return out
}

// syncWriter writes one stream.
type syncWriter struct {
	out   *bufio.Writer
	flush func()
	state *syncState
	run   int
	lines int
}

// syncFlushEvery is how many lines go out between flushes: an app works
// through a stream in batches, and should not wait on a buffer for one.
const syncFlushEvery = 256

// send writes a thing the app should hold, unless it holds it already.
func (w *syncWriter) send(kind, key string, data any) error {
	return w.write(kind, key, data, false)
}

// gone writes that a thing the app holds is no more.
func (w *syncWriter) gone(kind, key string, data any) error {
	return w.write(kind, key, data, true)
}

func (w *syncWriter) write(kind, key string, data any, gone bool) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	sum := fnv.New64a()
	sum.Write(raw)
	ack, send, err := w.state.offer(w.run, kind, syncChange{key: key, sum: sum.Sum64(), gone: gone})
	if err != nil || !send {
		return err
	}
	line, err := json.Marshal(struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
		Ack  string          `json:"ack"`
	}{kind, raw, ack})
	if err != nil {
		return err
	}
	if _, err := w.out.Write(append(line, '\n')); err != nil {
		return err
	}
	if w.lines++; w.lines%syncFlushEvery == 0 {
		if err := w.out.Flush(); err != nil {
			return err
		}
		w.flush()
	}
	return nil
}

// handleSyncStream sends a session's app what it does not yet hold.
func (a *api) handleSyncStream(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Types []string `json:"types"`
		Reset bool     `json:"reset"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	asked := map[string]bool{}
	for _, t := range req.Types {
		asked[t] = true
	}
	// Read before anything is written: a library that cannot be read is an
	// error the app can be told, not a stream that stops.
	snap, err := a.Library.Snapshot(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	state := a.sync.of(tokenOf(r), a.Sessions)
	if req.Reset {
		state.reset()
	}
	out := &syncWriter{out: bufio.NewWriter(w), flush: func() {}, state: state, run: state.begin()}
	if f, ok := w.(http.Flusher); ok {
		out.flush = f.Flush
	}
	w.Header().Set("Content-Type", "application/jsonlines+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := a.syncAll(out, asked, snap); err != nil {
		// The headers are sent, so there is nothing to say it with: the
		// stream ends short of its "complete", and the app asks again.
		if !errors.Is(err, errSuperseded) && r.Context().Err() == nil {
			a.Logf("immich: sync: %v", err)
		}
		return
	}
	_ = out.out.Flush()
	out.flush()
}

// syncAll writes a snapshot as a stream, in the order Immich's server sends
// its kinds in: what something hangs off always goes before it.
func (a *api) syncAll(w *syncWriter, asked map[string]bool, snap Snapshot) error {
	var used int64
	for _, asset := range snap.Assets {
		used += asset.Size
	}
	me := a.me(used, snap.Quota)
	if kind := syncAuthUserV2; asked["AuthUsersV2"] || asked["AuthUsersV1"] {
		if !asked["AuthUsersV2"] {
			kind = syncAuthUserV1
		}
		if err := w.send(kind, heldAuth+OwnerID, syncAuthUserDTO{
			ID: me.ID, Name: me.Name, Email: me.Email, ProfileChangedAt: me.ProfileChangedAt,
			QuotaSizeInBytes: me.QuotaSizeInBytes, QuotaUsageInBytes: me.QuotaUsageInBytes,
		}); err != nil {
			return err
		}
	}
	if asked["UsersV1"] {
		if err := w.send(syncUserV1, heldUser+OwnerID, syncUserDTO{
			ID: me.ID, Name: me.Name, Email: me.Email, ProfileChangedAt: me.ProfileChangedAt,
		}); err != nil {
			return err
		}
	}

	if asked["AssetsV2"] {
		wanted := make(map[string]bool, len(snap.Assets))
		for _, asset := range snap.Assets {
			wanted[heldAsset+asset.ID] = true
		}
		for _, key := range w.state.missing(heldAsset, wanted) {
			id := strings.TrimPrefix(key, heldAsset)
			if err := w.gone(syncAssetDeleteV1, key, map[string]string{"assetId": id}); err != nil {
				return err
			}
		}
		// The stand-ins first. An app's database refuses a second asset with
		// a checksum it already holds, so a file that has become the one to
		// carry its bytes' checksum must not arrive while the app still holds
		// that checksum under the file that carried it before.
		sums, standIns := syncChecksums(snap.Assets)
		for _, first := range []bool{true, false} {
			for _, asset := range snap.Assets {
				if standIns[asset.ID] != first {
					continue
				}
				if err := w.send(syncAssetV2, heldAsset+asset.ID, syncAssetOf(asset, sums[asset.ID])); err != nil {
					return err
				}
			}
		}
	}
	if asked["AssetExifsV1"] {
		wanted := make(map[string]bool, len(snap.Assets))
		for _, asset := range snap.Assets {
			wanted[heldExif+asset.ID] = true
		}
		// An app drops an asset's details with the asset.
		w.state.forget(heldExif, wanted)
		for _, asset := range snap.Assets {
			if err := w.send(syncAssetExifV1, heldExif+asset.ID, syncExifOf(asset)); err != nil {
				return err
			}
		}
	}

	if kind := syncAlbumV3; asked["AlbumsV3"] || asked["AlbumsV2"] {
		if !asked["AlbumsV3"] {
			kind = syncAlbumV2
		}
		wanted := make(map[string]bool, len(snap.Albums))
		for _, album := range snap.Albums {
			wanted[heldAlbum+album.ID] = true
		}
		for _, key := range w.state.missing(heldAlbum, wanted) {
			id := strings.TrimPrefix(key, heldAlbum)
			if err := w.gone(syncAlbumDeleteV1, key, map[string]string{"albumId": id}); err != nil {
				return err
			}
		}
		for _, album := range snap.Albums {
			if err := w.send(kind, heldAlbum+album.ID, syncAlbumOf(album.Album)); err != nil {
				return err
			}
		}
	}
	if asked["AlbumUsersV1"] {
		wanted := make(map[string]bool, len(snap.Albums))
		for _, album := range snap.Albums {
			wanted[heldMember+album.ID] = true
		}
		w.state.forget(heldMember, wanted)
		for _, album := range snap.Albums {
			if err := w.send(syncAlbumUserV1, heldMember+album.ID, map[string]string{
				"albumId": album.ID, "userId": OwnerID, "role": "owner",
			}); err != nil {
				return err
			}
		}
	}
	if asked["AlbumToAssetsV1"] {
		wanted := map[string]bool{}
		for _, album := range snap.Albums {
			for _, asset := range album.Items {
				wanted[heldLink+album.ID+"/"+asset] = true
			}
		}
		for _, key := range w.state.missing(heldLink, wanted) {
			album, asset, _ := strings.Cut(strings.TrimPrefix(key, heldLink), "/")
			if err := w.gone(syncAlbumToAssetDelete, key, map[string]string{"albumId": album, "assetId": asset}); err != nil {
				return err
			}
		}
		for _, album := range snap.Albums {
			for _, asset := range album.Items {
				if err := w.send(syncAlbumToAssetV1, heldLink+album.ID+"/"+asset, map[string]string{
					"albumId": album.ID, "assetId": asset,
				}); err != nil {
					return err
				}
			}
		}
	}

	if asked["UserMetadataV1"] {
		if err := w.send(syncUserMetadataV1, heldMeta+"preferences", map[string]any{
			"userId": OwnerID, "key": "preferences", "value": preferences(),
		}); err != nil {
			return err
		}
	}
	// Everything else an app asks for — partners, memories, stacks, people,
	// faces — a library has none of, and nothing is the right amount to send.
	return w.write(syncCompleteV1, "", struct{}{}, true)
}

// handleSyncAck records what an app says it now holds.
func (a *api) handleSyncAck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Acks []string `json:"acks"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	state := a.sync.of(tokenOf(r), a.Sessions)
	for _, ack := range req.Acks {
		state.ack(ack)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) handleSyncAcks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.sync.of(tokenOf(r), a.Sessions).acknowledged())
}

// handleSyncUnack has an app sent some kinds, or everything, again.
func (a *api) handleSyncUnack(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Types []string `json:"types"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &req) {
		return
	}
	a.sync.of(tokenOf(r), a.Sessions).unack(req.Types)
	w.WriteHeader(http.StatusNoContent)
}

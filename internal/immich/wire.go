package immich

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
)

// The shapes Immich puts on the wire, as its OpenAPI document gives them.
// Every field a client is promised is here and filled, including the many
// that say "none of that": a client that reads a missing list as an error is
// handed an empty one.

// OwnerID is the one user a library has. Immich's protocol names a user by a
// UUID in most answers; this is that name, the same in every library, since
// there is nobody to tell it from.
const OwnerID = "5a4e4400-0000-4000-8000-000000000001"

// The owner as Immich shows a user. The address is never written to: it is
// the label on the account menu.
const (
	ownerName  = "SAND Vault"
	ownerEmail = "owner@sand.vault"
)

// stamp is a moment as Immich writes one: UTC, to the millisecond.
func stamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// localStamp is the clock on the wall where the picture was taken, written
// as though it were UTC — which is how Immich carries a local time.
func localStamp(t time.Time) string {
	return t.Format("2006-01-02T15:04:05.000") + "Z"
}

// offsetHours is how far the zone t is in lies east of UTC.
func offsetHours(t time.Time) float64 {
	_, seconds := t.Zone()
	return float64(seconds) / 3600
}

// bucketKey is a Month's key as Immich names a bucket: the first of the
// month.
func bucketKey(month string) string { return month + "-01" }

// monthOf reads a bucket name back into a Month's key. A client sends back
// what it was given, sometimes with a time after it.
func monthOf(bucket string) (string, bool) {
	bucket = strings.TrimLeft(strings.TrimSpace(bucket), "+-")
	if len(bucket) < 7 {
		return "", false
	}
	if _, err := time.Parse("2006-01", bucket[:7]); err != nil {
		return "", false
	}
	return bucket[:7], true
}

// wireChecksum is an asset's checksum as Immich carries one, in base64: the
// SHA-1 Immich's own server would have taken, where the library knows it, and
// otherwise the library's own digest — which identifies the bytes as well,
// and which no SHA-1 a client computes will ever equal.
func wireChecksum(a Asset) string {
	sum := a.SHA1
	if sum == "" {
		sum = a.Checksum
	}
	raw, err := hex.DecodeString(sum)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// sha1Of reads a SHA-1 as a client sends one — in hex, or in base64 — and
// answers with it in hex, or "" for anything else.
func sha1Of(sent string) string {
	if raw, err := hex.DecodeString(sent); err == nil && len(raw) == 20 {
		return hex.EncodeToString(raw)
	}
	if raw, err := base64.StdEncoding.DecodeString(sent); err == nil && len(raw) == 20 {
		return hex.EncodeToString(raw)
	}
	return ""
}

// millis is a video's length as the wire wants it, or nil for one that has
// not been measured.
func millis(a Asset) *int {
	if a.Duration <= 0 {
		return nil
	}
	ms := int(a.Duration / time.Millisecond)
	return &ms
}

type userDTO struct {
	ID               string `json:"id"`
	Email            string `json:"email"`
	Name             string `json:"name"`
	AvatarColor      string `json:"avatarColor"`
	ProfileImagePath string `json:"profileImagePath"`
	ProfileChangedAt string `json:"profileChangedAt"`
}

type userAdminDTO struct {
	userDTO
	ClusterGroupID       string  `json:"clusterGroupId"`
	CreatedAt            string  `json:"createdAt"`
	UpdatedAt            string  `json:"updatedAt"`
	DeletedAt            *string `json:"deletedAt"`
	IsAdmin              bool    `json:"isAdmin"`
	License              *string `json:"license"`
	OAuthID              string  `json:"oauthId"`
	QuotaSizeInBytes     *int64  `json:"quotaSizeInBytes"`
	QuotaUsageInBytes    int64   `json:"quotaUsageInBytes"`
	ShouldChangePassword bool    `json:"shouldChangePassword"`
	Status               string  `json:"status"`
	StorageLabel         *string `json:"storageLabel"`
}

// epoch is the date given for things a library has no date for: when the
// owner's account was made, when their picture last changed.
var epoch = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func owner() userDTO {
	return userDTO{
		ID: OwnerID, Email: ownerEmail, Name: ownerName,
		AvatarColor: "amber", ProfileChangedAt: stamp(epoch),
	}
}

// me is the account as the one signed in to it is told of it: under the name
// the server was given for it. Where the owner is named beside a picture or
// an album, the plain name will do.
func (a *api) me(used int64, quota *Quota) userAdminDTO {
	me := ownerAdmin(used, quota)
	if a.OwnerName != "" {
		me.Name = a.OwnerName
	}
	return me
}

func ownerAdmin(held int64, quota *Quota) userAdminDTO {
	used, limit := quota.usage(held)
	return userAdminDTO{
		userDTO:        owner(),
		ClusterGroupID: OwnerID,
		CreatedAt:      stamp(epoch), UpdatedAt: stamp(epoch),
		QuotaSizeInBytes: limit, QuotaUsageInBytes: used, Status: "active",
	}
}

type exifDTO struct {
	City             *string  `json:"city"`
	Country          *string  `json:"country"`
	DateTimeOriginal string   `json:"dateTimeOriginal"`
	Description      string   `json:"description"`
	ExifImageHeight  *int     `json:"exifImageHeight"`
	ExifImageWidth   *int     `json:"exifImageWidth"`
	ExposureTime     *string  `json:"exposureTime"`
	FNumber          *float64 `json:"fNumber"`
	FileSizeInByte   int64    `json:"fileSizeInByte"`
	FocalLength      *float64 `json:"focalLength"`
	ISO              *int     `json:"iso"`
	Latitude         *float64 `json:"latitude"`
	LensModel        *string  `json:"lensModel"`
	Longitude        *float64 `json:"longitude"`
	Make             *string  `json:"make"`
	Model            *string  `json:"model"`
	ModifyDate       string   `json:"modifyDate"`
	Orientation      *string  `json:"orientation"`
	ProjectionType   *string  `json:"projectionType"`
	Rating           *int     `json:"rating"`
	State            *string  `json:"state"`
	TimeZone         *string  `json:"timeZone"`
}

type assetDTO struct {
	ID               string   `json:"id"`
	Type             string   `json:"type"`
	OwnerID          string   `json:"ownerId"`
	Owner            userDTO  `json:"owner"`
	OriginalFileName string   `json:"originalFileName"`
	OriginalMimeType string   `json:"originalMimeType"`
	OriginalPath     string   `json:"originalPath"`
	Checksum         string   `json:"checksum"`
	CreatedAt        string   `json:"createdAt"`
	UpdatedAt        string   `json:"updatedAt"`
	FileCreatedAt    string   `json:"fileCreatedAt"`
	FileModifiedAt   string   `json:"fileModifiedAt"`
	LocalDateTime    string   `json:"localDateTime"`
	Duration         *int     `json:"duration"`
	Width            *int     `json:"width"`
	Height           *int     `json:"height"`
	Thumbhash        *string  `json:"thumbhash"`
	Visibility       string   `json:"visibility"`
	HasMetadata      bool     `json:"hasMetadata"`
	IsArchived       bool     `json:"isArchived"`
	IsEdited         bool     `json:"isEdited"`
	IsFavorite       bool     `json:"isFavorite"`
	IsOffline        bool     `json:"isOffline"`
	IsTrashed        bool     `json:"isTrashed"`
	LibraryID        *string  `json:"libraryId"`
	LivePhotoVideoID *string  `json:"livePhotoVideoId"`
	DuplicateID      *string  `json:"duplicateId"`
	Stack            *string  `json:"stack"`
	People           []string `json:"people"`
	Tags             []string `json:"tags"`
	ExifInfo         exifDTO  `json:"exifInfo"`
}

func kindOf(a Asset) string {
	if a.Video {
		return "VIDEO"
	}
	return "IMAGE"
}

// shape is an asset's width and height as the wire wants them: both, or
// neither.
func shape(a Asset) (w, h *int) {
	if a.Width <= 0 || a.Height <= 0 {
		return nil, nil
	}
	return &a.Width, &a.Height
}

// The two places an asset can be, as Immich names them. Its archive and its
// hidden assets are places a library does not have.
const (
	visibilityTimeline = "timeline"
	visibilityLocked   = "locked"
)

func visibilityOf(a Asset) string {
	if a.Locked {
		return visibilityLocked
	}
	return visibilityTimeline
}

func assetOf(a Asset) assetDTO {
	w, h := shape(a)
	taken := stamp(a.Taken)
	return assetDTO{
		ID: a.ID, Type: kindOf(a), OwnerID: OwnerID, Owner: owner(),
		OriginalFileName: a.Name, OriginalMimeType: a.MIME, OriginalPath: a.Path,
		Checksum:  wireChecksum(a),
		CreatedAt: stamp(a.Added), UpdatedAt: stamp(a.Added),
		FileCreatedAt: taken, FileModifiedAt: taken, LocalDateTime: localStamp(a.Taken),
		Width: w, Height: h, Duration: millis(a),
		Visibility: visibilityOf(a), HasMetadata: true,
		People: []string{}, Tags: []string{},
		ExifInfo: exifDTO{
			DateTimeOriginal: taken, ModifyDate: taken, FileSizeInByte: a.Size,
			ExifImageWidth: w, ExifImageHeight: h,
		},
	}
}

// bucketDTO is one month of a timeline, a column per field: Immich sends a
// month of a hundred thousand pictures as a dozen long arrays rather than a
// hundred thousand objects.
type bucketDTO struct {
	ID               []string   `json:"id"`
	OwnerID          []string   `json:"ownerId"`
	Ratio            []float64  `json:"ratio"`
	Thumbhash        []*string  `json:"thumbhash"`
	FileCreatedAt    []string   `json:"fileCreatedAt"`
	CreatedAt        []string   `json:"createdAt"`
	LocalOffsetHours []float64  `json:"localOffsetHours"`
	IsImage          []bool     `json:"isImage"`
	IsFavorite       []bool     `json:"isFavorite"`
	IsTrashed        []bool     `json:"isTrashed"`
	Visibility       []string   `json:"visibility"`
	Duration         []*int     `json:"duration"`
	LivePhotoVideoID []*string  `json:"livePhotoVideoId"`
	ProjectionType   []*string  `json:"projectionType"`
	City             []*string  `json:"city"`
	Country          []*string  `json:"country"`
	Stack            []*string  `json:"stack"`
	Latitude         []*float64 `json:"latitude"`
	Longitude        []*float64 `json:"longitude"`
}

// ratioOf is width over height, and square for a picture whose shape is not
// known: a grid has to give it some room.
func ratioOf(a Asset) float64 {
	switch {
	case a.Ratio > 0:
		return a.Ratio
	case a.Width > 0 && a.Height > 0:
		return float64(a.Width) / float64(a.Height)
	}
	return 1
}

func bucketOf(assets []Asset) bucketDTO {
	n := len(assets)
	b := bucketDTO{
		ID: make([]string, n), OwnerID: make([]string, n), Ratio: make([]float64, n),
		Thumbhash: make([]*string, n), FileCreatedAt: make([]string, n), CreatedAt: make([]string, n),
		LocalOffsetHours: make([]float64, n), IsImage: make([]bool, n), IsFavorite: make([]bool, n),
		IsTrashed: make([]bool, n), Visibility: make([]string, n), Duration: make([]*int, n),
		LivePhotoVideoID: make([]*string, n), ProjectionType: make([]*string, n),
		City: make([]*string, n), Country: make([]*string, n), Stack: make([]*string, n),
		Latitude: make([]*float64, n), Longitude: make([]*float64, n),
	}
	for i, a := range assets {
		b.ID[i], b.OwnerID[i] = a.ID, OwnerID
		b.Ratio[i] = ratioOf(a)
		b.FileCreatedAt[i], b.CreatedAt[i] = stamp(a.Taken), stamp(a.Added)
		b.LocalOffsetHours[i] = offsetHours(a.Taken)
		b.IsImage[i] = !a.Video
		b.Visibility[i] = visibilityOf(a)
		b.Duration[i] = millis(a)
	}
	return b
}

type albumUserDTO struct {
	Role string  `json:"role"`
	User userDTO `json:"user"`
}

type albumDTO struct {
	ID                         string         `json:"id"`
	AlbumName                  string         `json:"albumName"`
	Description                string         `json:"description"`
	AlbumThumbnailAssetID      *string        `json:"albumThumbnailAssetId"`
	AlbumUsers                 []albumUserDTO `json:"albumUsers"`
	AssetCount                 int            `json:"assetCount"`
	CreatedAt                  string         `json:"createdAt"`
	UpdatedAt                  string         `json:"updatedAt"`
	StartDate                  string         `json:"startDate,omitempty"`
	EndDate                    string         `json:"endDate,omitempty"`
	LastModifiedAssetTimestamp string         `json:"lastModifiedAssetTimestamp,omitempty"`
	HasSharedLink              bool           `json:"hasSharedLink"`
	IsActivityEnabled          bool           `json:"isActivityEnabled"`
	IsPinned                   bool           `json:"isPinned"`
	Shared                     bool           `json:"shared"`
	Order                      string         `json:"order"`
}

func albumOf(a Album) albumDTO {
	d := albumDTO{
		ID: a.ID, AlbumName: a.Name,
		AlbumUsers: []albumUserDTO{{Role: "owner", User: owner()}},
		AssetCount: a.Count,
		CreatedAt:  stamp(a.Created), UpdatedAt: stamp(a.Updated),
		Order: "desc",
	}
	if a.Cover != "" {
		d.AlbumThumbnailAssetID = &a.Cover
	}
	if !a.Oldest.IsZero() {
		d.StartDate, d.EndDate = stamp(a.Oldest), stamp(a.Newest)
		d.LastModifiedAssetTimestamp = stamp(a.Updated)
	}
	return d
}

func albumsOf(albums []Album) []albumDTO {
	out := make([]albumDTO, len(albums))
	for i, a := range albums {
		out[i] = albumOf(a)
	}
	return out
}

// bulkDTO is what became of one ID in a request that named several.
type bulkDTO struct {
	ID      string `json:"id"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// bulkOf reports each ID asked about as done, or not with the reason given.
func bulkOf(asked, done []string, reason string) []bulkDTO {
	did := make(map[string]bool, len(done))
	for _, id := range done {
		did[id] = true
	}
	out := make([]bulkDTO, len(asked))
	for i, id := range asked {
		out[i] = bulkDTO{ID: id, Success: did[id]}
		if !did[id] {
			out[i].Error = reason
		}
	}
	return out
}

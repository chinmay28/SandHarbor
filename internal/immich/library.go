package immich

import (
	"context"
	"errors"
	"io"
	"time"
)

// The errors a Library answers with that the protocol has a status for. Any
// other error is the library's own trouble and is answered as a 500.
var (
	// ErrNotFound is an asset or an album that is not there.
	ErrNotFound = errors.New("not found")
	// ErrExists is an album whose name is taken.
	ErrExists = errors.New("already exists")
	// ErrNoPicture is an asset that is there and has no picture of the size
	// asked for: a kind of file nothing here can draw.
	ErrNoPicture = errors.New("no picture can be made of this file")
	// ErrLocked is a library that has been shut since the session began.
	ErrLocked = errors.New("the library is locked")
	// ErrInvalid is a request the library will not carry out as worded: a
	// name that cannot be a file's, an album with no name.
	ErrInvalid = errors.New("invalid")
	// ErrQuota is an upload the library has no room for: storing it would
	// take the folder uploads are filed in past its quota.
	ErrQuota = errors.New("quota exceeded")
	// ErrWrongPIN is a PIN that does not open the locked folder.
	ErrWrongPIN = errors.New("wrong PIN code")
	// ErrNotElevated is something asked of the locked folder by a session
	// that has not unlocked it, or whose unlocking has lapsed.
	ErrNotElevated = errors.New("the locked folder has not been unlocked")
)

// Asset is one picture or video.
type Asset struct {
	// ID is a UUID: the protocol requires it of every identifier.
	ID string
	// Name is the file's name, and Path where the library keeps it.
	Name string
	Path string
	Size int64
	MIME string
	// Video is false for a picture.
	Video bool
	// Taken is when it was taken, in the zone the library reads dates in:
	// the day and the month it falls on are read off this value as it is.
	Taken time.Time
	// Added is when the library was given it.
	Added time.Time
	// Checksum identifies the bytes. It is the library's own — SAND Vault's
	// is a SHA-256 — and may be empty.
	Checksum string
	// SHA1 is the SHA-1 of the bytes, in hex, if the library knows it.
	// Immich's apps tell whether a picture on the phone is already stored by
	// comparing this, so an asset without one looks to a phone like a
	// picture it has not backed up.
	SHA1 string
	// Width and Height are the picture's size in pixels, as it is seen. Both
	// are zero when the library has not measured it.
	Width, Height int
	// Ratio is width over height, which a library may know — from a
	// thumbnail — without knowing the size. Zero is "not known".
	Ratio float64
	// Duration is how long a video runs, if the library has measured it.
	Duration time.Duration
	// Locked is an asset in the locked folder: one that is on no timeline but
	// the locked one and in no album, and whose bytes are given only to a
	// session that has unlocked the folder.
	Locked bool
}

// Month is one month of a timeline and how many assets it holds.
type Month struct {
	// Key is the month as "2006-01".
	Key   string
	Count int
}

// Query narrows a timeline.
type Query struct {
	// Album is the ID of the album to read, or empty for the whole library.
	Album string
	// Locked reads the locked folder instead: the assets that are in it, and
	// nothing else. ErrNotElevated unless the session has unlocked it.
	Locked bool
}

// Search is what to look for among a library's assets. An empty field is
// not looked at; text matches anywhere in the field, whatever its case.
type Search struct {
	// Name is part of a file's name, and Path part of where it is kept.
	Name, Path string
}

// Stats counts a library.
type Stats struct {
	Images, Videos int
	// Bytes is what the pictures and videos add up to.
	Bytes int64
	// Quota is the limit uploads are held to, nil where there is none.
	Quota *Quota
}

// Quota is a limit on what the place uploads are filed in may hold, and how
// much of it is taken. Used counts everything held against the limit, which
// need not be the timeline's pictures alone.
type Quota struct {
	Limit, Used int64
}

// usage is the account's usage and limit as a client is told them: against
// the quota where there is one, and otherwise what the library holds with no
// limit.
func (q *Quota) usage(held int64) (used int64, limit *int64) {
	if q == nil {
		return held, nil
	}
	return q.Used, &q.Limit
}

// Timeline is a library read by date. Months and assets come newest first.
// Locked assets are left out of all of it but a Query that asks for them, and
// are not found by ID, or searched, except by a session that has unlocked the
// locked folder.
type Timeline interface {
	// Months lists the months that hold anything.
	Months(ctx context.Context, q Query) ([]Month, error)
	// Month lists one month's assets. A month that holds nothing is an empty
	// list, not an error.
	Month(ctx context.Context, key string, q Query) ([]Asset, error)
	// Asset finds one asset, or ErrNotFound.
	Asset(ctx context.Context, id string) (Asset, error)
	// Find lists the assets a search matches, newest first, and at most
	// limit of them.
	Find(ctx context.Context, search Search, limit int) ([]Asset, error)
	Stats(ctx context.Context) (Stats, error)
}

// Size is how large a picture of an asset is wanted.
type Size int

const (
	// Thumbnail is the tile in a grid.
	Thumbnail Size = iota
	// Preview fills a screen.
	Preview
)

// Upload is a file arriving.
type Upload struct {
	Name string
	Size int64
	// Taken is when the sender says it was taken; the zero time is "not
	// said".
	Taken time.Time
	Body  io.ReadSeeker
}

// Media is the bytes of a library. A locked asset's are given to a session
// that has unlocked the locked folder and are ErrNotFound to any other.
type Media interface {
	// Picture is a JPEG of an asset at about the size asked for. ErrNoPicture
	// when there is none to give.
	Picture(ctx context.Context, id string, size Size) ([]byte, error)
	// Open is the file itself. The reader is good for as long as ctx is.
	Open(ctx context.Context, id string) (io.ReadSeeker, Asset, error)
	// Store keeps an upload and answers with the ID it has. duplicate is
	// true when the library already held it and stored nothing.
	Store(ctx context.Context, up Upload) (id string, duplicate bool, err error)
	// Delete erases assets for good. An ID that names nothing is skipped.
	Delete(ctx context.Context, ids []string) error
	// Known answers, for each SHA-1 (hex) that some asset has, that asset's
	// ID. It is how a client asks "do you have this?" before it sends a file.
	Known(ctx context.Context, sha1s []string) (map[string]string, error)
}

// Album is a named list of assets.
type Album struct {
	// ID is a UUID.
	ID   string
	Name string
	// Cover is the ID of the asset that stands for the album, or empty.
	Cover            string
	Created, Updated time.Time
	Count            int
	// Oldest and Newest are when its first and last assets were taken; both
	// are zero for an empty album.
	Oldest, Newest time.Time
}

// AlbumChange is an edit to an album. A nil field is left as it is.
type AlbumChange struct {
	Name  *string
	Cover *string
}

// Albums is the albums of a library.
type Albums interface {
	// Albums lists every album, or only those holding the asset named.
	Albums(ctx context.Context, asset string) ([]Album, error)
	Album(ctx context.Context, id string) (Album, error)
	// CreateAlbum makes an album holding the assets named. ErrExists when
	// the name is taken.
	CreateAlbum(ctx context.Context, name string, assets []string) (Album, error)
	UpdateAlbum(ctx context.Context, id string, change AlbumChange) (Album, error)
	// DeleteAlbum removes the album and none of its assets.
	DeleteAlbum(ctx context.Context, id string) error
	// AddToAlbum answers with the IDs it added: one already in the album, or
	// naming nothing, is left out.
	AddToAlbum(ctx context.Context, id string, assets []string) (added []string, err error)
	// RemoveFromAlbum answers with the IDs it took out.
	RemoveFromAlbum(ctx context.Context, id string, assets []string) (removed []string, err error)
}

// AlbumItems is an album and the assets in it.
type AlbumItems struct {
	Album
	// Items are the IDs of its assets.
	Items []string
}

// Snapshot is the whole library at one moment.
type Snapshot struct {
	// Assets are the timeline's, newest first, with what is already known of
	// their shapes: a snapshot measures nothing. Locked assets are among
	// them, marked, whoever asks: a client that keeps its own copy keeps
	// their names and dates and shows them in its own locked folder, and
	// asks for their bytes once it has unlocked it. No album lists one.
	Assets []Asset
	Albums []AlbumItems
	// Quota is the limit uploads are held to, nil where there is none.
	Quota *Quota
}

// Feed is the library read whole, for a client that keeps its own copy and
// for views that cut across months.
type Feed interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

// LockState is the locked folder as one session finds it.
type LockState struct {
	// PIN is whether a PIN has been set. Without one nothing can be locked.
	PIN bool
	// Unlocked is whether this session has unlocked the folder, and Until
	// when that lapses unless the folder is used first.
	Unlocked bool
	Until    time.Time
}

// Locks is the locked folder: a PIN, the sessions that have given it, and
// which assets are behind it.
//
// Unlocking is a session's own. The session is the one the context names
// (SessionOf): what one phone unlocks stays locked on every other, and to
// whoever else is at the library.
type Locks interface {
	// LockState reports on the folder for the session asking. Asking is not
	// use: it does not keep the folder unlocked.
	LockState(ctx context.Context) (LockState, error)
	// SetPIN sets the PIN, or changes it given the current one; current is
	// empty when there is none yet. ErrWrongPIN when current is not it.
	SetPIN(ctx context.Context, current, next string) error
	// RemovePIN takes the PIN away, given it. ErrInvalid while anything is
	// still locked.
	RemovePIN(ctx context.Context, pin string) error
	// Unlock opens the folder to the session asking, or ErrWrongPIN.
	Unlock(ctx context.Context, pin string) (LockState, error)
	// Lock closes it to that session again.
	Lock(ctx context.Context) error
	// SetLocked moves assets into the locked folder or out of it. Either way
	// needs the session to have unlocked it: ErrNotElevated otherwise.
	SetLocked(ctx context.Context, ids []string, locked bool) error
}

// Library is everything a client is shown: the contract SAND Vault meets for
// this package to speak for it.
//
// Every method is called with a context that names the session asking
// (SessionOf), which is how a library tells whose locked folder is open.
type Library interface {
	Timeline
	Media
	Albums
	Feed
	Locks
}

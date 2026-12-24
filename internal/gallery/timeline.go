package gallery

import (
	"sort"
	"strings"
	"time"
)

// MetaDir is the folder the Library is kept in, under the gallery's home
// folder. Nothing inside a folder of this name is ever shown as a picture.
const MetaDir = ".sand-gallery"

// Item is one picture or video, as the timeline and an album show it.
type Item struct {
	ID    string    `json:"id"`
	Dir   string    `json:"dir"`
	Name  string    `json:"name"`
	Size  int64     `json:"size"`
	Taken time.Time `json:"taken"`
	Video bool      `json:"video,omitempty"`
	// Thumb says the vault holds a thumbnail for the file, so a grid knows
	// which tiles to ask for without asking for each.
	Thumb bool `json:"thumb,omitempty"`
	// Preview says the gallery holds a larger preview of it as well.
	Preview bool `json:"preview,omitempty"`
}

// Path is the item's full path in the vault.
func (it Item) Path() string {
	if it.Dir == "/" || it.Dir == "" {
		return "/" + it.Name
	}
	return it.Dir + "/" + it.Name
}

// Month is one month of the timeline and how many items it holds.
type Month struct {
	Key   string `json:"key"` // "2026-12"
	Count int    `json:"count"`
}

// Timeline is a set of items in the order a gallery shows them: newest first.
type Timeline struct {
	items []Item
	zone  *time.Location
}

// NewTimeline orders items newest first and files them by month in zone, the
// viewer's time zone: a picture taken at 11pm on the 31st belongs to that
// month wherever the server is. A nil zone is UTC. Items in a MetaDir are
// dropped. The slice is not kept.
func NewTimeline(items []Item, zone *time.Location) *Timeline {
	if zone == nil {
		zone = time.UTC
	}
	kept := make([]Item, 0, len(items))
	for _, it := range items {
		if !inMetaDir(it.Dir) {
			kept = append(kept, it)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		if !a.Taken.Equal(b.Taken) {
			return a.Taken.After(b.Taken)
		}
		// The same instant: by path, so the order is the same on every load.
		return a.Path() < b.Path()
	})
	return &Timeline{items: kept, zone: zone}
}

// Len is how many items the timeline holds.
func (t *Timeline) Len() int { return len(t.items) }

// Months lists the months that hold anything, newest first.
func (t *Timeline) Months() []Month {
	var out []Month
	for _, it := range t.items {
		key := t.monthKey(it.Taken)
		if n := len(out); n > 0 && out[n-1].Key == key {
			out[n-1].Count++
			continue
		}
		out = append(out, Month{Key: key, Count: 1})
	}
	return out
}

// Month returns the items of one month, newest first, or nil for a month that
// holds none.
func (t *Timeline) Month(key string) []Item {
	// Sorted by time, so a month is one run: find where it starts.
	start := sort.Search(len(t.items), func(i int) bool {
		return t.monthKey(t.items[i].Taken) <= key
	})
	end := start
	for end < len(t.items) && t.monthKey(t.items[end].Taken) == key {
		end++
	}
	if start == end {
		return nil
	}
	return append([]Item(nil), t.items[start:end]...)
}

func (t *Timeline) monthKey(at time.Time) string {
	return at.In(t.zone).Format("2006-01")
}

// Under reports whether dir is one of folders or below one.
func Under(dir string, folders []string) bool {
	for _, f := range folders {
		if f == "/" || dir == f || strings.HasPrefix(dir, f+"/") {
			return true
		}
	}
	return false
}

func inMetaDir(dir string) bool {
	for _, seg := range strings.Split(dir, "/") {
		if seg == MetaDir {
			return true
		}
	}
	return false
}

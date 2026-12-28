package vault

import (
	"strings"
	"time"
)

// What a folder comes to, so a listing's folders can be put in an order
// other than their names.
//
// A folder in the index is a name: it has no size and no date of its own.
// But "largest first" and "newest first" are asked of a folder's subfolders
// as readily as of its files — a year of photographs filed by month reads in
// order by date and in no order at all by name — and the answer is in the
// index already: what is under each subfolder, added up. One walk of the
// index does it for every subfolder at once, which is the walk a listing
// makes anyway to find them.

// SubfolderTotal is what one subfolder holds, at any depth below it.
type SubfolderTotal struct {
	// Files is how many files are under it and Bytes what they weigh.
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`

	// Modified is the newest modified time of any file under it; absent for
	// a folder that holds none.
	Modified *time.Time `json:"modified_at,omitempty"`
}

// SubfolderTotals adds up what is under each subfolder of dir, keyed by the
// subfolder's name. A subfolder holding no file at any depth has no entry.
func (m *Manifest) SubfolderTotals(dir string) map[string]SubfolderTotal {
	dir = CleanDir(dir)
	prefix := dir
	if prefix != "/" {
		prefix += "/"
	}

	var out map[string]SubfolderTotal
	for _, e := range m.Entries {
		if !strings.HasPrefix(e.Dir, prefix) || len(e.Dir) == len(prefix) {
			continue
		}
		name := e.Dir[len(prefix):]
		if idx := strings.Index(name, "/"); idx >= 0 {
			name = name[:idx]
		}
		if out == nil {
			out = map[string]SubfolderTotal{}
		}
		stat := out[name]
		stat.Files++
		stat.Bytes += e.Size
		if stat.Modified == nil || e.ModifiedAt.After(*stat.Modified) {
			at := e.ModifiedAt
			stat.Modified = &at
		}
		out[name] = stat
	}
	return out
}

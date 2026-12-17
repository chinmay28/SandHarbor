package vault

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Reading a large folder a page at a time.
//
// A folder that has been collected into rather than curated — a camera roll
// with a hundred thousand photographs in it — is one listing, and as one
// listing it was every row of the index under that folder, shards and all,
// serialised into one answer and parsed by a phone before a single row could be
// drawn. Most of that answer was never looked at: nobody scrolls a hundred
// thousand rows, they look at the first screen and then search.
//
// So a listing can be asked for a page at a time. The folder's files are put
// in the order the browser shows them, and only the slice asked for is sent,
// together with what the browser needs to say about the folder as a whole —
// how many files, how much they come to, how many clouds hold them — which is
// cheap to count on the server and would otherwise need every row to be sent.
//
// A request without a limit is the whole folder exactly as before, which is
// what every caller that walks a tree rather than draws one still asks for.

// ListSort is what a page of a listing is ordered by. They are the browser's
// sort keys (see web/src/view.js), and the order is the one it draws in, so a
// page that arrives can be appended to the pages already drawn.
type ListSort string

const (
	SortByName     ListSort = "name"
	SortBySize     ListSort = "size"
	SortByModified ListSort = "modified"
	SortByKind     ListSort = "kind"
)

// MaxListPage is the most files one page may carry. A page is drawn as soon as
// it arrives, so it only has to cover a few screens; the ceiling keeps a client
// from asking for the whole folder by another name.
const MaxListPage = 2000

// ErrBadListOptions is what ListOptions.Validate wraps.
var ErrBadListOptions = errors.New("bad listing options")

// ListOptions says which part of a folder's files to list, and in what order.
// The zero value is the whole folder, by name — what List has always returned.
type ListOptions struct {
	// Offset is how many files, in this order, to skip.
	Offset int
	// Limit is how many files to return after them. Zero is all of them.
	Limit int
	// Sort is the key; empty is by name.
	Sort ListSort
	// Desc reverses it.
	Desc bool
}

// Paged reports whether these options ask for a page rather than the whole
// folder.
func (o ListOptions) Paged() bool { return o.Limit > 0 }

// Validate refuses options no page can be cut by.
func (o ListOptions) Validate() error {
	switch {
	case o.Offset < 0:
		return fmt.Errorf("%w: offset must not be negative", ErrBadListOptions)
	case o.Limit < 0:
		return fmt.Errorf("%w: limit must not be negative", ErrBadListOptions)
	case o.Limit > MaxListPage:
		return fmt.Errorf("%w: limit must be at most %d", ErrBadListOptions, MaxListPage)
	}
	switch o.Sort {
	case "", SortByName, SortBySize, SortByModified, SortByKind:
		return nil
	}
	return fmt.Errorf("%w: cannot sort by %q", ErrBadListOptions, o.Sort)
}

// ListingPage is what a paged listing says about the folder as a whole, beyond
// the files it carries. Absent from a listing that carries every file.
type ListingPage struct {
	// Offset is where in the folder's files this page starts.
	Offset int `json:"offset"`
	// Total is how many files the folder holds directly.
	Total int `json:"total"`
	// Bytes is what all of them come to.
	Bytes int64 `json:"bytes"`
	// Clouds is how many distinct accounts hold a part of any of them.
	Clouds int `json:"clouds"`
	// Sort and Desc are the order the pages are cut from, so a client can tell
	// a page it asked for under an order it has since left.
	Sort ListSort `json:"sort"`
	Desc bool     `json:"desc,omitempty"`
}

// folderTotals counts what ListingPage says about the whole folder.
func folderTotals(files []*Entry) (bytes int64, clouds int) {
	seen := map[string]struct{}{}
	for _, e := range files {
		bytes += e.Size
		for _, s := range e.Shards {
			if s.ProviderID != "" {
				seen[s.ProviderID] = struct{}{}
			}
		}
	}
	return bytes, len(seen)
}

// pageFiles orders files as opts says and returns the slice it asks for,
// sorting a copy and leaving files as it was. An offset past the end is an
// empty page rather than an error: the folder can shrink between two pages.
func pageFiles(files []*Entry, opts ListOptions) []*Entry {
	sorted := append([]*Entry(nil), files...)
	sortEntries(sorted, opts.Sort, opts.Desc)
	if !opts.Paged() {
		return sorted
	}
	start := min(opts.Offset, len(sorted))
	end := min(start+opts.Limit, len(sorted))
	return sorted[start:end]
}

// sortEntries orders files the way the browser does (compareFiles in
// web/src/view.js): by the key, then by name, and the whole of that reversed
// for descending. The ID settles what is left, so two pages cut from the same
// folder never disagree about where a tie goes.
func sortEntries(files []*Entry, key ListSort, desc bool) {
	sort.Slice(files, func(i, j int) bool {
		c := compareEntries(files[i], files[j], key)
		if c == 0 {
			// Not reversed: it is not an order anybody asked for, only a
			// tie-break that has to be the same on every request.
			return files[i].ID < files[j].ID
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
}

func compareEntries(a, b *Entry, key ListSort) int {
	var c int
	switch key {
	case SortBySize:
		c = compareInt64(a.Size, b.Size)
	case SortByModified:
		c = a.ModifiedAt.Compare(b.ModifiedAt)
	case SortByKind:
		c = naturalCompare(extensionOf(a.Name), extensionOf(b.Name))
	}
	if c != 0 {
		return c
	}
	return naturalCompare(a.Name, b.Name)
}

func compareInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// extensionOf is the part of a name after its last dot, lower-cased; empty for
// a name with none or one that only starts with a dot.
func extensionOf(name string) string {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

// naturalCompare orders two names the way a person reads them, which is the
// way the browser's collator does: letters without regard to case, and a run
// of digits as the number it spells, so "clip2" comes before "clip10".
//
// It allocates nothing, because a large folder is sorted with it on every page.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		// Most names are ASCII, and a byte compared as a byte is several
		// times cheaper than one decoded and case-folded as a rune.
		if ca, cb := a[0], b[0]; ca < utf8.RuneSelf && cb < utf8.RuneSelf && !(isDigit(rune(ca)) && isDigit(rune(cb))) {
			if la, lb := lowerASCII(ca), lowerASCII(cb); la != lb {
				if la < lb {
					return -1
				}
				return 1
			}
			a, b = a[1:], b[1:]
			continue
		}
		ra, wa := utf8.DecodeRuneInString(a)
		rb, wb := utf8.DecodeRuneInString(b)
		if isDigit(ra) && isDigit(rb) {
			na, restA := digitRun(a)
			nb, restB := digitRun(b)
			if c := compareDigits(na, nb); c != 0 {
				return c
			}
			a, b = restA, restB
			continue
		}
		la, lb := unicode.ToLower(ra), unicode.ToLower(rb)
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		a, b = a[wa:], b[wb:]
	}
	return compareInt64(int64(len(a)), int64(len(b)))
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// digitRun splits s into its leading run of digits and the rest.
func digitRun(s string) (digits, rest string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}

// compareDigits compares two runs of digits as the numbers they spell, of any
// length: leading zeros dropped, then the longer is larger, then digit by digit.
func compareDigits(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if c := compareInt64(int64(len(a)), int64(len(b))); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

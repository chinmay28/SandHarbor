package vault

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestNaturalCompareReadsNumbersAndIgnoresCase(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"clip2", "clip10", -1},
		{"clip10", "clip2", 1},
		{"IMG_0009", "img_10", -1},
		{"Alpha", "alpha", 0},
		{"a", "ab", -1},
		{"", "a", -1},
		{"007", "7", 0},
		{"x99999999999999999999999", "x100000000000000000000000", -1},
		{"b", "A", 1},
		{"é", "É", 0},
	} {
		if got := naturalCompare(c.a, c.b); got != c.want {
			t.Errorf("naturalCompare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func entriesNamed(names ...string) []*Entry {
	out := make([]*Entry, len(names))
	for i, n := range names {
		out[i] = &Entry{ID: fmt.Sprintf("id%02d", i), Name: n}
	}
	return out
}

func pageNames(files []*Entry) string {
	out := make([]string, len(files))
	for i, e := range files {
		out[i] = e.Name
	}
	return strings.Join(out, " ")
}

func TestSortEntriesFollowsTheBrowsersOrder(t *testing.T) {
	files := entriesNamed("b.txt", "a10.jpg", "a2.jpg", "C.png", "noext")
	files[0].Size, files[1].Size, files[2].Size, files[3].Size, files[4].Size = 5, 1, 5, 3, 0
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, e := range files {
		e.ModifiedAt = base.Add(time.Duration(len(files)-i) * time.Hour)
	}

	for _, c := range []struct {
		key  ListSort
		desc bool
		want string
	}{
		{SortByName, false, "a2.jpg a10.jpg b.txt C.png noext"},
		{SortByName, true, "noext C.png b.txt a10.jpg a2.jpg"},
		// A tie on size falls back to the name, in the same direction.
		{SortBySize, false, "noext a10.jpg C.png a2.jpg b.txt"},
		{SortBySize, true, "b.txt a2.jpg C.png a10.jpg noext"},
		{SortByModified, true, "b.txt a10.jpg a2.jpg C.png noext"},
		{SortByKind, false, "noext a2.jpg a10.jpg C.png b.txt"},
	} {
		got := append([]*Entry(nil), files...)
		sortEntries(got, c.key, c.desc)
		if pageNames(got) != c.want {
			t.Errorf("%s desc=%v: %s, want %s", c.key, c.desc, pageNames(got), c.want)
		}
	}
}

func TestSortEntriesBreaksExactTiesTheSameWayEveryTime(t *testing.T) {
	files := entriesNamed("same", "same", "same")
	files[0].ID, files[1].ID, files[2].ID = "c", "a", "b"
	for _, desc := range []bool{false, true} {
		sortEntries(files, SortByName, desc)
		if got := files[0].ID + files[1].ID + files[2].ID; got != "abc" {
			t.Errorf("desc=%v: ids in order %s, want abc", desc, got)
		}
	}
}

func TestPageFilesCutsTheOrderedSlice(t *testing.T) {
	files := entriesNamed("e", "d", "c", "b", "a")

	if got := pageNames(pageFiles(files, ListOptions{Offset: 1, Limit: 2})); got != "b c" {
		t.Errorf("page = %q, want %q", got, "b c")
	}
	if got := pageNames(pageFiles(files, ListOptions{Offset: 4, Limit: 10})); got != "e" {
		t.Errorf("last page = %q, want %q", got, "e")
	}
	if got := pageFiles(files, ListOptions{Offset: 9, Limit: 2}); len(got) != 0 {
		t.Errorf("past the end = %q, want nothing", pageNames(got))
	}
	if got := pageNames(pageFiles(files, ListOptions{})); got != "a b c d e" {
		t.Errorf("unpaged = %q, want everything", got)
	}
	// The caller's slice is left in the order it was in.
	if pageNames(files) != "e d c b a" {
		t.Errorf("input reordered: %s", pageNames(files))
	}
}

func TestListOptionsValidate(t *testing.T) {
	for _, bad := range []ListOptions{
		{Offset: -1},
		{Limit: -1},
		{Limit: MaxListPage + 1},
		{Sort: "colour"},
	} {
		if err := bad.Validate(); !errors.Is(err, ErrBadListOptions) {
			t.Errorf("%+v: err = %v, want ErrBadListOptions", bad, err)
		}
	}
	for _, good := range []ListOptions{{}, {Limit: MaxListPage, Sort: SortByKind, Desc: true}} {
		if err := good.Validate(); err != nil {
			t.Errorf("%+v: %v", good, err)
		}
	}
}

func TestFolderTotalsCountsBytesAndDistinctClouds(t *testing.T) {
	files := []*Entry{
		{Size: 10, Shards: []Shard{{ProviderID: "a"}, {ProviderID: "b"}}},
		{Size: 5, Shards: []Shard{{ProviderID: "b"}, {ProviderID: "c"}, {}}},
	}
	bytes, clouds := folderTotals(files)
	if bytes != 15 || clouds != 3 {
		t.Errorf("totals = %d bytes on %d clouds, want 15 on 3", bytes, clouds)
	}
}

func TestListPageSendsAPageAndTheFoldersTotals(t *testing.T) {
	v, _ := newTestVault(t, 3)
	ctx := context.Background()

	if err := v.Mkdir(MainScope, "/roll/sub"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	var total int64
	for i := 1; i <= 5; i++ {
		body := []byte(strings.Repeat("x", i))
		total += int64(len(body))
		if _, _, err := v.Upload(ctx, MainScope, "/roll", fmt.Sprintf("img%d.jpg", i), body, UploadOptions{}); err != nil {
			t.Fatalf("Upload: %v", err)
		}
	}

	first, err := v.ListPage(MainScope, "/roll", ListOptions{Limit: 2, Sort: SortBySize, Desc: true})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if got := pageNames(first.Files); got != "img5.jpg img4.jpg" {
		t.Errorf("first page = %s", got)
	}
	if strings.Join(first.Folders, ",") != "sub" {
		t.Errorf("first page folders = %v, want [sub]", first.Folders)
	}
	p := first.Page
	if p == nil || p.Total != 5 || p.Bytes != total || p.Clouds != 3 || p.Offset != 0 ||
		p.Sort != SortBySize || !p.Desc {
		t.Fatalf("page = %+v", p)
	}

	last, err := v.ListPage(MainScope, "/roll", ListOptions{Offset: 4, Limit: 2, Sort: SortBySize, Desc: true})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if got := pageNames(last.Files); got != "img1.jpg" {
		t.Errorf("last page = %s", got)
	}
	// The folders came with the first page; a later one is only more files.
	if len(last.Folders) != 0 || last.Page.Offset != 4 || last.Page.Total != 5 {
		t.Errorf("last page folders = %v, page = %+v", last.Folders, last.Page)
	}

	// Asked for without a limit, it is the whole folder and says nothing of pages.
	whole, err := v.List(MainScope, "/roll")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if whole.Page != nil || len(whole.Files) != 5 {
		t.Errorf("unpaged listing: %d files, page %+v", len(whole.Files), whole.Page)
	}

	if _, err := v.ListPage(MainScope, "/roll", ListOptions{Limit: -1}); !errors.Is(err, ErrBadListOptions) {
		t.Errorf("bad options: err = %v", err)
	}
}

// A camera roll's worth of names, sorted the way every page of it is.
func BenchmarkPageFilesLargeFolder(b *testing.B) {
	files := make([]*Entry, 107_785)
	for i := range files {
		files[i] = &Entry{ID: fmt.Sprint(i), Name: fmt.Sprintf("IMG_%05d.jpg", (i*7919)%len(files))}
	}
	b.ResetTimer()
	for range b.N {
		pageFiles(files, ListOptions{Offset: 50_000, Limit: 500})
	}
}

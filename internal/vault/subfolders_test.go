package vault

import (
	"testing"
	"time"
)

func TestSubfolderTotalsAddUpWhatIsUnderEachSubfolder(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	m := &Manifest{
		Folders: []string{"/Photos/Empty"},
		Entries: []*Entry{
			{Name: "top.jpg", Dir: "/Photos", Size: 1, ModifiedAt: day(9)},
			{Name: "a.jpg", Dir: "/Photos/2026", Size: 10, ModifiedAt: day(1)},
			{Name: "b.jpg", Dir: "/Photos/2026/December", Size: 20, ModifiedAt: day(5)},
			{Name: "c.jpg", Dir: "/Photos/2026/November", Size: 30, ModifiedAt: day(3)},
			{Name: "d.jpg", Dir: "/Photos/2025", Size: 7, ModifiedAt: day(2)},
			// A name that only starts the same is another folder.
			{Name: "e.jpg", Dir: "/Photos2/2026", Size: 99, ModifiedAt: day(8)},
			{Name: "f.jpg", Dir: "/Docs", Size: 4, ModifiedAt: day(4)},
		},
	}

	got := m.SubfolderTotals("/Photos")
	if len(got) != 2 {
		t.Fatalf("stats = %+v", got)
	}
	if s := got["2026"]; s.Files != 3 || s.Bytes != 60 || s.Modified == nil || !s.Modified.Equal(day(5)) {
		t.Errorf("2026 = %+v", s)
	}
	if s := got["2025"]; s.Files != 1 || s.Bytes != 7 || !s.Modified.Equal(day(2)) {
		t.Errorf("2025 = %+v", s)
	}

	root := m.SubfolderTotals("/")
	if s := root["Photos"]; s.Files != 5 || s.Bytes != 68 || !s.Modified.Equal(day(9)) {
		t.Errorf("/Photos = %+v", s)
	}
	if s := root["Photos2"]; s.Files != 1 || s.Bytes != 99 {
		t.Errorf("/Photos2 = %+v", s)
	}
	if got := m.SubfolderTotals("/Docs"); got != nil {
		t.Errorf("a folder with no subfolders: %+v", got)
	}
}

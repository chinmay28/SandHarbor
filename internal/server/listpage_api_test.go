package server

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

func TestListOptionsReadsAPageFromTheQuery(t *testing.T) {
	opts, err := listOptions(url.Values{"offset": {"500"}, "limit": {"250"}, "sort": {"size"}, "order": {"desc"}})
	if err != nil {
		t.Fatalf("listOptions: %v", err)
	}
	if want := (vault.ListOptions{Offset: 500, Limit: 250, Sort: vault.SortBySize, Desc: true}); opts != want {
		t.Errorf("opts = %+v, want %+v", opts, want)
	}

	if opts, err := listOptions(url.Values{}); err != nil || opts != (vault.ListOptions{}) {
		t.Errorf("no query = %+v, %v; want the whole folder", opts, err)
	}

	for _, bad := range []url.Values{
		{"limit": {"lots"}},
		{"offset": {"-1"}},
		{"limit": {fmt.Sprint(vault.MaxListPage + 1)}},
		{"sort": {"colour"}},
		{"order": {"sideways"}},
	} {
		if _, err := listOptions(bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestFilesListingComesAPageAtATime(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)

	c.json(http.MethodPost, "/api/folders", map[string]any{"path": "/roll/sub"})
	for i := 1; i <= 5; i++ {
		c.upload(fmt.Sprintf("img%d.jpg", i), "/roll", []byte("x"))
	}

	w, body := c.json(http.MethodGet, "/api/files?path=/roll&limit=2&order=desc", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("first page: %d %v", w.Code, body)
	}
	files := body["files"].([]any)
	if len(files) != 2 || files[0].(map[string]any)["name"] != "img5.jpg" {
		t.Errorf("first page files = %v", files)
	}
	if folders := body["folders"].([]any); len(folders) != 1 || folders[0] != "sub" {
		t.Errorf("first page folders = %v", folders)
	}
	page := body["page"].(map[string]any)
	if page["total"] != float64(5) || page["offset"] != float64(0) || page["sort"] != "name" || page["desc"] != true {
		t.Errorf("page = %v", page)
	}

	_, body = c.json(http.MethodGet, "/api/files?path=/roll&offset=4&limit=2&order=desc", nil)
	if files := body["files"].([]any); len(files) != 1 || files[0].(map[string]any)["name"] != "img1.jpg" {
		t.Errorf("last page files = %v", files)
	}
	if folders := body["folders"].([]any); len(folders) != 0 {
		t.Errorf("a later page repeated the folders: %v", folders)
	}

	// Without a limit it is the listing it always was.
	_, body = c.json(http.MethodGet, "/api/files?path=/roll", nil)
	if _, paged := body["page"]; paged || len(body["files"].([]any)) != 5 {
		t.Errorf("whole listing = %v", body)
	}

	if w, _ := c.json(http.MethodGet, "/api/files?path=/roll&limit=-3", nil); w.Code != http.StatusBadRequest {
		t.Errorf("bad limit: %d, want 400", w.Code)
	}
}

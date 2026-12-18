package server

import (
	"net/http"
	"testing"
)

const apiRestrictedPassword = "restricted files only"

// restrictedClient is an unlocked vault with one file in /private, a password
// set for restricted files and /private marked restricted.
func restrictedClient(t *testing.T) (*testClient, string) {
	t.Helper()
	c := newTestClient(t)
	c.setup("a vault password", 3)
	c.json(http.MethodPost, "/api/folders", map[string]any{"path": "/private"})
	file := c.uploadInto("", "diary.txt", "/private", []byte("dear diary"))
	id, _ := file["id"].(string)

	w, body := c.json(http.MethodPost, "/api/restricted/password", map[string]any{"password": apiRestrictedPassword})
	if w.Code != http.StatusOK || body["configured"] != true {
		t.Fatalf("set password: %d %v", w.Code, body)
	}
	w, body = c.json(http.MethodPost, "/api/restricted/mark", map[string]any{"path": "/private", "restricted": true})
	if w.Code != http.StatusOK || body["folder"] != true {
		t.Fatalf("mark: %d %v", w.Code, body)
	}
	return c, id
}

func TestRestrictedFilesAreListedAndRefusedOverTheAPI(t *testing.T) {
	c, id := restrictedClient(t)

	w, body := c.json(http.MethodGet, "/api/files?path=/private", nil)
	if w.Code != http.StatusOK || body["restricted"] != "/private" {
		t.Fatalf("listing: %d %v", w.Code, body)
	}
	if names := c.listNames(t, "", "/private"); len(names) != 1 || names[0] != "diary.txt" {
		t.Fatalf("listing names: %v", names)
	}
	_, root := c.json(http.MethodGet, "/api/files?path=/", nil)
	if marks, _ := root["restricted_folders"].(map[string]any); marks["/private"] != true {
		t.Fatalf("root listing does not mark /private: %v", root["restricted_folders"])
	}

	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/api/files/" + id + "/content"},
		{http.MethodGet, "/api/files/" + id + "/thumb"},
		{http.MethodPost, "/api/files/" + id + "/stream"},
	} {
		w, body := c.json(req.method, req.path, nil)
		if w.Code != http.StatusForbidden || body["code"] != "RESTRICTED" {
			t.Fatalf("%s %s: %d %v", req.method, req.path, w.Code, body)
		}
	}
	w, body = c.json(http.MethodPost, "/api/folders/zip", map[string]any{"path": "/private"})
	if w.Code != http.StatusForbidden || body["code"] != "RESTRICTED" {
		t.Fatalf("zip: %d %v", w.Code, body)
	}

	// A wrong password is not a reason to drop the session.
	w, body = c.json(http.MethodPost, "/api/restricted/open", map[string]any{"password": "nope"})
	if body["code"] != "WRONG_PASSWORD" {
		t.Fatalf("open with a wrong password: %d %v", w.Code, body)
	}
	if w, _ := c.json(http.MethodGet, "/api/files?path=/", nil); w.Code != http.StatusOK {
		t.Fatalf("session gone after a wrong restricted password: %d", w.Code)
	}

	w, body = c.json(http.MethodPost, "/api/restricted/open", map[string]any{"password": apiRestrictedPassword, "minutes": 5})
	if w.Code != http.StatusOK || body["open"] != true || body["idle_seconds"] != float64(300) {
		t.Fatalf("open: %d %v", w.Code, body)
	}
	w = c.do(http.MethodGet, "/api/files/"+id+"/content", nil, "")
	if w.Code != http.StatusOK || w.Body.String() != "dear diary" {
		t.Fatalf("content once open: %d %q", w.Code, w.Body.String())
	}

	w, body = c.json(http.MethodPost, "/api/restricted/close", nil)
	if w.Code != http.StatusOK || body["open"] != false {
		t.Fatalf("close: %d %v", w.Code, body)
	}
	if w := c.do(http.MethodGet, "/api/files/"+id+"/content", nil, ""); w.Code != http.StatusForbidden {
		t.Fatalf("content after close: %d", w.Code)
	}
}

func TestUnmarkingOverTheAPINeedsRestrictedFilesOpen(t *testing.T) {
	c, id := restrictedClient(t)
	unmark := map[string]any{"path": "/private", "restricted": false}

	w, body := c.json(http.MethodPost, "/api/restricted/mark", unmark)
	if w.Code != http.StatusForbidden || body["code"] != "RESTRICTED" {
		t.Fatalf("unmark while closed: %d %v", w.Code, body)
	}
	c.json(http.MethodPost, "/api/restricted/open", map[string]any{"password": apiRestrictedPassword})

	w, body = c.json(http.MethodPost, "/api/restricted/mark",
		map[string]any{"path": "/private/diary.txt", "restricted": false})
	if w.Code != http.StatusConflict || body["code"] != "RESTRICTED_BY_FOLDER" {
		t.Fatalf("unmark inside a restricted folder: %d %v", w.Code, body)
	}

	w, body = c.json(http.MethodPost, "/api/restricted/mark", unmark)
	if w.Code != http.StatusOK || body["files"] != float64(1) {
		t.Fatalf("unmark: %d %v", w.Code, body)
	}
	c.json(http.MethodPost, "/api/restricted/close", nil)
	if w := c.do(http.MethodGet, "/api/files/"+id+"/content", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("content after unmarking: %d", w.Code)
	}
}

func TestTheRestrictedPasswordOverTheAPI(t *testing.T) {
	c := newTestClient(t)
	c.setup("a vault password", 3)

	_, body := c.json(http.MethodGet, "/api/restricted", nil)
	if body["configured"] != false || body["open"] != false {
		t.Fatalf("fresh status: %v", body)
	}
	w, body := c.json(http.MethodPost, "/api/restricted/mark", map[string]any{"path": "/", "restricted": true})
	if w.Code != http.StatusConflict || body["code"] != "NO_RESTRICTION_PASSWORD" {
		t.Fatalf("mark with no password: %d %v", w.Code, body)
	}

	c.json(http.MethodPost, "/api/restricted/password", map[string]any{"password": "first one"})
	w, body = c.json(http.MethodPost, "/api/restricted/password", map[string]any{"current": "wrong", "password": "second"})
	if body["code"] != "WRONG_PASSWORD" {
		t.Fatalf("change with a wrong current password: %d %v", w.Code, body)
	}
	w, _ = c.json(http.MethodPost, "/api/restricted/password", map[string]any{"current": "first one", "password": "second"})
	if w.Code != http.StatusOK {
		t.Fatalf("change: %d", w.Code)
	}
	w, body = c.json(http.MethodPost, "/api/restricted/password/remove", map[string]any{"password": "second"})
	if w.Code != http.StatusOK || body["configured"] != false {
		t.Fatalf("remove: %d %v", w.Code, body)
	}
}

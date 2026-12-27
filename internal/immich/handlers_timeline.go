package immich

import (
	"bytes"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// timelineQuery reads which timeline a request is for. shown is false for
// the ones a library never has anything in — favourites, the archive, the
// bin, a person, a tag, somebody else's — which are answered empty without
// asking it.
func timelineQuery(q url.Values) (query Query, ascending, shown bool) {
	shown = true
	switch {
	case q.Get("isFavorite") == "true", q.Get("isTrashed") == "true",
		q.Get("personId") != "", q.Get("tagId") != "", q.Get("bbox") != "",
		q.Get("hasCoordinates") == "true":
		shown = false
	case q.Get("userId") != "" && q.Get("userId") != OwnerID:
		shown = false
	}
	if v := q.Get("visibility"); v != "" && v != "timeline" {
		shown = false
	}
	return Query{Album: q.Get("albumId")}, q.Get("order") == "asc", shown
}

type bucketCountDTO struct {
	TimeBucket string `json:"timeBucket"`
	Count      int    `json:"count"`
}

// handleBuckets lists the months that hold anything and how many each holds:
// what a client lays the whole timeline out from before it has a picture.
func (a *api) handleBuckets(w http.ResponseWriter, r *http.Request) {
	query, ascending, shown := timelineQuery(r.URL.Query())
	out := []bucketCountDTO{}
	if shown {
		months, err := a.Library.Months(r.Context(), query)
		if err != nil {
			libraryError(w, err)
			return
		}
		for _, m := range months {
			out = append(out, bucketCountDTO{TimeBucket: bucketKey(m.Key), Count: m.Count})
		}
		if ascending {
			slices.Reverse(out)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleBucket lists one month's assets.
func (a *api) handleBucket(w http.ResponseWriter, r *http.Request) {
	query, ascending, shown := timelineQuery(r.URL.Query())
	month, ok := monthOf(r.URL.Query().Get("timeBucket"))
	if !ok {
		fail(w, http.StatusBadRequest, "timeBucket must be a date")
		return
	}
	var assets []Asset
	if shown {
		var err error
		if assets, err = a.Library.Month(r.Context(), month, query); err != nil {
			libraryError(w, err)
			return
		}
		if ascending {
			assets = slices.Clone(assets)
			slices.Reverse(assets)
		}
	}
	writeJSON(w, http.StatusOK, bucketOf(assets))
}

func (a *api) handleAssetStats(w http.ResponseWriter, r *http.Request) {
	_, _, shown := timelineQuery(r.URL.Query())
	var stats Stats
	if shown {
		var err error
		if stats, err = a.Library.Stats(r.Context()); err != nil {
			libraryError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"images": stats.Images, "videos": stats.Videos, "total": stats.Images + stats.Videos,
	})
}

func (a *api) handleAsset(w http.ResponseWriter, r *http.Request) {
	asset, err := a.Library.Asset(r.Context(), r.PathValue("id"))
	if err != nil {
		libraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assetOf(asset))
}

// mediaHeaders marks an answer as somebody's picture: not for a shared cache
// to keep, and not for a browser to run. The vault's own pages send the same.
func mediaHeaders(w http.ResponseWriter, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
}

// handlePicture serves a picture of an asset: the tile for a grid, or the
// one that fills a screen. Immich's "fullsize" is its largest made picture,
// which here is the preview.
func (a *api) handlePicture(w http.ResponseWriter, r *http.Request) {
	size := Thumbnail
	if s := r.URL.Query().Get("size"); s == "preview" || s == "fullsize" {
		size = Preview
	}
	data, err := a.Library.Picture(r.Context(), r.PathValue("id"), size)
	if err != nil {
		libraryError(w, err)
		return
	}
	mediaHeaders(w, "image/jpeg")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// handleOriginal serves the file itself, in ranges where they are asked for:
// it is also what plays a video, which SAND Vault does not transcode.
func (a *api) handleOriginal(w http.ResponseWriter, r *http.Request) {
	body, asset, err := a.Library.Open(r.Context(), r.PathValue("id"))
	if err != nil {
		libraryError(w, err)
		return
	}
	contentType, disposition := asset.MIME, "inline"
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	// Only a picture or a video is shown in the page's own origin. Anything
	// else that found its way into the library is handed over as a download.
	if !strings.HasPrefix(contentType, "image/") && !strings.HasPrefix(contentType, "video/") ||
		strings.HasPrefix(contentType, "image/svg") {
		disposition = "attachment"
	}
	mediaHeaders(w, contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": asset.Name}))
	http.ServeContent(w, r, "", asset.Added, body)
}

// uploadMemory is how much of an upload is held in memory before the rest is
// spooled to a temporary file.
const uploadMemory = 32 << 20

// handleUpload takes one file. Where it is filed is the library's to say.
func (a *api) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.MaxUpload)
	if err := r.ParseMultipartForm(uploadMemory); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(w, http.StatusRequestEntityTooLarge, "that file is larger than one upload may carry")
			return
		}
		fail(w, http.StatusBadRequest, "could not read the upload")
		return
	}
	defer r.MultipartForm.RemoveAll()

	files := r.MultipartForm.File["assetData"]
	if len(files) != 1 {
		fail(w, http.StatusBadRequest, "assetData must be one file")
		return
	}
	header := files[0]
	body, err := header.Open()
	if err != nil {
		fail(w, http.StatusBadRequest, "could not read the upload")
		return
	}
	defer body.Close()

	name := header.Filename
	if given := strings.TrimSpace(r.FormValue("filename")); given != "" {
		name = given
	}
	// The zero time, for a date that is missing or unreadable, is the
	// library's "not said".
	taken, _ := time.Parse(time.RFC3339Nano, r.FormValue("fileCreatedAt"))

	id, duplicate, err := a.Library.Store(r.Context(), Upload{Name: name, Size: header.Size, Taken: taken, Body: body})
	if err != nil {
		libraryError(w, err)
		return
	}
	if duplicate {
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "status": "duplicate"})
		return
	}
	// The pages that are open are told, which is how a picture appears on a
	// timeline without the timeline being asked for again.
	if asset, err := a.Library.Asset(r.Context(), id); err == nil {
		a.socket.emit(a.Sessions, "on_upload_success", assetOf(asset))
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "status": "created"})
}

// handleUploadCheck is asked, before a browser uploads, which files the
// server already holds, by their SHA-1. A vault's checksums are SHA-256, so
// the question cannot be answered from the index; every file is accepted,
// and Store is what turns away one that is already there.
func (a *api) handleUploadCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Assets []struct {
			ID string `json:"id"`
		} `json:"assets"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	results := make([]map[string]string, len(req.Assets))
	for i, asset := range req.Assets {
		results[i] = map[string]string{"id": asset.ID, "action": "accept"}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// handleAssetsDelete erases assets. There is no bin: "force" or not, a
// delete is a delete, which handleFeatures has told the client.
func (a *api) handleAssetsDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 {
		fail(w, http.StatusBadRequest, "ids must name at least one asset")
		return
	}
	if err := a.Library.Delete(r.Context(), req.IDs); err != nil {
		libraryError(w, err)
		return
	}
	a.socket.emit(a.Sessions, "on_asset_delete_many", req.IDs)
	w.WriteHeader(http.StatusNoContent)
}

// searchLimit is how many assets one search answers with at most.
const searchLimit = 500

// handleSearch looks for assets by what a library knows of them, which is
// their names and where they are kept. Immich's default search is by what a
// picture shows; with that turned off its page sends the words as a plain
// query, and they are taken for part of a file's name. A search by anything
// a vault does not record — a description, a place, a camera — finds
// nothing, which is the truth.
func (a *api) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query            string `json:"query"`
		OriginalFileName string `json:"originalFileName"`
		OriginalPath     string `json:"originalPath"`
		Description      string `json:"description"`
		OCR              string `json:"ocr"`
		Page             int    `json:"page"`
		Size             int    `json:"size"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	search := Search{Name: req.OriginalFileName, Path: req.OriginalPath}
	if search.Name == "" {
		search.Name = req.Query
	}
	limit := searchLimit
	if req.Size > 0 && req.Size < limit {
		limit = req.Size
	}
	items := []assetDTO{}
	// Everything a search finds is on its first page.
	if search != (Search{}) && req.Description == "" && req.OCR == "" && req.Page <= 1 {
		found, err := a.Library.Find(r.Context(), search, limit)
		if err != nil {
			libraryError(w, err)
			return
		}
		for _, asset := range found {
			items = append(items, assetOf(asset))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"assets": map[string]any{
			"count": len(items), "total": len(items), "items": items,
			"nextPage": nil, "nextCursor": nil, "facets": []any{},
		},
		"albums": map[string]any{"count": 0, "total": 0, "items": []any{}, "facets": []any{}},
	})
}

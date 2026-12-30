package immich

import (
	"net/http"
)

// handleAlbums lists the albums, or those one asset is in. Nothing is ever
// shared, so the list of shared albums is empty.
func (a *api) handleAlbums(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("isShared") == "true" || q.Get("isOwned") == "false" {
		writeJSON(w, http.StatusOK, []albumDTO{})
		return
	}
	albums, err := a.Library.Albums(r.Context(), q.Get("assetId"))
	if err != nil {
		libraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, albumsOf(albums))
}

func (a *api) handleAlbumStats(w http.ResponseWriter, r *http.Request) {
	albums, err := a.Library.Albums(r.Context(), "")
	if err != nil {
		libraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"owned": len(albums), "shared": 0, "notShared": len(albums)})
}

func (a *api) handleAlbum(w http.ResponseWriter, r *http.Request) {
	album, err := a.Library.Album(r.Context(), r.PathValue("id"))
	if err != nil {
		libraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, albumOf(album))
}

func (a *api) handleAlbumCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlbumName   string   `json:"albumName"`
		Description string   `json:"description"`
		AssetIDs    []string `json:"assetIds"`
		AlbumUsers  []any    `json:"albumUsers"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.AlbumUsers) > 0 {
		fail(w, http.StatusBadRequest, "SAND Vault does not keep shared albums: a vault has one owner")
		return
	}
	if req.Description != "" {
		fail(w, http.StatusBadRequest, "SAND Vault does not keep album descriptions")
		return
	}
	album, err := a.Library.CreateAlbum(r.Context(), req.AlbumName, req.AssetIDs)
	if err != nil {
		libraryError(w, err)
		return
	}
	a.changed()
	writeJSON(w, http.StatusCreated, albumOf(album))
}

// handleAlbumUpdate renames an album or chooses its cover. The other things
// Immich keeps on an album — a description, an order, a pin, comments — have
// nowhere to be kept, and asking for one is refused rather than forgotten.
func (a *api) handleAlbumUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlbumName             *string `json:"albumName"`
		AlbumThumbnailAssetID *string `json:"albumThumbnailAssetId"`
		Description           *string `json:"description"`
		Order                 *string `json:"order"`
		IsActivityEnabled     *bool   `json:"isActivityEnabled"`
		IsPinned              *bool   `json:"isPinned"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	switch {
	case req.Description != nil && *req.Description != "":
		fail(w, http.StatusBadRequest, "SAND Vault does not keep album descriptions")
		return
	case req.Order != nil && *req.Order != "desc":
		fail(w, http.StatusBadRequest, "SAND Vault does not keep an order for an album: it is shown newest first")
		return
	case req.IsActivityEnabled != nil && *req.IsActivityEnabled:
		fail(w, http.StatusBadRequest, "SAND Vault does not keep comments or likes")
		return
	case req.IsPinned != nil && *req.IsPinned:
		fail(w, http.StatusBadRequest, "SAND Vault does not keep pinned albums")
		return
	}
	album, err := a.Library.UpdateAlbum(r.Context(), r.PathValue("id"),
		AlbumChange{Name: req.AlbumName, Cover: req.AlbumThumbnailAssetID})
	if err != nil {
		libraryError(w, err)
		return
	}
	a.changed()
	writeJSON(w, http.StatusOK, albumOf(album))
}

func (a *api) handleAlbumDelete(w http.ResponseWriter, r *http.Request) {
	if err := a.Library.DeleteAlbum(r.Context(), r.PathValue("id")); err != nil {
		libraryError(w, err)
		return
	}
	a.changed()
	w.WriteHeader(http.StatusNoContent)
}

type idsDTO struct {
	IDs []string `json:"ids"`
}

// handleAlbumAdd puts assets in an album. One that was already there is
// reported as a duplicate, which is how Immich says so.
func (a *api) handleAlbumAdd(w http.ResponseWriter, r *http.Request) {
	var req idsDTO
	if !readJSON(w, r, &req) {
		return
	}
	added, err := a.Library.AddToAlbum(r.Context(), r.PathValue("id"), req.IDs)
	if err != nil {
		libraryError(w, err)
		return
	}
	if len(added) > 0 {
		a.changed()
	}
	writeJSON(w, http.StatusOK, bulkOf(req.IDs, added, "duplicate"))
}

func (a *api) handleAlbumRemove(w http.ResponseWriter, r *http.Request) {
	var req idsDTO
	if !readJSON(w, r, &req) {
		return
	}
	removed, err := a.Library.RemoveFromAlbum(r.Context(), r.PathValue("id"), req.IDs)
	if err != nil {
		libraryError(w, err)
		return
	}
	if len(removed) > 0 {
		a.changed()
	}
	writeJSON(w, http.StatusOK, bulkOf(req.IDs, removed, "not_found"))
}

// handleAlbumsAdd puts the same assets in several albums at once.
func (a *api) handleAlbumsAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlbumIDs []string `json:"albumIds"`
		AssetIDs []string `json:"assetIds"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	added := 0
	// Told on the way out, whichever way that is: a failure part way
	// through leaves the albums before it changed.
	defer func() {
		if added > 0 {
			a.changed()
		}
	}()
	for _, id := range req.AlbumIDs {
		fresh, err := a.Library.AddToAlbum(r.Context(), id, req.AssetIDs)
		if err != nil {
			libraryError(w, err)
			return
		}
		added += len(fresh)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

package immich

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
)

// handleUploadCheck is asked, before a client uploads, which of its files
// the server already holds, by their SHA-1. One the library knows by that
// checksum is not sent at all; the rest are, and Store has the last word on
// whether each is new.
func (a *api) handleUploadCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Assets []struct {
			ID       string `json:"id"`
			Checksum string `json:"checksum"`
		} `json:"assets"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	sums := make([]string, 0, len(req.Assets))
	for _, asset := range req.Assets {
		if sum := sha1Of(asset.Checksum); sum != "" {
			sums = append(sums, sum)
		}
	}
	known, err := a.Library.Known(r.Context(), sums)
	if err != nil {
		libraryError(w, err)
		return
	}
	results := make([]map[string]any, len(req.Assets))
	for i, asset := range req.Assets {
		if id, ok := known[sha1Of(asset.Checksum)]; ok {
			results[i] = map[string]any{"id": asset.ID, "action": "reject", "reason": "duplicate", "assetId": id, "isTrashed": false}
			continue
		}
		results[i] = map[string]any{"id": asset.ID, "action": "accept"}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// handleFolders lists the folders that hold pictures, as Immich's folder
// view wants them: every folder with a picture directly in it.
func (a *api) handleFolders(w http.ResponseWriter, r *http.Request) {
	snap, err := a.Library.Snapshot(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	seen := map[string]bool{}
	folders := []string{}
	for _, asset := range snap.Assets {
		if asset.Locked {
			continue // the locked folder is its own view, not a folder of this one
		}
		if dir := path.Dir(asset.Path); !seen[dir] {
			seen[dir] = true
			folders = append(folders, dir)
		}
	}
	sort.Strings(folders)
	writeJSON(w, http.StatusOK, folders)
}

// handleFolder lists the pictures directly in one folder, by name.
func (a *api) handleFolder(w http.ResponseWriter, r *http.Request) {
	snap, err := a.Library.Snapshot(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	dir := "/" + strings.Trim(r.URL.Query().Get("path"), "/")
	out := []assetDTO{}
	for _, asset := range snap.Assets {
		if !asset.Locked && path.Dir(asset.Path) == dir {
			out = append(out, assetOf(asset))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OriginalFileName < out[j].OriginalFileName })
	writeJSON(w, http.StatusOK, out)
}

// defaultArchiveSize is how much one downloaded archive holds unless the
// client says otherwise: Immich's own default.
const defaultArchiveSize = int64(4) << 30

// handleDownloadInfo plans a download of several assets: which go in which
// archive, so that no archive is larger than the client can take.
func (a *api) handleDownloadInfo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AssetIDs    []string `json:"assetIds"`
		AlbumID     string   `json:"albumId"`
		UserID      string   `json:"userId"`
		ArchiveSize int64    `json:"archiveSize"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ArchiveSize <= 0 {
		req.ArchiveSize = defaultArchiveSize
	}
	snap, err := a.Library.Snapshot(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	sizes := make(map[string]int64, len(snap.Assets))
	for _, asset := range snap.Assets {
		sizes[asset.ID] = asset.Size
	}
	var ids []string
	switch {
	case len(req.AssetIDs) > 0:
		ids = req.AssetIDs
	case req.AlbumID != "":
		found := false
		for _, album := range snap.Albums {
			if album.ID == req.AlbumID {
				ids, found = album.Items, true
			}
		}
		if !found {
			libraryError(w, ErrNotFound)
			return
		}
	case req.UserID == OwnerID:
		for _, asset := range snap.Assets {
			if !asset.Locked {
				ids = append(ids, asset.ID)
			}
		}
	default:
		fail(w, http.StatusBadRequest, "assetIds, albumId, or userId is required")
		return
	}

	type archive struct {
		AssetIDs []string `json:"assetIds"`
		Size     int64    `json:"size"`
	}
	archives := []archive{}
	var total int64
	current := archive{AssetIDs: []string{}}
	for _, id := range ids {
		size, ok := sizes[id]
		if !ok {
			continue
		}
		if len(current.AssetIDs) > 0 && current.Size+size > req.ArchiveSize {
			archives = append(archives, current)
			current = archive{AssetIDs: []string{}}
		}
		current.AssetIDs = append(current.AssetIDs, id)
		current.Size += size
		total += size
	}
	if len(current.AssetIDs) > 0 {
		archives = append(archives, current)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"totalSize": total, "archives": archives})
}

// handleDownloadArchive sends several assets as one zip, written as it is
// read: no file is held whole, and none is compressed again — pictures and
// videos are compressed already.
func (a *api) handleDownloadArchive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AssetIDs []string `json:"assetIds"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.AssetIDs) == 0 {
		fail(w, http.StatusBadRequest, "assetIds must name at least one asset")
		return
	}
	// The first is opened before anything is sent, so that a request for
	// nothing that exists is an error and not an empty archive.
	body, asset, err := a.Library.Open(r.Context(), req.AssetIDs[0])
	if err != nil {
		libraryError(w, err)
		return
	}
	mediaHeaders(w, "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="immich.zip"`)
	out := zip.NewWriter(w)
	used := map[string]int{}
	for i, id := range req.AssetIDs {
		if i > 0 {
			if body, asset, err = a.Library.Open(r.Context(), id); err != nil {
				// Too late to say so: the archive ends without it, and
				// without the directory that would make it look whole.
				a.Logf("immich: archive: %s: %v", id, err)
				return
			}
		}
		entry, err := out.CreateHeader(&zip.FileHeader{Name: archiveName(asset.Name, used), Method: zip.Store, Modified: asset.Taken})
		if err == nil {
			_, err = io.Copy(entry, body)
		}
		if closer, ok := body.(io.Closer); ok {
			closer.Close()
		}
		if err != nil {
			return
		}
	}
	_ = out.Close()
}

// archiveName is a file's name in an archive, with a number put before its
// extension if the archive already has one of that name: two pictures from
// two folders are often both IMG_0001.jpg.
func archiveName(name string, used map[string]int) string {
	n := used[name]
	used[name]++
	if n == 0 {
		return name
	}
	ext := path.Ext(name)
	return fmt.Sprintf("%s+%d%s", strings.TrimSuffix(name, ext), n, ext)
}

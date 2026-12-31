package immich

import "net/http"

// routes is the whole of what this package answers. It reads top to bottom
// as: what works, what is asked and has no answer but "none", and what is
// refused.
func (a *api) routes() {
	open := func(pattern string, h http.HandlerFunc) { a.mux.HandleFunc(pattern, h) }
	on := func(pattern string, h http.HandlerFunc) { a.mux.HandleFunc(pattern, a.authed(h)) }
	// none answers a question about something a library does not have.
	none := func(pattern string, payload any) { on(pattern, answer(http.StatusOK, payload)) }
	list := []any{}

	// --- Asked before anybody has signed in ------------------------------
	open("GET /.well-known/immich", answer(http.StatusOK, map[string]any{"api": map[string]string{"endpoint": "/api"}}))
	open("GET /api/server/ping", answer(http.StatusOK, map[string]string{"res": "pong"}))
	open("GET /api/server/version", a.handleVersion)
	open("GET /api/server/features", a.handleFeatures)
	open("GET /api/server/config", a.handleConfig)
	open("GET /api/server/media-types", a.handleMediaTypes)
	open("GET /api/public/config", a.handlePublicConfig)
	open("GET /api/public/config/defaults", a.handlePublicConfig)
	open("POST /api/auth/login", a.handleLogin)
	open("POST /api/auth/logout", a.handleLogout)
	open("GET /api/socket.io/", a.socket.handler(a.Sessions))
	open("GET /custom.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	})

	// --- The server and the one user it has -------------------------------
	on("POST /api/auth/validateToken", answer(http.StatusOK, map[string]bool{"authStatus": true}))
	on("GET /api/auth/status", a.handleAuthStatus)
	on("GET /api/config", a.handleUserConfig)
	on("GET /api/config/defaults", a.handleUserConfig)
	on("GET /api/server/about", a.handleAbout)
	on("GET /api/server/storage", a.handleStorage)
	on("GET /api/server/version-check", answer(http.StatusOK, map[string]any{"checkedAt": nil, "releaseVersion": nil}))
	none("GET /api/server/version-history", list)
	on("GET /api/users/me", a.handleMe)
	on("GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, []userDTO{a.me(0, nil).userDTO})
	})
	on("GET /api/users/{id}", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, a.me(0, nil).userDTO) })
	on("GET /api/users/me/preferences", a.handlePreferences)
	on("GET /api/users/me/onboarding", answer(http.StatusOK, map[string]bool{"isOnboarded": true}))
	// A licence is Immich's way of saying thank you to Immich. There is none
	// here to show, and Immich's own answer for that is a 404.
	on("GET /api/users/me/license", func(w http.ResponseWriter, r *http.Request) { fail(w, http.StatusNotFound, "Not Found") })
	on("GET /api/server/license", func(w http.ResponseWriter, r *http.Request) { fail(w, http.StatusNotFound, "Not Found") })

	// --- The timeline ------------------------------------------------------
	on("GET /api/timeline/buckets", a.handleBuckets)
	on("GET /api/timeline/bucket", a.handleBucket)

	// --- Pictures ----------------------------------------------------------
	on("GET /api/assets/statistics", a.handleAssetStats)
	on("GET /api/assets/{id}", a.handleAsset)
	on("GET /api/assets/{id}/thumbnail", a.handlePicture)
	on("GET /api/assets/{id}/original", a.handleOriginal)
	on("GET /api/assets/{id}/video/playback", a.handleOriginal)
	on("POST /api/assets", a.handleUpload)
	on("POST /api/assets/bulk-upload-check", a.handleUploadCheck)
	on("DELETE /api/assets", a.handleAssetsDelete)
	on("POST /api/search/metadata", a.handleSearch)
	on("GET /api/view/folder/unique-paths", a.handleFolders)
	on("GET /api/view/folder", a.handleFolder)
	on("POST /api/download/info", a.handleDownloadInfo)
	on("POST /api/download/archive", a.handleDownloadArchive)

	// --- The phone app's copy of the library -------------------------------
	on("POST /api/sync/stream", a.handleSyncStream)
	on("GET /api/sync/ack", a.handleSyncAcks)
	on("POST /api/sync/ack", a.handleSyncAck)
	on("DELETE /api/sync/ack", a.handleSyncUnack)

	// --- The locked folder -------------------------------------------------
	on("POST /api/auth/pin-code", a.handlePINSetup)
	on("PUT /api/auth/pin-code", a.handlePINChange)
	on("DELETE /api/auth/pin-code", a.handlePINRemove)
	on("POST /api/auth/session/unlock", a.handleSessionUnlock)
	on("POST /api/auth/session/lock", a.handleSessionLock)
	// Moving a picture in or out is an update of where it is seen, which is
	// the one thing about a picture that can be updated. Immich has asked for
	// it as a PUT and as a PATCH in turn.
	on("PATCH /api/assets", a.handleAssetsUpdate)
	on("PUT /api/assets", a.handleAssetsUpdate)
	on("PATCH /api/assets/{id}", a.handleAssetUpdate)
	on("PUT /api/assets/{id}", a.handleAssetUpdate)

	// --- Albums ------------------------------------------------------------
	on("GET /api/albums", a.handleAlbums)
	on("POST /api/albums", a.handleAlbumCreate)
	on("GET /api/albums/statistics", a.handleAlbumStats)
	on("PUT /api/albums/assets", a.handleAlbumsAdd)
	on("GET /api/albums/{id}", a.handleAlbum)
	on("PATCH /api/albums/{id}", a.handleAlbumUpdate)
	on("DELETE /api/albums/{id}", a.handleAlbumDelete)
	on("PUT /api/albums/{id}/assets", a.handleAlbumAdd)
	on("DELETE /api/albums/{id}/assets", a.handleAlbumRemove)

	// --- Asked, and the answer is "none" -----------------------------------
	//
	// Immich's page asks these as it draws, whether or not the feature is
	// turned on. An empty list is true and keeps the page drawing.
	none("GET /api/partners", list)
	none("GET /api/memories", list)
	none("GET /api/stacks", list)
	none("GET /api/notifications", list)
	none("GET /api/sessions", list)
	none("GET /api/shared-links", list)
	none("GET /api/tags", list)
	none("GET /api/faces", list)
	none("GET /api/activities", list)
	none("GET /api/duplicates", list)
	none("GET /api/libraries", list)
	none("GET /api/api-keys", list)
	none("GET /api/map/markers", list)
	none("GET /api/search/explore", list)
	none("GET /api/search/cities", list)
	none("GET /api/search/suggestions", list)
	none("GET /api/albums/{id}/map-markers", list)
	none("GET /api/albums/{id}/contributions", list)
	none("GET /api/assets/{id}/metadata", list)
	none("GET /api/assets/{id}/ocr", list)
	none("GET /api/asset-files", list)
	none("GET /api/passkeys", list)
	none("GET /api/cluster-groups/requests", list)
	none("GET /api/cluster-groups/{id}/requests", list)
	none("GET /api/search/person", list)
	none("GET /api/search/places", list)
	none("POST /api/search/large-assets", list)
	none("POST /api/search/random", list)
	none("POST /api/search/statistics", map[string]int{"total": 0})
	none("GET /api/memories/statistics", map[string]int{"total": 0})
	// There is no bin, so emptying it and restoring from it both move nothing.
	none("POST /api/trash/empty", map[string]int{"count": 0})
	none("POST /api/trash/restore", map[string]int{"count": 0})
	none("POST /api/trash/restore/assets", map[string]int{"count": 0})
	on("GET /api/cluster-groups/{id}/users", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, []userDTO{owner()}) })
	none("GET /api/people", map[string]any{"people": list, "total": 0, "hidden": 0, "hasNextPage": false})
	none("GET /api/activities/statistics", map[string]int{"comments": 0, "likes": 0})
	on("GET /api/assets/{id}/edits", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"assetId": r.PathValue("id"), "edits": list})
	})

	// --- Refused: changes there is nowhere to keep --------------------------
	on("PUT /api/assets/{id}/edits", unsupported("edits: a picture is stored as it is"))
	on("PATCH /api/users/me", unsupported("a profile: the vault has one owner and one password"))
	on("PATCH /api/users/me/preferences", unsupported("preferences for Immich's page"))
	on("POST /api/stacks", unsupported("stacks"))
	on("PUT /api/assets/metadata", unsupported("notes an app makes about a picture"))
	on("POST /api/partners", unsupported("partners: a vault has one owner"))
	on("POST /api/shared-links", unsupported("sharing links: a vault has one owner"))
	on("POST /api/tags", unsupported("tags"))
	on("PUT /api/tags", unsupported("tags"))
	on("POST /api/auth/change-password", unsupported("a password of Immich's: change the vault's password in SAND Vault"))

	a.mux.HandleFunc("/api/", a.notHere)
	a.mux.Handle("/", webHandler(a.Web))
}

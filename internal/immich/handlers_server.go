package immich

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

// versionDTO is APIVersion in parts, as Immich sends a version.
func versionDTO() map[string]any {
	parts := strings.SplitN(APIVersion, ".", 3)
	n := func(i int) int { v, _ := strconv.Atoi(parts[i]); return v }
	return map[string]any{"major": n(0), "minor": n(1), "patch": n(2), "prerelease": nil, "featureLevel": 0}
}

// handleVersion says which Immich this speaks as. A client compares it with
// the version it was built for.
func (a *api) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, versionDTO())
}

// handleFeatures turns off everything SAND Vault does not do, which is what
// takes those pages out of Immich's menus. trash is off because a delete here
// is a delete: the page then asks before it erases rather than promising a
// bin.
func (a *api) handleFeatures(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"passwordLogin": true,

		"configFile": false, "duplicateDetection": false, "email": false,
		"facialRecognition": false, "importFaces": false, "map": false,
		"oauth": false, "oauthAutoLaunch": false, "ocr": false,
		"realtimeTranscoding": false, "reverseGeocoding": false, "search": false,
		"sidecar": false, "smartSearch": false, "trash": false,
	})
}

func (a *api) handleConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		// Initialized and onboarded: there is no first administrator to make.
		"isInitialized": true, "isOnboarded": true,
		"loginPageMessage": loginMessage,
		"oauthButtonText":  "", "externalDomain": "",
		"mapDarkStyleUrl": "", "mapLightStyleUrl": "",
		"maintenanceMode": false, "publicUsers": false,
		"minFaces": 3, "trashDays": 0, "userDeleteDelay": 7,
	})
}

func (a *api) handleMediaTypes(w http.ResponseWriter, r *http.Request) {
	orEmpty := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	writeJSON(w, http.StatusOK, map[string][]string{
		"image": orEmpty(a.Images), "video": orEmpty(a.Videos), "sidecar": {},
	})
}

// handleAbout says what is answering. Immich's page has a place for a build
// that is not Immich's own, and this is one.
func (a *api) handleAbout(w http.ResponseWriter, r *http.Request) {
	const source = "https://github.com/chinmay28/SandHarbor"
	writeJSON(w, http.StatusOK, map[string]any{
		"version": "v" + APIVersion, "versionUrl": source,
		"licensed": true,
		"build":    a.Build, "repository": "chinmay28/SandHarbor", "repositoryUrl": source,
		"thirdPartySourceUrl": source, "thirdPartyDocumentationUrl": source + "/blob/main/docs/guide/immich.md",
		"thirdPartyBugFeatureUrl": source + "/issues", "thirdPartySupportUrl": source + "/issues",
	})
}

// handleStorage answers how full the disk is. A vault's storage is a set of
// cloud accounts with no single size, so what is given is what the library
// holds, as all of a disk exactly that large. Where uploads are held to a
// quota, the quota is the disk: its limit, what is taken of it, and the room
// left.
func (a *api) handleStorage(w http.ResponseWriter, r *http.Request) {
	stats, err := a.Library.Stats(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	if q := stats.Quota; q != nil && q.Limit > 0 {
		free := max(q.Limit-q.Used, 0)
		percent := math.Round(float64(q.Used)/float64(q.Limit)*10000) / 100
		writeJSON(w, http.StatusOK, map[string]any{
			"diskSize": humanBytes(q.Limit), "diskSizeRaw": q.Limit,
			"diskUse": humanBytes(q.Used), "diskUseRaw": q.Used,
			"diskAvailable": humanBytes(free), "diskAvailableRaw": free,
			"diskUsagePercentage": min(percent, 100),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"diskSize": humanBytes(stats.Bytes), "diskSizeRaw": stats.Bytes,
		"diskUse": humanBytes(stats.Bytes), "diskUseRaw": stats.Bytes,
		"diskAvailable": humanBytes(0), "diskAvailableRaw": 0,
		"diskUsagePercentage": 0.0,
	})
}

// humanBytes writes a size the way Immich does: binary units, one decimal.
func humanBytes(n int64) string {
	const units = "KMGTPE"
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(1024), 0
	for v := n / 1024; v >= 1024 && exp < len(units)-1; v /= 1024 {
		div *= 1024
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), units[exp])
}

func (a *api) handleMe(w http.ResponseWriter, r *http.Request) {
	stats, err := a.Library.Stats(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.me(stats.Bytes, stats.Quota))
}

// handlePreferences answers with Immich's defaults, less what there is
// nothing behind: memories, people, tags, ratings and sharing are off, so
// the page does not offer them.
func (a *api) handlePreferences(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, preferences())
}

// preferences is what handlePreferences answers, and what a phone is sent as
// the owner's preferences when it syncs. Folders are on: a vault is folders,
// and Immich's folder view is a way to see them.
func preferences() map[string]any {
	off := map[string]any{"enabled": false, "sidebarWeb": false}
	return map[string]any{
		"albums":             map[string]any{"defaultAssetOrder": "desc"},
		"folders":            map[string]any{"enabled": true, "sidebarWeb": true},
		"memories":           map[string]any{"enabled": false, "duration": 5, "sidebarWeb": false},
		"people":             map[string]any{"enabled": false, "sidebarWeb": false, "minimumFaces": 3, "updateStrategy": "everyone"},
		"sharedLinks":        off,
		"tags":               off,
		"ratings":            map[string]any{"enabled": false},
		"recentlyAdded":      map[string]any{"sidebarWeb": false},
		"cast":               map[string]any{"gCastEnabled": false},
		"download":           map[string]any{"archiveSize": int64(4) << 30, "includeEmbeddedVideos": false},
		"emailNotifications": map[string]any{"enabled": false, "albumInvite": false, "albumUpdate": false},
		"appriseNotifications": map[string]any{
			"enabled": false, "albumInvite": false, "albumUpdate": false,
			"urls": []string{}, "useServerConfig": false, "tag": "",
		},
		// Immich asks its users to buy a licence for Immich. This is not the
		// place to be asked.
		"purchase": map[string]any{"showSupportBadge": false, "hideBuyButtonUntil": "2100-01-01T00:00:00.000Z"},
	}
}

// handleLogin opens the library with its password. The email is not looked
// at: there is one owner.
func (a *api) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	token, err := a.Sessions.Login(req.Password)
	if err != nil {
		if errors.Is(err, ErrBadLogin) {
			fail(w, http.StatusUnauthorized, "Incorrect email or password")
			return
		}
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	setLoginCookies(w, token, a.secure(r))
	writeJSON(w, http.StatusCreated, map[string]any{
		"accessToken": token, "userId": OwnerID, "userEmail": ownerEmail, "name": a.me(0, nil).Name,
		"isAdmin": false, "isOnboarded": true, "shouldChangePassword": false, "profileImagePath": "",
	})
}

func (a *api) handleLogout(w http.ResponseWriter, r *http.Request) {
	if token := tokenOf(r); token != "" {
		a.Sessions.Logout(token)
	}
	clearLoginCookies(w, a.secure(r))
	writeJSON(w, http.StatusOK, map[string]any{"successful": true, "redirectUri": "/auth/login?autoLaunch=0"})
}

// loginMessage is shown on Immich's sign-in page, which asks for an email
// address a vault has no use for.
const loginMessage = "Sign in with the vault's password. Any email address will do."

// publicConfig is what Immich's page reads before anybody has signed in: how
// one signs in, and little else.
func publicConfig() map[string]any {
	off := map[string]any{"enabled": false}
	return map[string]any{
		"passwordLogin": map[string]any{"enabled": true},
		"passkey":       off,
		"oauth":         map[string]any{"enabled": false, "autoLaunch": false, "buttonText": ""},
		"map":           map[string]any{"enabled": false, "darkStyle": "", "lightStyle": ""},
		"ffmpeg":        map[string]any{"realtime": off},
		"server":        map[string]any{"loginPageMessage": loginMessage},
	}
}

func (a *api) handlePublicConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, publicConfig())
}

// handleUserConfig is the same for somebody signed in, with the rest of what
// Immich can do — every part of it SAND Vault does not do turned off, which
// is what takes it out of the page.
func (a *api) handleUserConfig(w http.ResponseWriter, r *http.Request) {
	off := map[string]any{"enabled": false}
	config := publicConfig()
	config["ffmpeg"] = map[string]any{"realtime": map[string]any{
		"enabled": false, "resolutions": []int{}, "videoCodecs": []string{},
	}}
	config["image"] = map[string]any{
		"thumbnail": map[string]any{"size": 256},
		"preview":   map[string]any{"size": 1600},
		"fullsize":  off,
	}
	config["machineLearning"] = map[string]any{
		"enabled": false, "clip": off, "duplicateDetection": off, "ocr": off,
		"facialRecognition": map[string]any{"enabled": false, "minFaces": 3},
	}
	config["notifications"] = map[string]any{"apprise": off, "smtp": off}
	config["reverseGeocoding"] = off
	config["server"] = map[string]any{"externalDomain": "", "loginPageMessage": loginMessage, "publicUsers": false}
	// No bin: a delete is a delete, and the page asks before it erases.
	config["trash"] = map[string]any{"enabled": false, "days": 0}
	config["user"] = map[string]any{"deleteDelay": 7}
	writeJSON(w, http.StatusOK, config)
}

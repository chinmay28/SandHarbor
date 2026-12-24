package gallery

import "strings"

// PreviewEdge is the longest side of a larger preview, in pixels: sharp on a
// phone held either way and across most of a desktop window.
const PreviewEdge = 1600

// previewsDir is the folder inside MetaDir the previews are kept in.
const previewsDir = "previews"

// A preview is the gallery's own second picture of a file, kept only when its
// settings ask for one. The vault's thumbnails are packed a folder at a time
// and sized for a list; these are too large for that, so each is an ordinary
// small file in the vault, in the gallery's folder, named for the file it is
// a picture of. Nothing else knows about them, and any of them can be deleted
// and made again.

// PreviewsDir is the folder a gallery whose home folder is home keeps its
// previews under.
func PreviewsDir(home string) string {
	return joinDir(joinDir(cleanDir(home), MetaDir), previewsDir)
}

// PreviewPath is where the preview of the file with this ID is kept: fanned
// out by the ID's first two characters, so no one folder holds them all.
func PreviewPath(home, fileID string) (dir, name string) {
	fan := "00"
	if len(fileID) >= 2 {
		fan = strings.ToLower(fileID[:2])
	}
	return joinDir(PreviewsDir(home), fan), fileID + ".jpg"
}

// PreviewOf is the ID of the file a preview named name is a picture of.
func PreviewOf(name string) (string, bool) {
	id, ok := strings.CutSuffix(name, ".jpg")
	return id, ok && id != ""
}

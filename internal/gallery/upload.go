package gallery

import (
	"fmt"
	"time"
)

// UploadDir is where a new picture is filed: a folder for its year and one
// inside it for its month, under root. The date is read in zone, the time
// zone of whoever took the picture; nil is UTC.
//
//	UploadDir("/Photos/Phone", 24 Dec 2026) = "/Photos/Phone/2026/December"
//
// The month is its English name, which is what SAND Vault's "file by date"
// writes (vault.DateSort): one vault, one way of naming a month's folder,
// whichever app put the picture there. It was a number once, and a year that
// held both "12" and "December" is what that came to.
func UploadDir(root string, taken time.Time, zone *time.Location) string {
	return joinDir(root, UploadRel(taken, zone))
}

// UploadRel is the same folder relative to the root: "2026/December".
func UploadRel(taken time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.UTC
	}
	at := taken.In(zone)
	return fmt.Sprintf("%04d/%s", at.Year(), at.Month())
}

func joinDir(dir, rel string) string {
	if dir == "/" || dir == "" {
		return "/" + rel
	}
	return dir + "/" + rel
}

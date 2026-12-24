package gallery

import (
	"fmt"
	"time"
)

// UploadDir is where a new picture is filed: a folder for its year and one
// inside it for its month, under root. The date is read in zone, the time
// zone of whoever took the picture; nil is UTC.
//
//	UploadDir("/Photos/Phone", 24 Dec 2026) = "/Photos/Phone/2026/12"
func UploadDir(root string, taken time.Time, zone *time.Location) string {
	return joinDir(root, UploadRel(taken, zone))
}

// UploadRel is the same folder relative to the root: "2026/12".
func UploadRel(taken time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.UTC
	}
	at := taken.In(zone)
	return fmt.Sprintf("%04d/%02d", at.Year(), int(at.Month()))
}

func joinDir(dir, rel string) string {
	if dir == "/" || dir == "" {
		return "/" + rel
	}
	return dir + "/" + rel
}

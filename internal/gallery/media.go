package gallery

import (
	"path"
	"sort"
	"strings"
)

// Kind is what a stored file is to a gallery.
type Kind int

const (
	NotMedia Kind = iota
	Picture
	Video
)

var pictureExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
	".heic": true, ".heif": true, ".avif": true, ".bmp": true, ".tif": true,
	".tiff": true, ".dng": true,
}

var videoExts = map[string]bool{
	".mp4": true, ".mov": true, ".m4v": true, ".webm": true, ".mkv": true,
	".avi": true, ".3gp": true, ".mts": true,
}

// KindOf says whether a file is a picture, a video or neither. The name
// decides where it can, because a phone's HEIC often arrives with no type at
// all; the MIME type decides for a name that says nothing.
func KindOf(name, mime string) Kind {
	ext := strings.ToLower(path.Ext(name))
	switch {
	case pictureExts[ext]:
		return Picture
	case videoExts[ext]:
		return Video
	case ext != "":
		// A known extension that is neither: a .txt served as image/* is not
		// one to trust the type of.
		if strings.HasPrefix(mime, "image/") && ext != ".svg" {
			return Picture
		}
		if strings.HasPrefix(mime, "video/") {
			return Video
		}
		return NotMedia
	case strings.HasPrefix(mime, "image/"):
		return Picture
	case strings.HasPrefix(mime, "video/"):
		return Video
	}
	return NotMedia
}

// Extensions lists the file extensions that make a file a picture and those
// that make it a video, each with its dot, in order. It is what an app is
// told it may offer to upload.
func Extensions() (pictures, videos []string) {
	for ext := range pictureExts {
		pictures = append(pictures, ext)
	}
	for ext := range videoExts {
		videos = append(videos, ext)
	}
	sort.Strings(pictures)
	sort.Strings(videos)
	return pictures, videos
}

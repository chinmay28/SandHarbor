package gallery

import (
	"sort"
	"testing"
)

func TestExtensionsAreTheOnesKindOfKnows(t *testing.T) {
	pictures, videos := Extensions()
	if len(pictures) == 0 || len(videos) == 0 {
		t.Fatalf("Extensions = %v, %v", pictures, videos)
	}
	if !sort.StringsAreSorted(pictures) || !sort.StringsAreSorted(videos) {
		t.Errorf("not in order: %v %v", pictures, videos)
	}
	for _, ext := range pictures {
		if got := KindOf("IMG_1"+ext, ""); got != Picture {
			t.Errorf("KindOf(IMG_1%s) = %v, want a picture", ext, got)
		}
	}
	for _, ext := range videos {
		if got := KindOf("MOV_1"+ext, ""); got != Video {
			t.Errorf("KindOf(MOV_1%s) = %v, want a video", ext, got)
		}
	}
}

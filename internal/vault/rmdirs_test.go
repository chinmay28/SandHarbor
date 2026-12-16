package vault

import (
	"context"
	"strings"
	"testing"
)

func removeEmpty(t *testing.T, v *Vault, dirs ...string) *FolderRemoval {
	t.Helper()

	out, err := v.RemoveEmptyFolders(context.Background(), MainScope, dirs)
	if err != nil {
		t.Fatalf("RemoveEmptyFolders: %v", err)
	}
	return out
}

func mkdirs(t *testing.T, v *Vault, dirs ...string) {
	t.Helper()

	if err := v.Mkdirs(MainScope, dirs); err != nil {
		t.Fatalf("Mkdirs: %v", err)
	}
}

// The whole of it: a tree of empty folders, children before parents, gone.
func TestRemoveEmptyFoldersTakesATreeDeepestFirst(t *testing.T) {
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/phone/2013/June", "/phone/2013/July", "/keep")

	out := removeEmpty(t, v, "/phone/2013/July", "/phone/2013/June", "/phone/2013", "/phone")

	if len(out.Removed) != 4 || len(out.Kept) != 0 {
		t.Fatalf("removed %v and kept %v, want all four gone", out.Removed, out.Kept)
	}
	for _, gone := range []string{"/phone", "/phone/2013", "/phone/2013/June", "/phone/2013/July"} {
		if folderThere(t, v, gone) {
			t.Errorf("%s is still there", gone)
		}
	}
	if !folderThere(t, v, "/keep") {
		t.Error("a folder nobody named went with the ones that were")
	}
}

// It cannot take a file with it: a folder holding one stays, and so does
// everything above it, each named — and the empty ones beside it still go.
func TestRemoveEmptyFoldersKeepsWhatHoldsSomething(t *testing.T) {
	v, _ := newTestVault(t, 3)
	e := fileDated(t, v, "/phone/2013/June", "one.jpg", at("2013-06-02T09:00:00Z"))
	mkdirs(t, v, "/phone/2013/July")

	out := removeEmpty(t, v, "/phone/2013/July", "/phone/2013/June", "/phone/2013", "/phone")

	if len(out.Removed) != 1 || out.Removed[0] != "/phone/2013/July" {
		t.Errorf("removed %v, want only the empty folder", out.Removed)
	}
	if len(out.Kept) != 3 {
		t.Fatalf("kept %q, want the folder holding the file and both above it", out.Kept)
	}
	for i, dir := range []string{"/phone/2013/June", "/phone/2013", "/phone"} {
		if !strings.HasPrefix(out.Kept[i], dir+" ") {
			t.Errorf("kept[%d] = %q, want it to name %s", i, out.Kept[i], dir)
		}
	}
	if got := v.manifest.ByID(e.ID); got == nil || got.Path() != "/phone/2013/June/one.jpg" {
		t.Errorf("the file is at %v, want it untouched", got)
	}
}

// The order given is the order taken: a parent asked for before its child
// still holds that child when its turn comes.
func TestRemoveEmptyFoldersTakesThemInTheOrderGiven(t *testing.T) {
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/a/b")

	out := removeEmpty(t, v, "/a", "/a/b")

	if len(out.Removed) != 1 || out.Removed[0] != "/a/b" {
		t.Errorf("removed %v, want only the child", out.Removed)
	}
	if len(out.Kept) != 1 || !strings.HasPrefix(out.Kept[0], "/a ") {
		t.Errorf("kept %q, want the parent, which held its child when asked", out.Kept)
	}
	if !folderThere(t, v, "/a") {
		t.Error("/a went although it was not empty when its turn came")
	}
}

// A folder that is not there is already what was asked for, and the root is
// never anybody's to remove.
func TestRemoveEmptyFoldersIgnoresWhatIsNotThereAndRefusesTheRoot(t *testing.T) {
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/a")

	out := removeEmpty(t, v, "/nowhere", "/", "/a", "/a")

	if len(out.Removed) != 1 || out.Removed[0] != "/a" {
		t.Errorf("removed %v, want /a once", out.Removed)
	}
	if len(out.Kept) != 1 || !strings.Contains(out.Kept[0], "root") {
		t.Errorf("kept %q, want only the root refused", out.Kept)
	}
}

// The write landed, and it says the folders were removed rather than only
// leaving them out — which is what stops another machine's copy of the index
// from bringing them back.
func TestRemoveEmptyFoldersSurvivesTheVaultBeingReopened(t *testing.T) {
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/a/b", "/keep")
	removeEmpty(t, v, "/a/b", "/a")

	again := reopen(t, v)
	if again.manifest.FolderExists("/a") || again.manifest.FolderExists("/a/b") {
		t.Errorf("after reopening the folders are back: %v", again.manifest.Folders)
	}
	if !again.manifest.FolderExists("/keep") {
		t.Error("after reopening /keep is gone")
	}
	for _, dir := range []string{"/a", "/a/b"} {
		if again.manifest.FolderTombstones[dir].IsZero() {
			t.Errorf("%s was dropped without a record that it was removed", dir)
		}
	}
}

func TestRemoveEmptyFoldersOnALockedVaultRemovesNothing(t *testing.T) {
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/a")
	v.Lock()

	if _, err := v.RemoveEmptyFolders(context.Background(), MainScope, []string{"/a"}); err == nil {
		t.Error("RemoveEmptyFolders on a locked vault did not fail")
	}
}

func TestRemoveEmptyFoldersWithNothingToDoDoesNothing(t *testing.T) {
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/a")
	before := v.manifest.UpdatedAt

	out := removeEmpty(t, v)
	if len(out.Removed) != 0 || len(out.Kept) != 0 {
		t.Errorf("nothing asked for came to %+v", out)
	}
	removeEmpty(t, v, "/nowhere")
	if !v.manifest.UpdatedAt.Equal(before) {
		t.Error("the index was written for a removal that removed nothing")
	}
}

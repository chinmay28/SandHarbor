package vault

import (
	"context"
	"fmt"
	"maps"
	"path"
)

// Removing a set of empty folders in one write.
//
// Rmdir in a loop is the trap Mkdirs and MoveMany were written to get out of
// (see movemany.go), at the far end of the same plan: filing a decade of
// photographs out of the folders a phone made leaves a few hundred of them
// holding nothing, and a few hundred calls to Rmdir is the whole index
// re-sealed a few hundred times to take away folders with nothing in them. On
// a vault of a hundred thousand files that is longer than the moves took.
//
// This is not Rmdir for many folders. It cannot erase anything: it has no
// recursive form, it never contacts an account to take a file away, and a
// folder that holds a file or a folder is left exactly as it was and named.

// FolderRemoval is what RemoveEmptyFolders came to.
type FolderRemoval struct {
	// Removed is the folders that were there and are gone.
	Removed []string `json:"removed"`

	// Kept is one line per folder that was not removed because it could not
	// be: it still holds something, or it is the root. Each names the folder.
	Kept []string `json:"kept"`
}

// RemoveEmptyFolders removes each of dirs that holds nothing at all, in one
// index write.
//
// The folders are taken in the order given, each against the tree as the ones
// before it left it — so children before parents removes a whole tree of empty
// folders, and parents before children leaves every parent standing. A folder
// that still holds a file or a folder is reported in Kept and is not an
// error; one that is not there is already what was asked for, and is in
// neither list.
//
// What fails the call is a fault of the vault as a whole — locked, or an
// index that could not be written — and then no folder has gone.
func (v *Vault) RemoveEmptyFolders(ctx context.Context, scope Scope, dirs []string) (*FolderRemoval, error) {
	out := &FolderRemoval{Removed: []string{}, Kept: []string{}}
	if len(dirs) == 0 {
		return out, nil
	}

	v.mu.Lock()
	m, err := v.manifestForLocked(scope)
	if err != nil {
		v.mu.Unlock()
		return nil, err
	}

	// Which folders hold a file at any depth, and how many recorded folders
	// sit below each one — worked out once and kept true as folders go, where
	// asking the manifest per folder walks every file in the vault each time.
	holdsFile := map[string]bool{}
	for _, e := range m.Entries {
		for d := CleanDir(e.Dir); !holdsFile[d]; d = CleanDir(path.Dir(d)) {
			holdsFile[d] = true
			if d == "/" {
				break
			}
		}
	}
	recorded := make(map[string]bool, len(m.Folders))
	foldersBelow := map[string]int{}
	count := func(dir string, by int) {
		for d := dir; d != "/"; {
			d = CleanDir(path.Dir(d))
			foldersBelow[d] += by
		}
	}
	for _, f := range m.Folders {
		if !recorded[f] {
			recorded[f] = true
			count(f, +1)
		}
	}

	// The manifest as it was, taken at the first removal, so a write that
	// fails leaves it as it was found rather than with folders gone from
	// memory and still on disk.
	var restore func()
	snapshot := func() {
		folders := append([]string(nil), m.Folders...)
		tombstones := maps.Clone(m.FolderTombstones)
		movies := maps.Clone(m.MovieFolders)
		automations := maps.Clone(m.Automations)
		art := maps.Clone(m.FolderArt)
		replicated := maps.Clone(m.ReplicatedFolders)
		restricted := maps.Clone(m.RestrictedFolders)
		policies := maps.Clone(m.FolderPolicies)
		restore = func() {
			m.Folders, m.FolderTombstones = folders, tombstones
			m.MovieFolders, m.Automations = movies, automations
			m.FolderArt, m.ReplicatedFolders = art, replicated
			m.RestrictedFolders = restricted
			m.FolderPolicies = policies
		}
	}

	for _, dir := range dirs {
		dir = CleanDir(dir)
		if dir == "/" {
			out.Kept = append(out.Kept, "cannot remove the root folder")
			continue
		}
		if holdsFile[dir] || foldersBelow[dir] > 0 {
			out.Kept = append(out.Kept, fmt.Sprintf("%s is not empty", dir))
			continue
		}
		if !recorded[dir] {
			// Not there: nothing recorded it and nothing sits in it.
			continue
		}

		if restore == nil {
			snapshot()
		}
		// Everything Rmdir drops with a folder, for the same reasons: its
		// record, and whatever it had been told to do or to wear.
		m.removeFolders(dir)
		m.dropMovieFolders(dir)
		m.dropAutomations(dir)
		m.dropFolderArt(dir)
		m.dropReplicatedFolders(dir)
		m.dropFolderPolicies(dir)
		m.dropRestrictedFolders(dir)

		recorded[dir] = false
		count(dir, -1)
		out.Removed = append(out.Removed, dir)
	}

	if len(out.Removed) > 0 {
		if err = v.persistLocked(); err != nil {
			restore()
		}
	}
	v.mu.Unlock()

	if err != nil {
		return nil, fmt.Errorf("could not record the folders as removed: %w", err)
	}

	// A folder with no files has no pictures to keep, but may still have a
	// pack recorded from when it did. After the write, and on a context that
	// may already be done: it is tidying after folders that are gone.
	tidy := context.WithoutCancel(ctx)
	for _, dir := range out.Removed {
		v.dropThumbFolders(tidy, scope, dir)
	}
	return out, nil
}

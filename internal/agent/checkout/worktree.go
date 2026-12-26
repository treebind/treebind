/*
Copyright The Treebind Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package checkout

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/treebind/treebind/internal/agent/config"
	"github.com/treebind/treebind/internal/agent/place"
	"github.com/treebind/treebind/internal/agent/statefile"
)

// markerName is the file in the state directory that says the agent began to put the
// files of a first checkout into a directory it found empty.
const markerName = "cloning"

// marker is what the marker says.
type marker struct {
	// commit is the one that the files are of.
	commit string
	// parts says that a release made it that had Git write the files, up to v0.1.0-beta.2, so that a kill can have left the start of one
	// (place.Options.Parts).
	parts bool
	// kept says that the directory had files of its own when the checkout began, which are to stay (Options.KeepExisting).
	kept bool
}

// keptFiles follows the commit when the directory had files of its own. The releases before put the files of the branch over what is there
// when the marker is a commit alone, and take anything else for no marker.
const keptFiles = " kept"

// wholeFiles is what a marker ends in when no file of its checkout is ever there in part. Releases end it in one line end. They read
// the commit without either, so that one that comes after this agent finishes the checkout too.
const wholeFiles = "\n\n"

// commitID is what a marker holds: the id of a commit, SHA-1 or SHA-256.
var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// hasRepository reports whether the Git directory holds a repository.
func (c *checkout) hasRepository() bool {
	_, err := os.Lstat(filepath.Join(c.Layout.GitDir, "HEAD"))
	return err == nil
}

// workTreeEmpty reports whether the synced directory has nothing in it, not counting the
// state directory when that is inside it and what a kill has left of the agent's own.
func (c *checkout) workTreeEmpty() (bool, error) {
	entries, err := os.ReadDir(c.Layout.WorkTree)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if c.Layout.GitDirInWorkTree && entry.Name() == config.StateDirName || place.IsAside(entry.Name()) {
			continue
		}
		return false, nil
	}
	return true, nil
}

// clearGitDir removes the marker and what is in the Git directory, and keeps the
// directory, which was made private and is the agent's own. The marker is the first to
// go, because it says nothing without the commit that it names.
func (c *checkout) clearGitDir() error {
	if err := c.removeMarker(); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.Layout.GitDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := root.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	c.removePathMarker()
	return nil
}

// writeMarker records the commit whose files the first checkout is putting in the directory.
func (c *checkout) writeMarker(begun marker) error {
	if err := c.noteSynced(); err != nil {
		return err
	}
	said := begun.commit
	if begun.kept {
		said += keptFiles
	}
	return statefile.Write(c.Layout.StateDir, markerName, []byte(said+wholeFiles))
}

// readMarker returns what the marker says, and whether there is a usable one.
func (c *checkout) readMarker() (marker, bool) {
	root, err := os.OpenRoot(c.Layout.StateDir)
	if err != nil {
		return marker{}, false
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(markerName)
	if err != nil {
		return marker{}, false
	}
	commit, kept := strings.CutSuffix(strings.TrimSpace(string(data)), keptFiles)
	return marker{commit: commit, parts: !strings.HasSuffix(string(data), wholeFiles), kept: kept}, commitID.MatchString(commit)
}

// removeMarker removes the marker. One that is not there is as good as removed.
func (c *checkout) removeMarker() error {
	root, err := os.OpenRoot(c.Layout.StateDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(markerName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

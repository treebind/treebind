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
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"github.com/treebind/treebind/internal/agent/config"
	"github.com/treebind/treebind/internal/agent/place"
	"github.com/treebind/treebind/internal/agent/statefile"
)

// syncedName is the file in the state directory that says that the files of a branch were put into the directory, or found in it. They
// are not the application's, so Options.KeepExisting is not for a directory that has it (docs/adr/0112).
const syncedName = "synced"

// syncedText is for the person who finds the file.
const syncedText = "The files beside .treebind were synced with a branch. Without this file, sync.existingFiles commits them to another one.\n"

// noteSynced notes that the files of a branch are in the directory, or are about to be.
func (c *checkout) noteSynced() error {
	if _, there, err := statefile.Read(c.Layout.StateDir, syncedName); err != nil || there {
		return err
	}
	return statefile.Write(c.Layout.StateDir, syncedName, []byte(syncedText))
}

// syncedBefore says whether the directory was synced before. What cannot be read is as good as a yes.
func (c *checkout) syncedBefore() bool {
	_, there, err := statefile.Read(c.Layout.StateDir, syncedName)
	return there || err != nil
}

// difference is what a directory has otherwise than a commit: how many files, and the first of them. All the names of a large one are more
// than the agent holds.
type difference struct {
	count int
	named []string
}

// maxNamed is how many files a message names.
const maxNamed = 3

func (d *difference) add(name string) {
	if d.count++; len(d.named) < maxNamed {
		d.named = append(d.named, name)
	}
}

func (d difference) String() string {
	return fmt.Sprintf("%d file(s) differ, for example %s", d.count, strings.Join(d.named, ", "))
}

// describeFiles is the difference in these files, for a message.
func describeFiles(files []string) string {
	var d difference
	for _, name := range files {
		d.add(name)
	}
	return d.String()
}

// compare makes the index that of the commit, and gives what the directory has otherwise (differing).
func (c *checkout) compare(ctx context.Context, commit string) (all, own difference, err error) {
	if _, err := c.git.RunTimeout(ctx, c.FetchTimeout, "read-tree", commit); err != nil {
		return all, own, fail(ReasonCheckoutFailed, "the files in %s cannot be compared: %v", c.Layout.WorkTree, err)
	}
	return c.differing(ctx)
}

// differing gives the files that the directory has otherwise than the index: the ones that are modified, missing or extra, and among them
// its own, which are not missing. An empty directory is not a file, and holds no data. The files are compared as they are, with no filter
// and no conversion (docs/adr/0013).
func (c *checkout) differing(ctx context.Context) (all, own difference, err error) {
	// --modified reports the files that are deleted too.
	args := []string{"ls-files", "-z", "--modified", "--others", "--exclude=" + place.Aside}
	if c.Layout.GitDirInWorkTree {
		// The agent's own files are not the application's data.
		args = append(args, "--exclude=/"+config.StateDirName+"/")
	}
	lstat, done := c.Layout.LstatWorkTree()
	defer done()
	err = c.git.EachTimeout(ctx, c.FetchTimeout, func(name string) error {
		all.add(name)
		if _, err := lstat(name); err == nil {
			own.add(name)
		}
		return nil
	}, args...)
	if err != nil {
		return all, own, fail(ReasonCheckoutFailed, "the files in %s cannot be compared: %v", c.Layout.WorkTree, err)
	}
	return all, own, nil
}

// notEmpty is the refusal of a directory that has files of its own.
func (c *checkout) notEmpty(own difference, what string) *Error {
	return fail(ReasonDirectoryNotEmpty, "%s is not empty and does not match the branch %s: %s. %s", c.Layout.WorkTree, c.branch, own, what)
}

const refused = "Treebind does not write over data it did not put there. Empty the directory, or make it hold exactly the files of the branch"

// mayKeep is the refusal of a directory whose files are not to stay beside the ones of the branch and to be committed, or nil. It is asked
// before anything is written, with the index of the commit. all is what the directory has otherwise.
func (c *checkout) mayKeep(ctx context.Context, commit string, all difference) *Error {
	if !c.KeepExisting {
		return c.notEmpty(all, refused)
	}
	if c.syncedBefore() {
		return c.notEmpty(all, fmt.Sprintf("sync.existingFiles commits the files of a claim that was never synced, and this one was: they can be "+
			"those of another branch or repository. Empty the directory, or remove the file %s to have them committed all the same",
			filepath.Join(c.Layout.StateDir, syncedName)))
	}
	hidden, err := c.hidden(ctx)
	if err != nil {
		return fail(ReasonCheckoutFailed, "the files in %s cannot be compared: %v", c.Layout.WorkTree, err)
	}
	if hidden.count > 0 {
		return c.notEmpty(hidden, "A .gitignore of one side hides from Git what the other side would have committed, and it can be a secret. Make "+
			"the .gitignore files and the files that they hide the same on both sides")
	}
	return c.placed(c.files(marker{commit: commit}).Check(ctx, "", commit))
}

// hidden gives the files that a .gitignore hides on one side only, so that the next commit could publish what is not to leave the volume:
// a file that the branch has, and that the rules of the directory hide with other content, and the rules themselves where both sides have
// some and they differ. Rules that only the branch has are written before anything is committed.
func (c *checkout) hidden(ctx context.Context) (hidden difference, err error) {
	const rules = ".gitignore"
	lstat, done := c.Layout.LstatWorkTree()
	defer done()
	add := func(name string) {
		if _, err := lstat(name); err == nil {
			hidden.add(name)
		}
	}
	err = c.git.EachTimeout(ctx, c.FetchTimeout, func(name string) error {
		if path.Base(name) == rules {
			add(name)
		}
		return nil
	}, "ls-files", "-z", "--modified")
	if err != nil {
		return hidden, err
	}
	err = c.git.EachTimeout(ctx, c.FetchTimeout, func(record string) error {
		// Each file is listed as the index has it, with an H, and once more with a C when the directory has it otherwise.
		if name, changed := strings.CutPrefix(record, "C "); changed {
			add(name)
		}
		return nil
	}, "ls-files", "-z", "-t", "--cached", "--modified", "--ignored", "--exclude-per-directory="+rules)
	return hidden, err
}

// files puts the files of a first checkout in place. With KeepExisting it goes on without a file, or a link, that the directory has in the
// place of one, and not where the commit has a directory, or the directory something else.
func (c *checkout) files(begun marker) *place.Files {
	options := place.Options{
		Layout: c.Layout, Git: c.git, Timeout: c.FetchTimeout, IgnoreMode: c.Git.IgnoreFileMode, FoldsCase: c.FoldsCase, Parts: begun.parts,
	}
	if c.KeepExisting {
		options.Leave = func(name string, _ bool) bool {
			lstat, done := c.Layout.LstatWorkTree()
			defer done()
			info, err := lstat(name)
			return err == nil && (info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0)
		}
	}
	return place.New(options)
}

// placed is the error of the checkout for one of the files that it puts in place, or nil for none.
func (c *checkout) placed(err error) *Error {
	if inTheWay, ok := errors.AsType[*place.InTheWay](err); ok {
		return fail(ReasonDirectoryNotEmpty,
			"%s does not match the branch %s: %s. Treebind does not write over data it did not put there. Move the files out of the "+
				"directory, or make them as the branch has them, and the next try goes on",
			c.Layout.WorkTree, c.branch, describeFiles(inTheWay.Paths))
	}
	if err != nil {
		return fail(ReasonCheckoutFailed, "the files cannot be written to %s: %v", c.Layout.WorkTree, err)
	}
	return nil
}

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
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/treebind/treebind/internal/agent/diskspace"
	"github.com/treebind/treebind/internal/agent/git"
	"github.com/treebind/treebind/internal/agent/layout"
	"github.com/treebind/treebind/internal/agent/place"
)

// Writes is what bringing the files of the work tree to the commit to writes, at most: the most room, and the most files more, that it
// needs at any moment. from is the commit that the files are of, or empty for all the files of to. The files that an update removes go
// first and give their room to the others, so a rename needs none. The others come in groups, in the order of their paths, and a group is
// written beside the files that it replaces before it takes their places (docs/adr/0105): it needs the room of all of its files, and
// gives that of the ones before to the group after it.
//
// It counts on the side of too little (docs/adr/0051): a file by its size, which it takes at least on a file system that does not
// compress, and a file that is removed by the blocks that it takes, at least the whole blocks of its size, but for one that has
// another name, which keeps them. A step that it lets through and that does not fit is refused by the volume, which the step says,
// and a step that it refused would never be tried. It only reads. A listing that fails, as one too large for the Runner does,
// counts as nothing, and the reserve is then all that the step asks for: what could not be counted is the second value, in words
// for the step to say, and is empty when all was.
func Writes(ctx context.Context, runner *git.Runner, l layout.Layout, from, to string) (diskspace.Need, string) {
	// now is what the files take more than before the step, and group what the files take that wait to be put in place, with what the ones
	// give back that they replace.
	var now, most, group, freed diskspace.Need
	var paths []string
	lstat, done := l.LstatWorkTree()
	defer done()
	if from != "" {
		fields, err := runner.List(ctx, "diff-tree", "-r", "-z", "--no-renames", "--name-status", from, to)
		if err != nil {
			return diskspace.Need{}, uncounted(err)
		}
		for i := 0; i+1 < len(fields); i += 2 {
			status, name := fields[i], fields[i+1]
			if status != "D" {
				paths = append(paths, name)
				continue
			}
			if there := given(lstat, name); there.is {
				now.Bytes, now.Files = now.Bytes-there.bytes, now.Files-there.inodes
			}
		}
		if len(paths) == 0 {
			return diskspace.Need{}, ""
		}
	}
	entries, err := listTree(ctx, runner, to, paths)
	if err != nil {
		return diskspace.Need{}, uncounted(err)
	}
	slices.SortFunc(entries, func(a, b treeEntry) int { return strings.Compare(a.path, b.path) })
	for _, entry := range entries {
		there := given(lstat, entry.path)
		if from == "" && there.is && there.size == entry.size {
			// A first checkout that is finished has put it in place already, and does not write it again.
			continue
		}
		if entry.mode != modeLink {
			// A link that is short is kept in its inode, and a longer one is counted as nothing too, which is the side of too little.
			group.Bytes += entry.size
		}
		group.Files++
		freed.Bytes, freed.Files = freed.Bytes+there.bytes, freed.Files+there.inodes
		most.Bytes, most.Files = max(most.Bytes, now.Bytes+group.Bytes), max(most.Files, now.Files+group.Files)
		if group.Files == place.GroupFiles || group.Bytes >= place.GroupBytes {
			now.Bytes, now.Files = now.Bytes+group.Bytes-freed.Bytes, now.Files+group.Files-freed.Files
			group, freed = diskspace.Need{}, diskspace.Need{}
		}
	}
	return most, ""
}

// uncounted says that the room of the files was not counted, for the message of the step.
func uncounted(err error) string {
	return "the room of the files could not be counted, and only the reserve was asked for: " + err.Error()
}

// treeEntry is a file of a tree, with its size.
type treeEntry struct {
	mode, path string
	size       int64
}

// listTree lists the files of the tree with their sizes: all of them, or the ones at the paths, which are asked for in batches so
// that a command line stays well under what a system lets it hold. A submodule has no size, and nothing is written for it.
func listTree(ctx context.Context, runner *git.Runner, tree string, paths []string) ([]treeEntry, error) {
	var entries []treeEntry
	for _, batch := range batches(paths) {
		args := append([]string{"ls-tree", "-r", "-z", "-l", "--full-tree", tree}, batch...)
		lines, err := runner.List(ctx, args...)
		if err != nil {
			return nil, err
		}
		for _, line := range lines {
			// <mode> <type> <id> <size>, a tab and the path.
			about, name, found := strings.Cut(line, "\t")
			fields := strings.Fields(about)
			if !found || len(fields) != 4 {
				continue
			}
			if size, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
				entries = append(entries, treeEntry{mode: fields[0], path: name, size: size})
			}
		}
	}
	return entries, nil
}

// maxBatch is the most bytes of paths that one command is given.
const maxBatch = 64 << 10

// batches splits the paths for commands that each name a part of them after "--", and is one batch with no path for none.
func batches(paths []string) [][]string {
	if len(paths) == 0 {
		return [][]string{nil}
	}
	var all [][]string
	batch, size := []string{"--"}, 0
	for _, name := range paths {
		if size+len(name)+11 > maxBatch && len(batch) > 1 {
			all, batch, size = append(all, batch), []string{"--"}, 0
		}
		// Literal, so that a path that begins with a colon is not read as the magic of a pathspec.
		batch, size = append(batch, ":(literal)"+name), size+len(name)+11
	}
	return append(all, batch)
}

// modeLink is the mode of a symbolic link in a tree.
const modeLink = "120000"

// replaced is what the work tree has at the path of a file of a commit.
type replaced struct {
	// is says that something is there that is not a directory: a directory that a file replaces is removed with the files below it, which
	// the update removes too.
	is   bool
	size int64
	// bytes and inodes are what its removal gives back, which is nothing for a file that has another name.
	bytes, inodes int64
}

// given is what the work tree has at the path. A path that cannot be looked at, as one behind a link out of the directory, has nothing
// there that gives anything back.
func given(lstat func(name string) (fs.FileInfo, error), name string) replaced {
	info, err := lstat(name)
	if err != nil || info.IsDir() {
		return replaced{}
	}
	there := replaced{is: true, size: info.Size()}
	if bytes, sole := diskspace.Freed(info); sole {
		there.bytes, there.inodes = bytes, 1
	}
	return there
}

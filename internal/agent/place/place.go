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

// Package place puts the files of one commit in the synced directory in the place of those of another (docs/adr/0105).
//
// Each file is written beside the one that it replaces and put in its place when it is whole, so an application reads the old file or
// the new one and never a part of it, and an agent that is killed leaves only whole files. What is at the place of a file is looked at
// right before: a file that the application has changed, made or removed is not written over.
package place

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/treebind/treebind/internal/agent/git"
	"github.com/treebind/treebind/internal/agent/layout"
)

// Options say where the files are put, and how.
type Options struct {
	// Layout has the synced directory.
	Layout layout.Layout
	// Git reads the commits.
	Git *git.Runner
	// Timeout is how long each file of an update may take, and a command that is about all of them.
	Timeout time.Duration
	// IgnoreMode says that the volume does not keep which files are executable.
	IgnoreMode bool
	// FoldsCase says that the volume takes two names that differ in their case for one.
	FoldsCase bool
	// Parts says that Git may have written the files of the commit that an update goes to, as it did in releases up to v0.1.0-beta.2,
	// and was cut off. The start of one is then a file that was being written, and a file that is gone was taken away to be written
	// again.
	Parts bool
	// Leave says of a file that is in the way whether a Put goes on without it. The file stays as the application has it. inGit says that the
	// commit before has the file, and is false for one that comes.
	Leave func(path string, inGit bool) bool
}

// Files puts files in one synced directory. It is not safe for concurrent use.
type Files struct {
	o Options
	// left are the files that the last Check or Put went on without.
	left map[string]bool
	// checks has for each database how many Checks in a row have found it open.
	checks map[string]int
}

// New returns a Files.
func New(o Options) *Files { return &Files{o: o, checks: map[string]int{}} }

// Left are the files that the last Check or Put went on without.
func (f *Files) Left() []string { return slices.Sorted(maps.Keys(f.left)) }

// InTheWay is the error of a Put that found something at the place of a file that is not as the commit before has it. It was not
// written over.
type InTheWay struct {
	// Paths are the files, or the link or the file that is in the place of a directory.
	Paths []string
	// Open are the files beside the databases among them that say that an application has the database open, or was killed when it had.
	Open []string
}

func (e *InTheWay) Error() string {
	return fmt.Sprintf("%d file(s) are not as the commit before has them: %s", len(e.Paths), strings.Join(e.Paths, ", "))
}

// Undone is what a Back did.
type Undone struct {
	// Restored and Removed are how many files were put back as they were, and removed.
	Restored, Removed int
	// Kept are the files that are as neither of the commits has them, which are the application's.
	Kept []string
}

// Check looks at the places of the files that differ between the two commits as a Put does, and writes nothing. It is an *InTheWay that names
// every file that is as neither commit has it or is of a database that is open, and an error of Git for a commit with a name that is not to be written,
// such as .git.
func (f *Files) Check(ctx context.Context, from, to string) error {
	if _, err := f.o.Git.RunTimeout(ctx, f.o.Timeout, "read-tree", "-n", "-i", "-m", to); err != nil {
		return err
	}
	f.left = map[string]bool{}
	m := &mover{dry: true, from: from, to: to, used: map[string]bool{}}
	did, err := f.move(m, func(m *mover) error {
		if err := f.each(ctx, from, to, func(c change) error { return m.check(ctx, c) }); err != nil {
			return err
		}
		return m.unfold(ctx, from, to)
	})
	maps.DeleteFunc(f.checks, func(database string, _ int) bool { return !m.used[database] })
	if err == nil && len(did.Kept) > 0 {
		err = m.inTheWay()
	}
	return err
}

// Put makes the files that differ between the two commits those of the commit to. The commit from is the one that the files are of, and is
// empty for none. A file that already is as the commit to has it is left. It stops with an *InTheWay at a file that is neither, and
// what it has done by then is undone with Back. When it returns nil the files are on the disk.
func (f *Files) Put(ctx context.Context, from, to string) error {
	f.left = map[string]bool{}
	_, err := f.move(&mover{strict: true, from: from, to: to}, func(m *mover) error { return m.bring(ctx, from, to) })
	return err
}

// Back undoes what a Put of the two commits has done that did not finish: a file that is as the commit to has it is put back as the
// commit from has it, or removed when that has none. What is neither is left and named.
func (f *Files) Back(ctx context.Context, from, to string) (Undone, error) {
	return f.move(&mover{back: true, from: to, to: from}, func(m *mover) error { return m.bring(ctx, to, from) })
}

// Index makes the index that of the commit. A file that is as the commit has it is known to be, so that a scan does not read it again.
func (f *Files) Index(ctx context.Context, commit string) error {
	// -i: the files are the ones of the commit already, and what the application has changed since is no reason not to say so.
	for _, args := range [][]string{{"read-tree", "-i", "-m", commit}, {"update-index", "-q", "--refresh"}} {
		if _, err := f.o.Git.RunTimeout(ctx, f.o.Timeout, args...); err != nil {
			return err
		}
	}
	return nil
}

// move runs what a mover is to do.
func (f *Files) move(m *mover, do func(*mover) error) (_ Undone, err error) {
	defer f.o.Git.Step(f.o.Timeout)()
	if m.work, err = os.OpenRoot(f.o.Layout.WorkTree); err != nil {
		return Undone{}, err
	}
	defer func() { _ = m.work.Close() }()
	m.Files, m.open, m.databases, m.signs = f, map[string]*directory{}, map[string]verdict{}, map[string]string{}
	err = do(m)
	if closed := m.release(); err == nil {
		err = closed
	}
	if err != nil {
		for _, name := range slices.Backward(m.made) {
			m.removeEmpty(name)
		}
	}
	return m.did, err
}

// entry is a file of a commit: its mode and its id, which are empty when the commit has none at the path.
type entry struct{ mode, id string }

const (
	modeLink       = "120000"
	modeExecutable = "100755"
	// modeSubmodule is a directory that Git makes and leaves empty.
	modeSubmodule = "160000"
)

func (e entry) none() bool { return e.mode == "" }

func (e entry) submodule() bool { return e.mode == modeSubmodule }

// change is a file that differs between two commits.
type change struct {
	path     string
	old, new entry
}

// goes says that what the commit before has at the path is taken away, and not replaced: a file cannot be renamed over a directory.
func (c change) goes() bool {
	return !c.old.none() && (c.new.none() || c.old.submodule() != c.new.submodule())
}

// each calls do with every file that differs between the two commits, in the order of their paths. One of the commits may be empty, for
// none.
func (f *Files) each(ctx context.Context, from, to string, do func(change) error) error {
	if from == "" || to == "" {
		return f.o.Git.EachTimeout(ctx, f.o.Timeout, func(record string) error {
			// <mode> SP <type> SP <id> TAB <path>
			about, path, ok := strings.Cut(record, "\t")
			fields := strings.Fields(about)
			if !ok || len(fields) != 3 {
				return fmt.Errorf("git ls-tree said %q", record)
			}
			at := entry{mode: fields[0], id: fields[2]}
			if to == "" {
				return do(change{path: path, old: at})
			}
			return do(change{path: path, new: at})
		}, "ls-tree", "-r", "-z", "--full-tree", from+to)
	}
	var about []string
	return f.o.Git.EachTimeout(ctx, f.o.Timeout, func(record string) error {
		// :<mode> SP <mode> SP <id> SP <id> SP <status>, and then the path.
		if about == nil {
			if about = strings.Fields(strings.TrimPrefix(record, ":")); len(about) != 5 {
				return fmt.Errorf("git diff-tree said %q", record)
			}
			return nil
		}
		c := change{path: record, old: entry{mode: about[0], id: about[2]}, new: entry{mode: about[1], id: about[3]}}
		about = nil
		if c.old.mode == "000000" {
			c.old = entry{}
		}
		if c.new.mode == "000000" {
			c.new = entry{}
		}
		return do(c)
	}, "diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-abbrev", from, to)
}

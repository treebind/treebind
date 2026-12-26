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

package place_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/git"
	"github.com/treebind/treebind/internal/agent/gittest"
	"github.com/treebind/treebind/internal/agent/layout"
	"github.com/treebind/treebind/internal/agent/place"
)

// The paths of the files that many tests have.
const (
	aB    = "a/b"
	aBC   = "a/b/c"
	aMine = "a/mine"
	dA    = "d/a"
	dB    = "d/b"
	dEB   = "d/e/b"
	dMine = "d/mine"
	dNew  = "d/new"
	eF    = "e/f"
	eG    = "e/g"
	// goes is a file that the commit before has and the one after has not, and isNew the other way round.
	goes  = "goes"
	isNew = "new"
	// late is a file that is not in the first group.
	late = "f599"
)

// file is a file of a commit, or of the synced directory.
type file struct{ mode, content string }

func plain(content string) file { return file{"100644", content} }

func program(content string) file { return file{"100755", content} }

func link(target string) file { return file{"120000", target} }

// submodule is the commit of another repository, of which Git makes the directory and nothing in it.
func submodule() file { return file{mode: "160000"} }

// files are the files by their paths. A path that ends in a slash is a directory with nothing in it.
type files map[string]file

// but returns the files with others in their place.
func (f files) but(others files) files {
	all := maps.Clone(f)
	maps.Copy(all, others)
	return all
}

// repo is the Git directory of an agent, with the commits of a test in it, and the synced directory.
type repo struct {
	*gittest.Fixture
	t *testing.T
	l layout.Layout
	// settings are those of the Runner.
	settings git.Options
	trees    int
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	f := gittest.New(t)
	r := &repo{Fixture: f, t: t, l: f.Layout("synced"), settings: f.GitOptions()}
	if err := r.l.MakeWorkTree(); err != nil {
		t.Fatal(err)
	}
	r.InCheckout(r.l, "init", "-q", "--template=", "--initial-branch=main")
	return r
}

// files returns what puts files in the synced directory.
func (r *repo) files(change ...func(*place.Options)) *place.Files {
	r.t.Helper()
	runner, err := git.New(r.l.RunnerOptions(r.settings))
	if err != nil {
		r.t.Fatal(err)
	}
	o := place.Options{Layout: r.l, Git: runner, Timeout: time.Minute}
	for _, c := range change {
		c(&o)
	}
	return place.New(o)
}

// start puts the files of the commit in the synced directory, and makes the index, as a checkout that is at the commit has them.
func (r *repo) start(commit string) {
	r.t.Helper()
	f := r.files()
	if err := errors.Join(f.Put(context.Background(), "", commit), f.Index(context.Background(), commit)); err != nil {
		r.t.Fatal(err)
	}
}

// inParts is for files that Git may have written in part.
func inParts(o *place.Options) { o.Parts = true }

// tree makes a tree with the files, and returns its id.
func (r *repo) tree(have files) string {
	r.t.Helper()
	r.trees++
	dir := filepath.Join(r.Claim, fmt.Sprintf("tree-%d", r.trees))
	if err := os.Mkdir(dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	settings := []string{"GIT_DIR=" + r.l.GitDir, "GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	run := func(args ...string) string {
		out, err := r.PlainErr(dir, settings, args...)
		if err != nil {
			r.t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}

	names := slices.Sorted(maps.Keys(have))
	blobs := append(make([]string, 0, 3+len(names)), "hash-object", "-w", "--no-filters")
	for i, name := range names {
		content := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(content, []byte(have[name].content), 0o644); err != nil {
			r.t.Fatal(err)
		}
		blobs = append(blobs, content)
	}
	add := []string{"update-index", "--add"}
	if len(names) > 0 {
		ids := strings.Fields(run(blobs...))
		for i, name := range names {
			id := ids[i]
			if have[name] == submodule() {
				// As long as the ids of the repository are, which is 40 digits with SHA-1 and 64 with SHA-256.
				id = strings.Repeat("5", len(id))
			}
			add = append(add, "--cacheinfo", have[name].mode+","+id+","+name)
		}
	}
	run(add...)
	return run("write-tree")
}

// at is the path of a file in the synced directory.
func (r *repo) at(name string) string { return filepath.Join(r.l.WorkTree, filepath.FromSlash(name)) }

// write puts the files in the synced directory as an application does, in the place of what is there.
func (r *repo) write(have files) {
	r.t.Helper()
	for name, f := range have {
		at := r.at(name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			r.t.Fatal(err)
		}
		var err error
		switch {
		case strings.HasSuffix(name, "/"), f == submodule():
			err = os.MkdirAll(at, 0o755)
		case f.mode == link("").mode:
			_ = os.Remove(at)
			err = os.Symlink(f.content, at)
		default:
			mode := fs.FileMode(0o644)
			if f.mode == program("").mode {
				mode = 0o755
			}
			if err = os.WriteFile(at, []byte(f.content), mode); err == nil {
				err = os.Chmod(at, mode)
			}
		}
		if err != nil {
			r.t.Fatal(err)
		}
	}
}

// remove removes them.
func (r *repo) remove(names ...string) {
	r.t.Helper()
	for _, name := range names {
		if err := os.RemoveAll(r.at(name)); err != nil {
			r.t.Fatal(err)
		}
	}
}

// synced returns what is in the synced directory, all of it: a directory with nothing in it too.
func (r *repo) synced() files {
	r.t.Helper()
	have := files{}
	err := filepath.WalkDir(r.l.WorkTree, func(at string, entry fs.DirEntry, err error) error {
		if err != nil || at == r.l.WorkTree {
			return err
		}
		name, err := filepath.Rel(r.l.WorkTree, at)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			inside, err := os.ReadDir(at)
			if err != nil || len(inside) > 0 {
				return err
			}
			have[name+"/"] = file{}
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(at)
			if err != nil {
				return err
			}
			have[name] = link(target)
		case info.Mode().IsRegular():
			content, err := os.ReadFile(at)
			if err != nil {
				return err
			}
			have[name] = plain(string(content))
			if info.Mode()&0o100 != 0 {
				have[name] = program(string(content))
			}
		default:
			have[name] = file{mode: info.Mode().Type().String()}
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return have
}

// has fails the test unless the synced directory has the files and nothing else. A submodule is a directory with nothing in it.
func (r *repo) has(want files) {
	r.t.Helper()
	have, expected := r.synced(), files{}
	for name, f := range want {
		if f == submodule() {
			name, f = name+"/", file{}
		}
		expected[name] = f
	}
	for _, name := range slices.Sorted(maps.Keys(expected)) {
		if got, there := have[name]; !there {
			r.t.Errorf("%q is not there", name)
		} else if got != expected[name] {
			r.t.Errorf("%q is %s, want %s", name, short(got), short(expected[name]))
		}
		delete(have, name)
	}
	for _, name := range slices.Sorted(maps.Keys(have)) {
		r.t.Errorf("%q is there: %s", name, short(have[name]))
	}
}

func short(f file) string {
	if len(f.content) > 60 {
		return fmt.Sprintf("%s with %d bytes", f.mode, len(f.content))
	}
	return fmt.Sprintf("%s with %q", f.mode, f.content)
}

// aside is the file that a file is written as before it is put in its place.
func aside(name string) string {
	sum := sha256.Sum256([]byte(path.Base(name)))
	return path.Join(path.Dir(name), ".treebind-"+hex.EncodeToString(sum[:])[:16]+".tmp")
}

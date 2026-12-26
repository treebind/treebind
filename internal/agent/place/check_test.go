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
	"errors"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/agent/place"
)

// A check says what a Put would say, and before anything is written.
func TestACheckFindsNothingInTheWayOfAnUpdateAlone(t *testing.T) {
	ctx := context.Background()
	for _, tc := range changes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from, to := r.tree(tc.from), r.tree(tc.to)
			f := r.files()
			if err := f.Check(ctx, "", from); err != nil {
				t.Fatal(err)
			}
			r.start(from)
			if err := f.Check(ctx, from, to); err != nil {
				t.Errorf("Check gave %v", err)
			}
			r.has(tc.from)
			if err := f.Put(ctx, from, to); err != nil {
				t.Fatal(err)
			}
			if err := f.Check(ctx, from, to); err != nil {
				t.Errorf("Check gave %v for what is done already", err)
			}
			r.has(tc.to)
		})
	}
}

func TestACheckNamesWhatTheApplicationDidAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	for _, tc := range edits {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from, to := r.tree(tc.from), r.tree(tc.to)
			f := r.files()
			r.start(from)
			tc.do(r)
			before := r.synced()
			var inTheWay *place.InTheWay
			if err := f.Check(ctx, from, to); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{tc.inTheWay}) {
				t.Errorf("Check gave %v, want %s in the way", err, tc.inTheWay)
			}
			if after := r.synced(); !maps.Equal(before, after) {
				t.Errorf("the synced directory had %v and has %v", before, after)
			}
		})
	}
}

func TestACheckNamesEveryFileInTheWay(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := r.tree(files{"a": plain("one"), "b": plain("one"), "c": plain("one"), "d": plain("one"), eF: plain("one")})
	to := r.tree(files{"a": plain("two"), "c": plain("two"), "d": plain("one"), eF: plain("two"), eG: plain("two"), "h/i": plain("two"), "h/j": plain("two")})
	f := r.files()
	r.start(from)
	r.remove("c")
	r.write(files{"b": plain("mine"), "d": plain("mine"), eF: plain("mine"), eG: plain("mine"), "h": plain("mine")})
	var inTheWay *place.InTheWay
	// d is not one of the files that the update changes, and h is in the way of two.
	if err := f.Check(ctx, from, to); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"b", "c", eF, eG, "h"}) {
		t.Errorf("Check gave %v", err)
	}
}

// The file that a kill has left beside another is the agent's, and is removed only by what may write.
func TestACheckLeavesWhatAKillLeft(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{"a": plain("one")}), r.tree(files{"a": plain("two")})
	r.write(files{"a": plain("one"), aside("a"): plain("tw")})
	if err := r.files().Check(ctx, from, to); err != nil {
		t.Error(err)
	}
	r.has(files{"a": plain("one"), aside("a"): plain("tw")})
}

// Git does not write a file with such a name, and neither does the agent.
func TestACommitWithANameThatGitRefusesIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := r.tree(files{"a": plain("one")})
	f := r.files()
	r.start(from)
	blob := r.InCheckout(r.l, "rev-parse", from+":a")
	mktree := func(entries string) string {
		cmd := exec.Command(r.settings.Git, "mktree")
		cmd.Env = append(os.Environ(), "GIT_DIR="+r.l.GitDir)
		cmd.Stdin = strings.NewReader(entries)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	inside := mktree("100644 blob " + blob + "\tconfig\n")
	for _, name := range []string{".git", ".GIT", "..", "."} {
		to := mktree("100644 blob " + blob + "\tb\n040000 tree " + inside + "\t" + name + "\n")
		var inTheWay *place.InTheWay
		if err := f.Check(ctx, from, to); err == nil || errors.As(err, &inTheWay) {
			t.Errorf("Check of a commit with %s gave %v", name, err)
		}
	}
	r.has(files{"a": plain("one")})
}

// A first checkout that a release before this package began is gone on with, and the file that Git was writing is written anew.
func TestAPutGoesOnWithWhatGitWroteInPart(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	want := files{"a": plain("the file"), "b": plain("the file"), "c": program("the file"), "l": link("the file")}
	tip := r.tree(want)
	r.write(files{"a": plain("the file"), "b": plain("the")})

	var inTheWay *place.InTheWay
	if err := r.files().Put(ctx, "", tip); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"b"}) {
		t.Errorf("Put gave %v where every file is written whole", err)
	}
	f := r.files(inParts)
	if err := errors.Join(f.Check(ctx, "", tip), f.Put(ctx, "", tip)); err != nil {
		t.Fatal(err)
	}
	r.has(want)

	r.write(files{"b": plain("mine")})
	if err := f.Put(ctx, "", tip); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"b"}) {
		t.Errorf("Put gave %v for a file of the application", err)
	}
}

// The index has the files of the commit, and says of each that it is as it is on the volume, so that a scan does not read them again.
func TestTheIndexIsThatOfTheCommit(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{"a": plain("one"), "b": plain("one"), goes: plain("one")}), r.tree(files{"a": plain("two"), "b": plain("two"), dNew: plain("two")})
	f := r.files()
	r.start(from)
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	// What the application writes before the index is made is a change to it.
	r.write(files{"b": plain("mine")})
	if err := f.Index(ctx, to); err != nil {
		t.Fatal(err)
	}
	if tree := r.InCheckout(r.l, "write-tree"); tree != to {
		t.Errorf("the index has the tree %s, want %s", tree, to)
	}
	// diff-files compares with what the index says of the files, and reads none of them.
	if changed := r.InCheckout(r.l, "diff-files", "--name-only"); changed != "b" {
		t.Errorf("the files that the index says have changed are %q, want b", changed)
	}
}

// On a volume that takes readme and README for one name, the file is found under the new name before it goes from the old one. A second name
// of the same file stands for that here.
func TestACheckKnowsAFileThatGetsItsNameInAnotherCase(t *testing.T) {
	const small, capitals = "readme", "README"
	ctx := context.Background()
	for name, tc := range map[string]struct {
		was, is  string
		edited   bool
		folds    bool
		more     files
		inTheWay []string
	}{
		"to capitals":                       {was: small, is: capitals, folds: true},
		"from capitals":                     {was: capitals, is: small, folds: true},
		"an edit":                           {was: small, is: capitals, folds: true, edited: true, inTheWay: []string{capitals, small}},
		"another file is in the way":        {was: small, is: capitals, folds: true, more: files{isNew: plain("mine")}, inTheWay: []string{isNew}},
		"a volume that tells the two apart": {was: small, is: capitals, inTheWay: []string{capitals}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from, to := r.tree(files{tc.was: plain("one"), "k": plain("one")}), r.tree(files{tc.is: plain("two"), "k": plain("one"), isNew: plain("two")})
			r.start(from)
			if tc.edited {
				r.write(files{tc.was: plain("mine")})
			}
			r.write(tc.more)
			if err := os.Link(r.at(tc.was), r.at(tc.is)); err != nil {
				t.Fatal(err)
			}
			err := r.files(func(o *place.Options) { o.FoldsCase = tc.folds }).Check(ctx, from, to)
			var inTheWay *place.InTheWay
			if !errors.As(err, &inTheWay) {
				inTheWay = &place.InTheWay{}
			}
			if !slices.Equal(inTheWay.Paths, tc.inTheWay) || err != nil && len(tc.inTheWay) == 0 {
				t.Errorf("Check gave %v, want %v in the way", err, tc.inTheWay)
			}
		})
	}
}

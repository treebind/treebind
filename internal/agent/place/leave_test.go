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
	"slices"
	"testing"

	"github.com/treebind/treebind/internal/agent/place"
)

// busy is a file that the application does not stop writing.
const busy = "log"

// An update can go on without a file that the application does not stop writing: the file stays, and is an edit of the commit after.
func TestAPutGoesOnWithoutTheFilesThatItIsToLeave(t *testing.T) {
	ctx := context.Background()
	from := files{"a": plain("one"), goes: plain("one"), busy: plain("one"), "z": plain("one")}
	to := files{"a": plain("two"), busy: plain("two"), isNew: plain("two"), "z": plain("two")}
	r := newRepo(t)
	before, after := r.tree(from), r.tree(to)
	r.start(before)
	mine := files{goes: plain("mine"), busy: plain("mine"), isNew: plain("mine")}
	r.write(mine)
	asked := map[string]bool{}
	f := r.files(func(o *place.Options) {
		o.Leave = func(path string, inGit bool) bool {
			asked[path] = inGit
			return true
		}
	})

	if err := f.Check(ctx, before, after); err != nil {
		t.Fatalf("Check gave %v", err)
	}
	if want := map[string]bool{goes: true, busy: true, isNew: false}; !maps.Equal(asked, want) {
		t.Errorf("Check asked for %v, want the files in the way, with whether Git has them: %v", asked, want)
	}
	if err := errors.Join(f.Put(ctx, before, after), f.Index(ctx, after)); err != nil {
		t.Fatal(err)
	}

	r.has(files{"a": plain("two"), "z": plain("two")}.but(mine))
	if got, want := f.Left(), []string{goes, busy, isNew}; !slices.Equal(got, want) {
		t.Errorf("Left gave %v, want %v", got, want)
	}
	if err := f.Check(ctx, after, after); err != nil || len(f.Left()) > 0 {
		t.Errorf("Check of nothing gave %v and left %v", err, f.Left())
	}
}

// Only a file is left: what is in the place of a directory is in the way of all that is below it.
func TestAPutDoesNotGoOnWhereAFileIsInThePlaceOfADirectory(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	before, after := r.tree(files{"a": plain("one")}), r.tree(files{"a": plain("one"), dNew: plain("two")})
	r.start(before)
	r.write(files{"d": plain("mine")})
	f := r.files(func(o *place.Options) { o.Leave = func(string, bool) bool { return true } })
	for name, do := range map[string]func(context.Context, string, string) error{"Check": f.Check, "Put": f.Put} {
		var inTheWay *place.InTheWay
		if err := do(ctx, before, after); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"d"}) {
			t.Errorf("%s gave %v, want d in the way", name, err)
		}
	}
	r.has(files{"a": plain("one"), "d": plain("mine")})
}

func TestAPutDoesNotGoOnWhereAFileIsToGiveItsPlaceToADirectory(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	before, after := r.tree(files{"d": plain("one")}), r.tree(files{dNew: plain("two")})
	r.start(before)
	r.write(files{"d": plain("mine")})
	f := r.files(func(o *place.Options) { o.Leave = func(string, bool) bool { return true } })
	for name, do := range map[string]func(context.Context, string, string) error{"Check": f.Check, "Put": f.Put} {
		var inTheWay *place.InTheWay
		if err := do(ctx, before, after); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"d"}) {
			t.Errorf("%s gave %v, want d in the way", name, err)
		}
	}
	r.has(files{"d": plain("mine")})
}

// A file cannot come where a directory still has one that is left, so the check refuses that and no update is begun.
func TestAFileIsNotLeftInADirectoryThatGivesItsPlaceToAFile(t *testing.T) {
	ctx := context.Background()
	for name, comes := range map[string]file{"a file": plain("two"), "a link": link("a")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := files{"a": plain("one"), dA: plain("one"), dEB: plain("one"), "d.txt": plain("one")}
			before, after := r.tree(from), r.tree(files{"d": comes})
			r.start(before)
			mine := files{dEB: plain("mine"), "d.txt": plain("mine")}
			r.write(mine)
			f := r.files(func(o *place.Options) { o.Leave = func(string, bool) bool { return true } })

			blocked(t, "Check", f.Check(ctx, before, after), dEB)
			r.has(from.but(mine))
		})
	}
}

// A submodule is a directory, which the other files are not to be written without.
func TestAnUpdateDoesNotBeginWhereAFileIsInThePlaceOfASubmodule(t *testing.T) {
	ctx := context.Background()
	for name, from := range map[string]files{
		"one of the application": {"a": plain("one")},
		"one that Git had there": {"a": plain("one"), "s": plain("one")},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			before, after := r.tree(from), r.tree(files{"a": plain("two"), "s": submodule()})
			r.start(before)
			r.write(files{"s": plain("mine")})
			f := r.files(func(o *place.Options) { o.Leave = func(string, bool) bool { return true } })

			var inTheWay *place.InTheWay
			if err := f.Check(ctx, before, after); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"s"}) {
				t.Errorf("Check gave %v, want s in the way", err)
			}
		})
	}
}

// What was written of an update that went on without a file and was cut off is undone, and the file is not touched by that either.
func TestABackLeavesTheFilesThatAPutLeft(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	before, after := r.tree(files{"a": plain("one"), busy: plain("one")}), r.tree(files{"a": plain("two"), busy: plain("two")})
	r.start(before)
	r.write(files{busy: plain("mine")})
	f := r.files(func(o *place.Options) { o.Leave = func(path string, _ bool) bool { return path == busy } })
	if err := f.Put(ctx, before, after); err != nil {
		t.Fatal(err)
	}

	did, err := f.Back(ctx, before, after)
	if err != nil || !slices.Equal(did.Kept, []string{busy}) {
		t.Errorf("Back gave %+v, %v, want log kept", did, err)
	}
	r.has(files{"a": plain("one"), busy: plain("mine")})
}

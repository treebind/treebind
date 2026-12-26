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
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/place"
)

// changes are every kind of change from one commit to another.
var changes = []struct {
	name     string
	from, to files
}{
	{"nothing", files{"a": plain("a")}, files{"a": plain("a")}},
	{"a new file", files{"a": plain("a")}, files{"a": plain("a"), "b": plain("b")}},
	{"a new file in a new directory", files{"a": plain("a")}, files{"a": plain("a"), dEB: plain("b")}},
	{"an edit", files{"a": plain("one"), dB: plain("one")}, files{"a": plain("two"), dB: plain("two")}},
	{"an edit to nothing", files{"a": plain("one")}, files{"a": plain("")}},
	{"an edit of a file with nothing in it", files{"a": plain("")}, files{"a": plain("one")}},
	{"a removal", files{"a": plain("a"), "b": plain("b")}, files{"a": plain("a")}},
	{"the removal of all", files{"a": plain("a"), dEB: plain("b")}, files{}},
	{"a directory that goes", files{"a": plain("a"), dEB: plain("b"), "d/e/c": plain("c")}, files{"a": plain("a")}},
	{"a rename", files{dA: plain("a")}, files{dB: plain("a")}},
	{"a move to another directory", files{dA: plain("a")}, files{"e/a": plain("a")}},
	{"a file that becomes executable", files{"a": plain("a")}, files{"a": program("a")}},
	{"a file that is no longer executable", files{"a": program("a")}, files{"a": plain("a")}},
	{"a new link", files{}, files{"l": link("a")}},
	{"a link to another file", files{"l": link("a")}, files{"l": link("b/../c")}},
	{"a link that goes", files{"l": link("a")}, files{}},
	{"a link in the place of a file", files{"a": plain("b")}, files{"a": link("b")}},
	{"a file in the place of a link", files{"a": link("b")}, files{"a": plain("b")}},
	{"a directory in the place of a file", files{"a": plain("a")}, files{aBC: plain("c")}},
	{"a file in the place of a directory", files{aBC: plain("c"), "a/b/d": plain("d"), "a/e": plain("e")}, files{"a": plain("a")}},
	{"a link in the place of a directory", files{aB: plain("b"), "c": plain("c")}, files{"a": link("d"), "c": plain("c"), dB: plain("b")}},
	{"a directory in the place of a link", files{"a": link("d"), dB: plain("b")}, files{aB: plain("b"), dB: plain("b")}},
	{"a new submodule", files{"a": plain("a")}, files{"a": plain("a"), "d/s": submodule()}},
	{"a submodule that goes", files{"a": plain("a"), "d/s": submodule()}, files{"a": plain("a")}},
	{"a file in the place of a submodule", files{"s": submodule()}, files{"s": plain("s")}},
	{"a submodule in the place of a file", files{"s": plain("s")}, files{"s": submodule()}},
	{"a submodule in the place of a directory", files{"s/a": plain("a")}, files{"s": submodule()}},
	{"names that need care",
		files{"a b/c\nd": plain("1"), `q"uo\te`: plain("2"), "ü/ö": plain("3"), "-r": plain("4"), "tab\t": plain("5"), "*": plain("6")},
		files{"a b/c\nd": plain("one"), `q"uo\te`: plain("two"), "ü/ö": plain("three"), "-r": plain("four"), "tab\t": plain("five"), "[a]": plain("6")}},
}

func TestTheFilesOfACommitArePutInTheirPlaceAndBack(t *testing.T) {
	ctx := context.Background()
	for _, tc := range changes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from, to := r.tree(tc.from), r.tree(tc.to)
			f := r.files()

			// All of them, where there was none.
			r.start(from)
			r.has(tc.from)
			for range 2 {
				// The second time there is nothing left to do.
				if err := f.Put(ctx, from, to); err != nil {
					t.Fatal(err)
				}
				r.has(tc.to)
			}
			for range 2 {
				undone, err := f.Back(ctx, from, to)
				if err != nil || len(undone.Kept) > 0 {
					t.Fatalf("Back gave %+v and %v", undone, err)
				}
				r.has(tc.from)
			}
			if undone, err := f.Back(ctx, "", from); err != nil || len(undone.Kept) > 0 {
				t.Fatalf("Back to nothing gave %+v and %v", undone, err)
			}
			r.has(files{})
		})
	}
}

// Every file that has to be is one of the hundreds, and they are more than are written at a time.
func TestManyFilesArePutInTheirPlaceAndBack(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	before, after := files{}, files{}
	for i := range 700 {
		name := fmt.Sprintf("d%d/f%d", i%7, i)
		switch i % 3 {
		case 0:
			before[name] = plain(fmt.Sprint("before ", i))
		case 1:
			after[name] = plain(fmt.Sprint("after ", i))
		default:
			before[name], after[name] = plain(fmt.Sprint("before ", i)), plain(fmt.Sprint("after ", i))
		}
	}
	from, to := r.tree(before), r.tree(after)
	f := r.files()
	r.start(from)
	r.has(before)
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	r.has(after)
	undone, err := f.Back(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	r.has(before)
	if undone.Restored != len(before) || undone.Removed != len(after)-700/3 || len(undone.Kept) > 0 {
		t.Errorf("Back says %d put back, %d removed and %d kept", undone.Restored, undone.Removed, len(undone.Kept))
	}
}

// What an application did to the files that an update changes. Nothing of it is written over, and a Put says which it is.
var edits = []struct {
	name string
	// from and to are the commits, and do is what the application does when the files are those of from.
	from, to files
	do       func(r *repo)
	// inTheWay is what Put names, and left is what the synced directory has after a Put and a Back.
	inTheWay string
	left     files
}{
	{
		name: "an edit of a file that changes",
		from: files{"a": plain("one"), "z": plain("one")}, to: files{"a": plain("two"), "z": plain("two")},
		do:       func(r *repo) { r.write(files{"a": plain("mine")}) },
		inTheWay: "a",
		left:     files{"a": plain("mine"), "z": plain("one")},
	},
	{
		name: "an edit of a file that goes",
		from: files{"a": plain("one"), "z": plain("one")}, to: files{"z": plain("two")},
		do:       func(r *repo) { r.write(files{"a": plain("mine")}) },
		inTheWay: "a",
		left:     files{"a": plain("mine"), "z": plain("one")},
	},
	{
		name: "a file made executable",
		from: files{"a": plain("one")}, to: files{"a": plain("two")},
		do:       func(r *repo) { r.write(files{"a": program("one")}) },
		inTheWay: "a",
		left:     files{"a": program("one")},
	},
	{
		name: "a file where a new one comes",
		from: files{"z": plain("one")}, to: files{"a": plain("two"), "z": plain("two")},
		do:       func(r *repo) { r.write(files{"a": plain("mine")}) },
		inTheWay: "a",
		left:     files{"a": plain("mine"), "z": plain("one")},
	},
	{
		name: "the start of the new file",
		from: files{"z": plain("one")}, to: files{"a": plain("two"), "z": plain("two")},
		do:       func(r *repo) { r.write(files{"a": plain("tw")}) },
		inTheWay: "a",
		left:     files{"a": plain("tw"), "z": plain("one")},
	},
	{
		name: "a file removed that changes",
		from: files{"a": plain("one"), "z": plain("one")}, to: files{"a": plain("two"), "z": plain("two")},
		do:       func(r *repo) { r.remove("a") },
		inTheWay: "a",
		left:     files{"z": plain("one")},
	},
	{
		name: "a link in the place of a file",
		from: files{"a": plain("one"), "z": plain("one")}, to: files{"a": plain("two"), "z": plain("one")},
		do:       func(r *repo) { r.remove("a"); r.write(files{"a": link("z")}) },
		inTheWay: "a",
		left:     files{"a": link("z"), "z": plain("one")},
	},
	{
		name: "a link to another file",
		from: files{"a": link("one")}, to: files{"a": link("two")},
		do:       func(r *repo) { r.write(files{"a": link("mine")}) },
		inTheWay: "a",
		left:     files{"a": link("mine")},
	},
	{
		name: "a directory in the place of a file",
		from: files{"a": plain("one")}, to: files{"a": plain("two")},
		do:       func(r *repo) { r.remove("a"); r.write(files{aMine: plain("mine")}) },
		inTheWay: "a",
		left:     files{aMine: plain("mine")},
	},
	{
		name: "a directory where a new file comes",
		from: files{"z": plain("one")}, to: files{"a": plain("two"), "z": plain("one")},
		do:       func(r *repo) { r.write(files{"a/b/mine": plain("mine")}) },
		inTheWay: "a",
		left:     files{"a/b/mine": plain("mine"), "z": plain("one")},
	},
	{
		name: "a file where a new directory comes",
		from: files{"z": plain("one")}, to: files{dA: plain("two"), dB: plain("two"), "z": plain("one")},
		do:       func(r *repo) { r.write(files{"d": plain("mine")}) },
		inTheWay: "d",
		left:     files{"d": plain("mine"), "z": plain("one")},
	},
	{
		name: "a file of its own in a directory that a file replaces",
		from: files{aB: plain("one"), "z": plain("one")}, to: files{"a": plain("two"), "z": plain("one")},
		do:       func(r *repo) { r.write(files{aMine: plain("mine")}) },
		inTheWay: "a",
		left:     files{aB: plain("one"), aMine: plain("mine"), "z": plain("one")},
	},
	{
		name: "a file in the place of a submodule",
		from: files{"z": plain("one")}, to: files{"s": submodule(), "z": plain("one")},
		do:       func(r *repo) { r.write(files{"s": plain("mine")}) },
		inTheWay: "s",
		left:     files{"s": plain("mine"), "z": plain("one")},
	},
}

func TestWhatTheApplicationDidIsNotWrittenOver(t *testing.T) {
	ctx := context.Background()
	for _, tc := range edits {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from, to := r.tree(tc.from), r.tree(tc.to)
			f := r.files()
			r.start(from)
			tc.do(r)

			var inTheWay *place.InTheWay
			if err := f.Put(ctx, from, to); !errors.As(err, &inTheWay) {
				t.Fatalf("Put gave %v", err)
			}
			if !slices.Equal(inTheWay.Paths, []string{tc.inTheWay}) {
				t.Errorf("Put says that %q are in the way, want %q", inTheWay.Paths, tc.inTheWay)
			}
			if !strings.Contains(inTheWay.Error(), tc.inTheWay) {
				t.Errorf("the error does not name it: %v", inTheWay)
			}
			if _, err := f.Back(ctx, from, to); err != nil {
				t.Fatal(err)
			}
			r.has(tc.left)
		})
	}
}

// A file that is found changed once others are in their place already: a Back puts those back, and leaves it.
func TestAFileInTheWayOfALaterGroupIsNotWrittenOver(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	before, after := files{}, files{}
	for i := range 600 {
		name := fmt.Sprintf("f%03d", i)
		before[name], after[name] = plain("before"), plain("after")
	}
	from, to := r.tree(before), r.tree(after)
	f := r.files()
	r.start(from)
	r.write(files{late: plain("mine")})

	var inTheWay *place.InTheWay
	if err := f.Put(ctx, from, to); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{late}) {
		t.Fatalf("Put gave %v", err)
	}
	if r.synced()["f000"] != plain("after") {
		t.Fatal("no file was put in place before the one in the way, so this tests nothing")
	}
	undone, err := f.Back(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(undone.Kept, []string{late}) {
		t.Errorf("Back kept %q", undone.Kept)
	}
	r.has(before.but(files{late: plain("mine")}))
}

// A link in the place of a directory leads out of the synced directory, or to another one in it, and nothing is written or removed there.
func TestALinkInThePlaceOfADirectoryIsNotFollowed(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		from, to files
		blocks   bool
	}{
		{"where a file changes", files{dA: plain("one")}, files{dA: plain("two")}, true},
		{"where a file comes", files{"d/z": plain("z")}, files{"d/z": plain("z"), dA: plain("two")}, true},
		{"where a file goes", files{dA: plain("one"), "z": plain("z")}, files{"z": plain("z")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo(t)
			from, to := r.tree(tc.from), r.tree(tc.to)
			f := r.files()
			r.start(from)
			// Behind the link is a file as the commit before has it.
			r.remove("d")
			r.write(files{"e/a": plain("one"), "d": link("e")})

			var inTheWay *place.InTheWay
			err := f.Put(ctx, from, to)
			if blocks := errors.As(err, &inTheWay); blocks != tc.blocks || blocks && !slices.Equal(inTheWay.Paths, []string{"d"}) {
				t.Errorf("Put gave %v", err)
			}
			if _, err := f.Back(ctx, from, to); err != nil {
				t.Fatal(err)
			}
			have := r.synced()
			if have["e/a"] != plain("one") || have["d"] != link("e") || len(have) > 3 {
				t.Errorf("the synced directory has %v", have)
			}
		})
	}
}

// A pipe has no content to read, and an open of one waits for the other end.
func TestAPipeInThePlaceOfAFileIsNotRead(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{"a": plain("one"), "b": plain("one")}), r.tree(files{"a": plain("two")})
	f := r.files()
	r.start(from)
	r.remove("a", "b")
	for _, name := range []string{"a", "b"} {
		if err := syscall.Mkfifo(r.at(name), 0o644); err != nil {
			t.Skip("this file system has no pipes")
		}
	}
	var inTheWay *place.InTheWay
	if err := f.Put(ctx, from, to); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"b"}) {
		t.Errorf("Put gave %v", err)
	}
	undone, err := r.files(inParts).Back(ctx, from, to)
	if err != nil || !slices.Equal(undone.Kept, []string{"a", "b"}) {
		t.Errorf("Back gave %+v and %v", undone, err)
	}
	for _, name := range []string{"a", "b"} {
		if info, err := os.Lstat(r.at(name)); err != nil || info.Mode().Type() != os.ModeNamedPipe {
			t.Errorf("%s is no longer the pipe: %v", name, err)
		}
	}
}

// Directories with nothing in them are not in a commit, and no reason to stop.
func TestADirectoryWithNothingInItIsNotInTheWay(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{"z": plain("z")}), r.tree(files{"z": plain("z"), "a": plain("a"), dB: plain("b")})
	f := r.files()
	r.start(from)
	r.write(files{"a/b/c/": {}, "a/d/": {}, "d/": {}, "mine/": {}})
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	r.has(files{"z": plain("z"), "a": plain("a"), dB: plain("b"), "mine/": {}})
}

// The directory of a file that is replaced by another stays the same one: a program that watches it goes on seeing what changes in it.
func TestADirectoryThatStillHasFilesIsNotMadeAnew(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{dA: plain("a")}), r.tree(files{dB: plain("b")})
	f := r.files()
	r.start(from)
	before, err := os.Stat(r.at("d"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(r.at("d")); err != nil || !os.SameFile(before, after) {
		t.Errorf("the directory is another one, or cannot be read: %v", err)
	}
}

// A directory that a file went from is removed when it has nothing in it any more, and one that has something of the application stays.
func TestADirectoryThatIsEmptiedIsRemovedUnlessTheApplicationHasSomethingInIt(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{aBC: plain("c"), "d/e/f": plain("f"), "z": plain("z")}), r.tree(files{"z": plain("z")})
	f := r.files()
	r.start(from)
	r.write(files{dMine: plain("mine")})
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	r.has(files{"z": plain("z"), dMine: plain("mine")})
}

// The permissions are those that a file made there gets, as Git gives them.
func TestAFileHasThePermissionsOfOneThatIsMadeThere(t *testing.T) {
	r := newRepo(t)
	made := func(name string, mode os.FileMode) os.FileMode {
		file, err := os.OpenFile(r.at(name), os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode()
	}
	wantPlain, wantProgram := made("mine", 0o666), made("mine too", 0o777)
	if err := r.files().Put(context.Background(), "", r.tree(files{"a": plain("a"), "b": program("b")})); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{"a": wantPlain, "b": wantProgram} {
		if info, err := os.Stat(r.at(name)); err != nil || info.Mode() != want {
			t.Errorf("%s has %v, want %v (%v)", name, info.Mode(), want, err)
		}
	}
}

// A volume that does not keep which files are executable has them all one way.
func TestTheModeIsNotLookedAtOnAVolumeThatDoesNotKeepIt(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := r.tree(files{"a": plain("one"), "b": program("one"), "c": plain("one"), "d": plain("one")})
	to := r.tree(files{"a": plain("two"), "b": program("two"), "c": program("one")})
	r.write(files{"a": program("one"), "b": plain("one"), "c": plain("one"), "d": program("one")})
	f := r.files(func(o *place.Options) { o.IgnoreMode = true })
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	r.has(files{"a": plain("two"), "b": program("two"), "c": plain("one")})
}

// What a Put that was killed has left beside the files is removed by the next, and by the Back.
func TestWhatAKillLeftBesideAFileIsRemoved(t *testing.T) {
	ctx := context.Background()
	have, want := files{"a": plain("one"), dB: plain("one"), goes: plain("one")}, files{"a": plain("two"), dB: plain("two"), dNew: plain("two")}
	left := files{}
	for _, name := range []string{"a", dB, dNew} {
		left[aside(name)] = plain("tw")
	}
	r := newRepo(t)
	from, to := r.tree(have), r.tree(want)
	f := r.files()
	r.start(from)
	r.write(left)
	if _, err := f.Back(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	r.has(have)
	r.write(left)
	if err := f.Put(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	r.has(want)
}

// A Put that is stopped anywhere is undone.
func TestAPutThatIsStoppedIsUndone(t *testing.T) {
	r := newRepo(t)
	before, after := files{"same": plain("same")}, files{"same": plain("same")}
	for i := range 90 {
		name := fmt.Sprintf("d%d/f%d", i%5, i)
		if i%3 != 0 {
			before[name] = plain(fmt.Sprint("before", i))
		}
		if i%3 != 1 {
			after[name] = plain(fmt.Sprint("after", i))
		}
	}
	from, to := r.tree(before), r.tree(after)
	f := r.files()
	r.start(from)
	stopped := 0
	for looks := range 200 {
		ctx := &stopAfter{Context: context.Background(), looks: looks}
		err := f.Put(ctx, from, to)
		if err != nil {
			stopped++
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Put gave %v", err)
			}
		} else {
			r.has(after)
		}
		undone, err := f.Back(context.Background(), from, to)
		if err != nil || len(undone.Kept) > 0 {
			t.Fatalf("stopped after %d looks, Back gave %+v and %v", looks, undone, err)
		}
		r.has(before)
		if t.Failed() {
			t.Fatalf("stopped after %d looks", looks)
		}
	}
	if stopped < 50 {
		t.Errorf("it was stopped %d times only", stopped)
	}
}

// stopAfter is a context that is over after it was asked a number of times.
type stopAfter struct {
	context.Context
	looks int
}

func (s *stopAfter) Err() error {
	if s.looks--; s.looks < 0 {
		return context.Canceled
	}
	return nil
}

// What watches the agent for a loop that is stuck is told of the whole step, and not only of the commands in it: files are read and written
// between them, which takes long on a volume that is slow.
func TestTheWholeStepIsPromisedAndNotOnlyItsCommands(t *testing.T) {
	const long = 7 * time.Minute
	for name, tc := range map[string]struct {
		run func(f *place.Files, from, to string) error
		// steps are the ones that are in no other. A Check has Git look at the names first.
		steps int
	}{
		"check": {func(f *place.Files, from, to string) error { return f.Check(context.Background(), from, to) }, 2},
		"put":   {func(f *place.Files, from, to string) error { return f.Put(context.Background(), from, to) }, 1},
		"back": {func(f *place.Files, from, to string) error {
			_, err := f.Back(context.Background(), from, to)
			return err
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			from, to := r.tree(files{"a": plain("one"), "b": plain("b")}), r.tree(files{"a": plain("two"), "c": plain("c")})
			r.start(from)
			told, steps, under := 0, 0, 0
			r.settings.Running = func(timeout time.Duration) func() {
				if timeout != long {
					t.Errorf("a command has %v, want the time of the step", timeout)
				}
				if under == 0 {
					steps++
				}
				told, under = told+1, under+1
				return func() { under-- }
			}

			if err := tc.run(r.files(func(o *place.Options) { o.Timeout = long }), from, to); err != nil {
				t.Fatal(err)
			}

			if steps != tc.steps || under != 0 || told <= steps {
				t.Errorf("%d steps were told, of which %d were in no other and %d have not ended, want %d with the commands in them", told, steps, under, tc.steps)
			}
		})
	}
}

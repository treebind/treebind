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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/gittest"
	"github.com/treebind/treebind/internal/agent/place"
)

// An application goes on while an update is written: what it does to a file after the agent has looked at it is not written over either.
func TestWhatTheApplicationDoesDuringAnUpdateIsNotWrittenOver(t *testing.T) {
	ctx := context.Background()
	from := files{"a": plain("one"), "l": link("one"), "z": plain("one")}
	to := files{"a": plain("two"), "l": link("two"), isNew: plain("two"), dNew: plain("two"), "z": plain("two")}
	for _, tc := range []struct {
		name     string
		do       func(r *repo)
		inTheWay string
		left     files
	}{
		{"it writes a file", func(r *repo) { r.write(files{"a": plain("ONE")}) }, "a", from.but(files{"a": plain("ONE")})},
		{"it replaces a file", func(r *repo) {
			r.write(files{"mine": plain("ONE")})
			if err := os.Rename(r.at("mine"), r.at("a")); err != nil {
				r.t.Fatal(err)
			}
		}, "a", from.but(files{"a": plain("ONE")})},
		{"it removes a file", func(r *repo) { r.remove("a") }, "a", files{"l": link("one"), "z": plain("one")}},
		{"it makes a file executable", func(r *repo) { r.write(files{"a": program("one")}) }, "a", from.but(files{"a": program("one")})},
		{"it puts a directory in the place of a file", func(r *repo) { r.remove("a"); r.write(files{aMine: plain("mine")}) }, "a",
			files{aMine: plain("mine"), "l": link("one"), "z": plain("one")}},
		{"it changes a link", func(r *repo) { r.write(files{"l": link("mine")}) }, "l", from.but(files{"l": link("mine")})},
		{"it makes a file where a new one comes", func(r *repo) { r.write(files{isNew: plain("mine")}) }, isNew, from.but(files{isNew: plain("mine")})},
		{"it makes a directory where a new file comes", func(r *repo) { r.write(files{"new/mine": plain("mine")}) }, "new",
			from.but(files{"new/mine": plain("mine")})},
		{"it makes a file where a new directory comes", func(r *repo) { r.write(files{"d": plain("mine")}) }, "d", from.but(files{"d": plain("mine")})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(from), r.tree(to)
			r.start(before)
			held := r.HoldFiles(1)
			r.settings.Git = held.Binary
			f := r.files()
			put := make(chan error, 1)
			go func() { put <- f.Put(ctx, before, after) }()
			held.WaitHeld()
			tc.do(r)
			held.Release()

			var inTheWay *place.InTheWay
			if err := <-put; !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{tc.inTheWay}) {
				t.Errorf("Put gave %v, want %s in the way", err, tc.inTheWay)
			}
			if _, err := f.Back(ctx, before, after); err != nil {
				t.Fatal(err)
			}
			r.has(tc.left)
		})
	}
}

// The files of a group are looked at first and get their names later. When the application puts another directory in the place of theirs
// meanwhile, they do not go into the one that it has put away.
func TestAnUpdateDoesNotGoIntoADirectoryThatTheApplicationHasPutAway(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		from, to files
		inTheWay string
	}{
		"a file that changes": {files{dA: plain("one"), "z": plain("one")}, files{dA: plain("two"), "z": plain("one")}, dA},
		"a file that is new":  {files{dA: plain("one"), "z": plain("one")}, files{dA: plain("one"), dNew: plain("two"), "z": plain("one")}, dNew},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(tc.from), r.tree(tc.to)
			r.start(before)
			held := r.HoldFiles(1)
			r.settings.Git = held.Binary
			f := r.files()
			put := make(chan error, 1)
			go func() { put <- f.Put(ctx, before, after) }()
			held.WaitHeld()
			r.write(files{"next/a": plain("one"), "next/mine": plain("mine")})
			if err := errors.Join(os.Rename(r.at("d"), r.at("away")), os.Rename(r.at("next"), r.at("d"))); err != nil {
				t.Fatal(err)
			}
			held.Release()

			var inTheWay *place.InTheWay
			if err := <-put; !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{tc.inTheWay}) {
				t.Errorf("Put gave %v, want %s in the way", err, tc.inTheWay)
			}
			r.has(files{"away/a": plain("one"), dA: plain("one"), dMine: plain("mine"), "z": plain("one")})
		})
	}
}

// An application that saves a file again as it is has not changed it, and an update does not wait for it.
func TestAFileThatIsSavedAgainAsItIsIsNotInTheWay(t *testing.T) {
	ctx := context.Background()
	for name, again := range map[string]func(r *repo) error{
		"written": func(r *repo) error { r.write(files{"a": plain("one")}); return nil },
		"replaced": func(r *repo) error {
			r.write(files{"mine": plain("one")})
			return os.Rename(r.at("mine"), r.at("a"))
		},
		"given another time": func(r *repo) error { return os.Chtimes(r.at("a"), time.Time{}, time.Now().Add(-time.Hour)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(files{"a": plain("one"), "b": plain("one")}), r.tree(files{"a": plain("two"), "b": plain("two")})
			r.start(before)
			held := r.HoldFiles(1)
			r.settings.Git = held.Binary
			f := r.files()
			put := make(chan error, 1)
			go func() { put <- f.Put(ctx, before, after) }()
			held.WaitHeld()
			if err := again(r); err != nil {
				t.Fatal(err)
			}
			held.Release()
			if err := <-put; err != nil {
				t.Errorf("Put gave %v", err)
			}
			r.has(files{"a": plain("two"), "b": plain("two")})
		})
	}
}

// What cannot be looked at, or not be written, is left to the application when an update is undone. The rest is put back all the same.
func TestABackGoesOnPastAFileThatItCannotReachOrWrite(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads and writes everywhere")
	}
	ctx := context.Background()
	from := files{"a": plain("one"), dB: plain("one"), eF: plain("one"), "z": plain("one")}
	to := files{"a": plain("two"), dB: plain("two"), eF: plain("two"), eG: plain("two"), "z": plain("two")}
	for name, tc := range map[string]struct {
		at   string
		mode os.FileMode
		kept []string
		left files
	}{
		"a file that it cannot read":            {dB, 0, []string{dB}, from.but(files{dB: plain("two")})},
		"a directory that it cannot look into":  {"e", 0, []string{eF, eG}, from.but(files{eF: plain("two"), eG: plain("two")})},
		"a directory that it cannot write into": {"e", 0o555, []string{eF, eG}, from.but(files{eF: plain("two"), eG: plain("two")})},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(from), r.tree(to)
			f := r.files()
			r.start(before)
			if err := f.Put(ctx, before, after); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(r.at(tc.at))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(r.at(tc.at), tc.mode); err != nil {
				t.Fatal(err)
			}
			did, err := f.Back(ctx, before, after)
			if err := os.Chmod(r.at(tc.at), info.Mode()); err != nil {
				t.Fatal(err)
			}
			slices.Sort(did.Kept)
			if err != nil || !slices.Equal(did.Kept, tc.kept) {
				t.Errorf("Back gave %+v, %v, want %v kept", did, err, tc.kept)
			}
			r.has(tc.left)
		})
	}
}

// A file that the agent cannot read may be anything, so it is not written over, and it is named.
func TestAFileThatCannotBeReadIsInTheWay(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everywhere")
	}
	ctx := context.Background()
	r := newRepo(t)
	from, to := r.tree(files{"a": plain("one"), "b": plain("one")}), r.tree(files{"a": plain("two"), "b": plain("two")})
	r.start(from)
	if err := os.Chmod(r.at("b"), 0); err != nil {
		t.Fatal(err)
	}
	var inTheWay *place.InTheWay
	if err := r.files().Check(ctx, from, to); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, []string{"b"}) {
		t.Errorf("Check gave %v, want b in the way", err)
	}
}

// Git can hold a file with a name that is longer than a volume takes. An update with one is refused before anything is written, and one that
// a release began, which did not look, is undone.
func TestAFileWithANameThatIsTooLong(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	have := files{"a": plain("one")}
	from, to := r.tree(have), r.tree(files{"a": plain("two"), strings.Repeat("n", 300): plain("two")})
	r.write(have)
	f := r.files()
	if err := f.Check(ctx, from, to); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Errorf("Check gave %v", err)
	}
	r.write(files{"a": plain("two")})
	if did, err := f.Back(ctx, from, to); err != nil || did.Restored != 1 || len(did.Kept) > 0 {
		t.Errorf("Back gave %+v, %v", did, err)
	}
	r.has(have)
}

// A program that reads a file while updates come and go has the whole of one of them each time.
func TestAReaderHasTheWholeOfAFile(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	one, two := strings.Repeat("1", 3<<20), strings.Repeat("2", 5<<20)
	from, to := r.tree(files{"a": plain(one)}), r.tree(files{"a": plain(two)})
	f := r.files()
	r.start(from)
	stop, read := make(chan struct{}), make(chan int)
	go func() {
		reads := 0
		defer func() { read <- reads }()
		for {
			select {
			case <-stop:
				return
			default:
			}
			content, err := os.ReadFile(r.at("a"))
			if err != nil || string(content) != one && string(content) != two {
				t.Errorf("a reader has %d bytes that are neither file (%v)", len(content), err)
				return
			}
			reads++
		}
	}()
	for range 15 {
		if err := errors.Join(f.Put(ctx, from, to), f.Put(ctx, to, from)); err != nil {
			t.Error(err)
			break
		}
	}
	close(stop)
	if reads := <-read; reads < 10 {
		t.Errorf("the file was read %d times only", reads)
	}
}

// A commit that Git cannot give whole changes no file of the group, and leaves nothing beside them.
func TestAnUpdateThatGitDoesNotGiveWholeLeavesTheFilesAsTheyAre(t *testing.T) {
	ctx := context.Background()
	from := files{"a": plain("one"), "b": plain("one"), "c": plain("one")}
	to := files{"a": plain("two"), "b": plain("another"), "c": plain("two"), dNew: plain("two")}
	for _, tc := range []struct {
		name, script string
	}{
		{"a file is missing", ""},
		{"another content", `while read id; do printf '%s blob 4\nevil\n' "$id"; done; exit 0`},
		{"an end in the middle", `read id; printf '%s blob 1000\nand no more' "$id"; exit 1`},
		{"an end in the middle that Git takes for the end", `read id; printf '%s blob 1000\nand no more' "$id"; exit 0`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo(t)
			before, after := r.tree(from), r.tree(to)
			r.start(before)
			if tc.script == "" {
				id := r.InCheckout(r.l, "rev-parse", after+":b")
				if err := os.Remove(filepath.Join(r.l.GitDir, "objects", id[:2], id[2:])); err != nil {
					t.Fatal(err)
				}
			} else {
				stand := filepath.Join(r.Claim, "git")
				script := "#!/bin/sh\nfor arg in \"$@\"; do if [ \"$arg\" = --batch ]; then " + tc.script + "; fi; done\nexec " + r.settings.Git + " \"$@\"\n"
				gittest.WriteProgram(t, stand, script)
				r.settings.Git = stand
			}
			err := r.files().Put(ctx, before, after)
			var inTheWay *place.InTheWay
			if err == nil || errors.As(err, &inTheWay) {
				t.Errorf("Put gave %v", err)
			}
			t.Log(err)
			r.remove("d")
			r.has(from)
		})
	}
}

// A file that cannot be written leaves the ones before it in the group as they are, and says which it is.
func TestAFileThatCannotBeWrittenLeavesTheOthersAsTheyAre(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	ctx := context.Background()
	r := newRepo(t)
	have := files{"a": plain("one"), dB: plain("one")}
	from, to := r.tree(have), r.tree(files{"a": plain("two"), dB: plain("two")})
	f := r.files()
	r.start(from)
	if err := os.Chmod(r.at("d"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(r.at("d"), 0o755) }()
	if err := f.Put(ctx, from, to); !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), dB) {
		t.Errorf("Put gave %v", err)
	}
	r.has(have)
}

// A release before this package had Git write the files in place, so what it left when it was killed is a file cut off, or none.
func TestWhatAnEarlierReleaseWroteInPartIsPutBack(t *testing.T) {
	ctx := context.Background()
	from := files{"a": plain("the old one"), goes: plain("the old one"), "l": link("old"), "p": program("the old one")}
	to := files{"a": plain("the new one"), "l": link("new"), "p": program("the new one"), isNew: plain("the new one"), dNew: plain("the new one")}
	// absent is a file that Git took away to write it again.
	absent := file{}
	for _, tc := range []struct {
		name string
		// has is what the kill left, in the place of the files of from.
		has files
		// kept is what is the application's, with what is there of it after.
		kept files
	}{
		{"nothing was written", files{}, nil},
		{"all was written", to.but(files{goes: absent}), nil},
		{"a file was cut off", files{goes: absent, "a": plain("the n")}, nil},
		{"a file was made and not written", files{goes: absent, "a": plain("")}, nil},
		{"a file was taken away", files{goes: absent, "a": absent}, nil},
		{"a link was taken away", files{goes: absent, "a": plain("the new one"), "l": absent}, nil},
		{"a program was cut off", files{goes: absent, "a": plain("the new one"), "l": link("new"), "p": program("the ne")}, nil},
		{"a new file was cut off", files{goes: absent, "a": plain("the new one"), dNew: plain("the ne")}, nil},
		{"a new file was made and not written", files{goes: absent, dNew: plain("")}, nil},
		{"a new directory was made", files{goes: absent, "d/": {}}, nil},
		{"the application wrote a file", files{goes: absent, "a": plain("mine")}, files{"a": plain("mine")}},
		{"the application wrote a file that was new", files{goes: absent, isNew: plain("mine")}, files{isNew: plain("mine")}},
		{"the application went on with a file", files{goes: absent, "a": plain("the new one and more")}, files{"a": plain("the new one and more")}},
		{"the application made the file that went", files{goes: plain("mine")}, files{goes: plain("mine")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(from), r.tree(to)
			r.start(before)
			for name, left := range tc.has {
				if left == absent && !strings.HasSuffix(name, "/") {
					r.remove(name)
				} else {
					r.write(files{name: left})
				}
			}
			undone, err := r.files(inParts).Back(ctx, before, after)
			if err != nil {
				t.Fatal(err)
			}
			for name := range tc.kept {
				if !slices.Contains(undone.Kept, name) {
					t.Errorf("Back does not name %s, and says %+v", name, undone)
				}
			}
			if len(undone.Kept) != len(tc.kept) {
				t.Errorf("Back kept %q", undone.Kept)
			}
			want := from.but(tc.kept)
			if _, made := tc.has["d/"]; made {
				// Nothing tells it from one that the application made, and Git takes no notice of it.
				want["d/"] = file{}
			}
			r.has(want)
		})
	}
}

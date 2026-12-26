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

package pull

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/agent/gittest"
	"github.com/treebind/treebind/internal/agent/sqlite"
)

// leaving makes the updates go on without the files.
func leaving(names ...string) func(*Options) {
	return func(o *Options) { o.Leave = func(path string, _ bool) bool { return slices.Contains(names, path) } }
}

func TestAnUpdateGoesOnWithoutAFileThatItIsToLeave(t *testing.T) {
	for name, tc := range map[string]struct{ inGit, after string }{
		"changed": {aChanged, "M " + fileA},
		"removed": {"", "?? " + fileA},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, subPath, leaving(fileA))
			gittest.Write(t, w.l, fileA, edited)
			tip := w.f.Publish(branchMain, map[string]string{fileA: tc.inGit, fileB: bChanged})

			got, err := w.pull(t)

			if err != nil || got.Outcome != Advanced || !slices.Equal(got.Left, []string{fileA}) {
				t.Fatalf("result = %+v, %v, want Advanced without %s", got, err, fileA)
			}
			if a, b := gittest.Read(t, w.l, fileA), gittest.Read(t, w.l, fileB); a != edited || b != bChanged || w.head() != tip {
				t.Errorf("%s has %q, %s has %q, and the checkout is at %s", fileA, a, fileB, b, w.head())
			}
			// The file is an edit of what the update brought, which a commit takes when it can.
			if dirty := w.dirty(t); dirty != tc.after {
				t.Errorf("the checkout has %q, want %q", dirty, tc.after)
			}
			if got, err := w.pull(t); err != nil || got.Outcome != UpToDate || len(got.Left) > 0 {
				t.Errorf("the next pull gave %+v, %v", got, err)
			}
		})
	}
}

func TestAResolutionGoesOnWithoutAFileThatItIsToLeave(t *testing.T) {
	for _, policy := range []Policy{FollowRemote, FollowLocal} {
		t.Run(string(policy), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, subPath, leaving(fileA), resolving(policy))
			w.local(t, map[string]string{fileB: mine})
			gittest.Write(t, w.l, fileA, edited)
			w.f.Publish(branchMain, map[string]string{fileA: aChanged, fileB: bChanged})

			got, err := w.pull(t)

			if err != nil || got.Outcome != Resolved || !slices.Equal(got.Left, []string{fileA}) {
				t.Fatalf("result = %+v, %v, want Resolved without %s", got, err, fileA)
			}
			if a := gittest.Read(t, w.l, fileA); a != edited {
				t.Errorf("%s has %q, want what the application wrote", fileA, a)
			}
			if committed, _ := w.inTree(w.head(), fileA); committed+"\n" != aChanged {
				t.Errorf("the commit has %q for %s, want what the repository has", committed, fileA)
			}
		})
	}
}

// A database that an application has open is waited for at two pulls.
func TestTheThirdPullGoesOnWithoutADatabaseInUse(t *testing.T) {
	const name, beside = "app.db", "app.db-wal"
	first, second, third := sqlite.Header+"one\n", sqlite.Header+"two\n", sqlite.Header+"three\n"
	w := newWorld(t, subPath, leaving())
	w.f.Publish(branchMain, map[string]string{name: first})
	if got, err := w.pull(t); err != nil || got.Outcome != Advanced {
		t.Fatalf("result = %+v, %v, want Advanced", got, err)
	}
	gittest.Write(t, w.l, beside, "ahead")
	w.f.Publish(branchMain, map[string]string{name: second, fileB: bChanged})
	for n := range 2 {
		_, err := w.pull(t)
		wantReason(t, err, ReasonBlocked)
		if !strings.Contains(err.Error(), beside+" says that an application has a database open") || gittest.Read(t, w.l, fileB) == bChanged {
			t.Errorf("pull %d gave %v, want it to wait for %s", n+1, err, name)
		}
	}

	got, err := w.pull(t)

	if err != nil || got.Outcome != Advanced || !slices.Equal(got.Left, []string{name}) {
		t.Fatalf("result = %+v, %v, want Advanced without %s", got, err, name)
	}
	if db, b := gittest.Read(t, w.l, name), gittest.Read(t, w.l, fileB); db != first || b != bChanged {
		t.Errorf("the database has %q, and %s has %q", db, fileB, b)
	}
	// The next update finds it still in use, and does not wait again.
	w.f.Publish(branchMain, map[string]string{name: third, fileB: mine})
	if got, err := w.pull(t); err != nil || got.Outcome != Advanced || gittest.Read(t, w.l, name) != first {
		t.Errorf("the next update gave %+v, %v", got, err)
	}
}

// SQLite keeps files beside a database that an application has open, also when nothing is written to it. The next commit would take such a database, and undo with
// that what somebody pushed, so the update waits until it is closed.
func TestAnUpdateWaitsUntilAnApplicationClosesItsDatabase(t *testing.T) {
	const name = "app.db"
	first, second := sqlite.Header+"one\n", sqlite.Header+"two\n"
	w := newWorld(t, subPath, leaving())
	w.f.Publish(branchMain, map[string]string{name: first})
	if got, err := w.pull(t); err != nil || got.Outcome != Advanced {
		t.Fatalf("result = %+v, %v, want Advanced", got, err)
	}
	beside := []string{name + sqlite.WALSuffix, name + sqlite.SHMSuffix}
	for _, file := range beside {
		gittest.Write(t, w.l, file, "")
	}
	w.f.Publish(branchMain, map[string]string{name: second, fileB: bChanged})
	for range 5 {
		_, err := w.pull(t)
		wantReason(t, err, ReasonBlocked)
	}
	if db := gittest.Read(t, w.l, name); db != first {
		t.Fatalf("the database has %q while an application has it open", db)
	}

	for _, file := range beside {
		if err := os.Remove(filepath.Join(w.l.WorkTree, file)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := w.pull(t); err != nil || got.Outcome != Advanced || len(got.Left) > 0 {
		t.Fatalf("result = %+v, %v, want Advanced", got, err)
	}
	if db, b := gittest.Read(t, w.l, name), gittest.Read(t, w.l, fileB); db != second || b != bChanged {
		t.Errorf("the database has %q, and %s has %q, want what the repository has", db, fileB, b)
	}
}

// Somebody who takes a database out of the repository does not want it to be gone from under the application.
func TestADatabaseThatIsOpenStaysWhenTheRepositoryLosesIt(t *testing.T) {
	const name = "app.db"
	files := map[string]string{name: sqlite.Header + "one\n", name + sqlite.WALSuffix: "log\n", name + sqlite.SHMSuffix: "index\n"}
	w := newWorld(t, subPath, leaving())
	w.f.Publish(branchMain, files)
	if got, err := w.pull(t); err != nil || got.Outcome != Advanced {
		t.Fatalf("result = %+v, %v, want Advanced", got, err)
	}
	// This is all that an application changes when it opens the database and reads.
	files[name+sqlite.SHMSuffix] = "another index\n"
	gittest.Write(t, w.l, name+sqlite.SHMSuffix, files[name+sqlite.SHMSuffix])
	gone := map[string]string{fileB: bChanged}
	for file := range files {
		gone[file] = ""
	}
	w.f.Publish(branchMain, gone)

	var got Result
	for n := range 3 {
		var err error
		if got, err = w.pull(t); (err == nil) != (n == 2) {
			t.Fatalf("pull %d gave %+v, %v, want the third to go on", n+1, got, err)
		}
		for file, content := range files {
			if there := gittest.Read(t, w.l, file); there != content {
				t.Errorf("after pull %d %s has %q, want %q", n+1, file, there, content)
			}
		}
	}
	if want := slices.Sorted(maps.Keys(files)); !slices.Equal(got.Left, want) || gittest.Read(t, w.l, fileB) != bChanged {
		t.Errorf("the update left %v, want %v and the others put in place", got.Left, want)
	}
}

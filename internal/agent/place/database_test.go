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
	"slices"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/agent/place"
	"github.com/treebind/treebind/internal/agent/sqlite"
)

// The files of a database, in a directory, in the order of their paths.
const (
	theDB      = "d/app.db"
	theJournal = theDB + sqlite.JournalSuffix
	theSHM     = theDB + sqlite.SHMSuffix
	theWAL     = theDB + sqlite.WALSuffix
)

// db is a SQLite database with the content.
func db(content string) file { return plain(sqlite.Header + content) }

// leavesNothing lets an update go on only without what the package itself says can be left.
func leavesNothing(o *place.Options) { o.Leave = func(string, bool) bool { return false } }

// blocked fails the test unless the error says that these files are in the way.
func blocked(t *testing.T, what string, err error, want ...string) {
	t.Helper()
	var inTheWay *place.InTheWay
	if !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Paths, want) {
		t.Errorf("%s gave %v, want %s in the way", what, err, strings.Join(want, ", "))
	}
}

// What an application has written to a database can be in the files beside it, and they make another database that comes in its place a broken one. So one that is
// open is in the way also when it is as Git had it, and also when nothing was written beside it yet: SQLite would write there what goes on top of the old one.
func TestADatabaseThatIsOpenIsNotReplaced(t *testing.T) {
	ctx := context.Background()
	inWAL := files{theWAL: plain("ahead"), theSHM: plain("index")}
	ofGit := files{theDB: db("one"), theSHM: plain("of Git"), theWAL: plain("of Git")}
	another := files{theDB: db("two"), theSHM: plain("too"), theWAL: plain("too")}
	all := []string{theDB, theSHM, theWAL}
	for name, tc := range map[string]struct {
		from, to, mine files
		inTheWay       []string
		says           string
	}{
		"with a write-ahead log": {files{theDB: db("one")}, files{theDB: db("two")}, inWAL, []string{theDB}, theWAL},
		"with a write-ahead log that has nothing in it": {files{theDB: db("one")}, files{theDB: db("two")},
			files{theWAL: plain(""), theSHM: plain("index")}, []string{theDB}, theWAL},
		"with only the index of a log": {files{theDB: db("one")}, files{theDB: db("two")}, files{theSHM: plain("index")}, []string{theDB}, theSHM},
		"with the journal of a transaction": {files{theDB: db("one")}, files{theDB: db("two")}, files{theJournal: plain("hot")},
			[]string{theDB}, theJournal},
		"that Git removes":                       {files{theDB: db("one")}, files{}, inWAL, []string{theDB}, theWAL},
		"that Git has with the files beside it":  {ofGit, another, inWAL, all, theWAL},
		"of which only the index is another one": {ofGit, another, files{theSHM: plain("index")}, all, theSHM},
		"that Git removes with the files beside it, of which only the index is another one": {ofGit, files{}, files{theSHM: plain("index")}, all, theSHM},
		"of which Git changes a file beside it, which is as Git had it": {
			files{theDB: db("one"), theSHM: plain("of Git")}, files{theDB: db("one"), theSHM: plain("too")}, files{theWAL: plain("ahead")},
			[]string{theSHM}, theWAL,
		},
		"beside which Git adds a file": {
			files{theDB: db("one")}, files{theDB: db("one"), theWAL: plain("too")}, files{theJournal: plain("hot")}, []string{theWAL}, theJournal,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			more := files{"z": plain("one")}
			before, after := r.tree(tc.from.but(more)), r.tree(tc.to.but(files{"z": plain("two")}))
			r.start(before)
			r.write(tc.mine)
			f := r.files()

			err := f.Check(ctx, before, after)
			blocked(t, "Check", err, tc.inTheWay...)
			if found, ok := errors.AsType[*place.InTheWay](err); !ok || !slices.Equal(found.Open, []string{tc.says}) {
				t.Errorf("Check gave %+v, want it to say that %s tells that the database is open", found, tc.says)
			}
			var inTheWay *place.InTheWay
			if err := f.Put(ctx, before, after); !errors.As(err, &inTheWay) || !slices.Equal(inTheWay.Open, []string{tc.says}) {
				t.Errorf("Put gave %v, want the database in the way", err)
			}
			if _, err := f.Back(ctx, before, after); err != nil {
				t.Fatal(err)
			}
			r.has(tc.from.but(more).but(tc.mine))
		})
	}
}

// A repository can hold the files beside a database too, from somebody who committed the directory of an application that ran. Where nobody has touched
// them no application uses the database.
func TestADatabaseIsReplacedWithItsFilesFromGit(t *testing.T) {
	ctx := context.Background()
	from := files{theDB: db("one"), theSHM: plain("index"), theWAL: plain("ahead")}
	for name, to := range map[string]files{
		"all of them change":              {theDB: db("two"), theSHM: plain("another"), theWAL: plain("another")},
		"only the database changes":       from.but(files{theDB: db("two")}),
		"only the log changes":            from.but(files{theWAL: plain("another")}),
		"the files beside it are removed": {theDB: db("two")},
		"all of them are removed":         {"z": plain("two")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(from), r.tree(to)
			r.start(before)
			f := r.files()

			if err := errors.Join(f.Check(ctx, before, after), f.Put(ctx, before, after)); err != nil {
				t.Fatal(err)
			}
			r.has(to)
			if did, err := f.Back(ctx, before, after); err != nil || len(did.Kept) > 0 {
				t.Errorf("Back gave %+v, %v", did, err)
			}
			r.has(from)
		})
	}
}

// SQLite removes the files beside a database when it is closed, and with journal_mode=PERSIST it writes zeroes over the journal. Nothing is in them then, so what
// Git has takes their place.
func TestADatabaseThatWasClosedIsReplacedWithItsFilesFromGit(t *testing.T) {
	ctx := context.Background()
	cold := files{theJournal: plain(strings.Repeat("\x00", 100))}
	for name, tc := range map[string]struct {
		from, to, mine files
		gone           []string
	}{
		"which are gone": {files{theDB: db("one"), theSHM: plain("one"), theWAL: plain("")},
			files{theDB: db("two"), theSHM: plain("two"), theWAL: plain("two")}, nil, []string{theSHM, theWAL}},
		"which has a journal of zeroes": {files{theDB: db("one"), theJournal: plain("one")}, files{theDB: db("two"), theJournal: plain("two")}, cold, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(tc.from), r.tree(tc.to)
			r.start(before)
			r.write(tc.mine)
			for _, name := range tc.gone {
				r.remove(name)
			}
			f := r.files()
			if err := errors.Join(f.Check(ctx, before, after), f.Put(ctx, before, after)); err != nil {
				t.Fatal(err)
			}
			r.has(tc.to)
		})
	}
}

// Only what SQLite wrote is a database, whatever it is called, and only what is beside it says that it is open.
func TestAFileThatOnlyHasTheNameOfADatabaseIsReplaced(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct{ from, to, mine files }{
		"a text with a log beside it":   {files{theDB: plain("one")}, files{theDB: plain("two")}, files{theWAL: plain("mine")}},
		"a file with the name of a log": {files{theWAL: plain("one")}, files{theWAL: plain("two")}, files{theDB: plain("mine")}},
		"a new file beside one with the name of a log": {files{"a": plain("one")}, files{"a": plain("one"), theDB: db("two")},
			files{theWAL: plain("mine")}},
		"a database that is closed": {files{theDB: db("one")}, files{theDB: db("two")}, files{theJournal: plain(strings.Repeat("\x00", 100))}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			before, after := r.tree(tc.from), r.tree(tc.to)
			r.start(before)
			r.write(tc.mine)
			f := r.files()
			if err := errors.Join(f.Check(ctx, before, after), f.Put(ctx, before, after)); err != nil {
				t.Fatal(err)
			}
			r.has(tc.to.but(tc.mine))
		})
	}
}

// Somebody can remove a database and forget its log. SQLite would read that with the database that comes from Git.
func TestADatabaseDoesNotComeBesideTheLogOfAnother(t *testing.T) {
	ctx := context.Background()
	for name, log := range map[string]files{
		"a write-ahead log": {theWAL: plain("\x37\x7f\x06\x82ahead")},
		"a journal":         {theJournal: plain("\xd9\xd5\x05\xf9\x20\xa1\x63\xd7hot")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := files{"a": plain("one")}
			before, after := r.tree(from), r.tree(files{"a": plain("two"), theDB: db("two")})
			r.start(before)
			r.write(log)
			f := r.files(leavesNothing)
			for range 5 {
				err := f.Check(ctx, before, after)
				blocked(t, "Check", err, theDB)
				if found, ok := errors.AsType[*place.InTheWay](err); !ok || len(found.Open) != 1 || log[found.Open[0]].content == "" {
					t.Errorf("Check gave %+v, want it to name the log", found)
				}
			}
			r.has(from.but(log))
		})
	}
}

// An application can open a database after the agent has looked at it, and before the new one gets its name.
func TestADatabaseThatIsOpenedDuringAnUpdateIsNotReplaced(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := files{"a": plain("one"), theDB: db("one")}
	before, after := r.tree(from), r.tree(files{"a": plain("two"), theDB: db("two")})
	r.start(before)
	held := r.HoldFiles(1)
	r.settings.Git = held.Binary
	f := r.files()
	put := make(chan error, 1)
	go func() { put <- f.Put(ctx, before, after) }()
	held.WaitHeld()
	mine := files{theWAL: plain("")}
	r.write(mine)
	held.Release()

	err := <-put
	blocked(t, "Put", err, theDB)
	if found, ok := errors.AsType[*place.InTheWay](err); !ok || !slices.Equal(found.Open, []string{theWAL}) {
		t.Errorf("Put gave %+v, want it to say that the database is open", found)
	}
	if _, err := f.Back(ctx, before, after); err != nil {
		t.Fatal(err)
	}
	r.has(from.but(mine))
}

// The new database is the one that the application has opened by then, so it is not torn from it either.
func TestAnUndoDoesNotReplaceADatabaseThatIsOpen(t *testing.T) {
	ctx := context.Background()
	for name, mine := range map[string]files{"with a log": {theWAL: plain("ahead")}, "with an index": {theSHM: plain("index")}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := files{"a": plain("one"), theDB: db("one"), theSHM: plain("one"), theWAL: plain("one")}
			to := files{"a": plain("two"), theDB: db("two"), theSHM: plain("two"), theWAL: plain("two")}
			before, after := r.tree(from), r.tree(to)
			r.start(before)
			f := r.files()
			if err := f.Put(ctx, before, after); err != nil {
				t.Fatal(err)
			}
			r.write(mine)

			did, err := f.Back(ctx, before, after)
			if err != nil || !slices.Equal(did.Kept, []string{theDB, theSHM, theWAL}) {
				t.Errorf("Back gave %+v, %v, want the database kept with the files beside it", did, err)
			}
			r.has(to.but(mine).but(files{"a": plain("one")}))
		})
	}
}

// An application that is running can have its database open for good, and one that writes a transaction is done in a moment.
func TestAnUpdateGoesOnWithoutADatabaseThatThreeChecksFoundInUse(t *testing.T) {
	ctx := context.Background()
	ofGit := files{theDB: db("one"), theSHM: plain("of Git"), theWAL: plain("of Git")}
	another := files{theDB: db("two"), theSHM: plain("too"), theWAL: plain("too")}
	inWAL, onlyOpen := files{theWAL: plain("ahead"), theSHM: plain("index")}, files{theWAL: plain(""), theSHM: plain("index")}
	all := []string{theDB, theSHM, theWAL}
	for name, tc := range map[string]struct {
		from, to, mine files
		left           []string
	}{
		"which Git has with the files beside it":         {ofGit, another, inWAL, all},
		"of which only the index is another one":         {ofGit, another, files{theSHM: plain("index")}, all},
		"beside which Git adds the files of another one": {files{theDB: db("one")}, another, inWAL, all},
		"which Git removes":                              {files{theDB: db("one")}, files{}, inWAL, []string{theDB}},
		// Nothing is to be written to it, so the next commit could take it. That is no reason to take it away from an application that has it open.
		"which Git removes and that is only open":                                            {files{theDB: db("one")}, files{}, onlyOpen, []string{theDB}},
		"which Git removes with the files beside it, of which only the index is another one": {ofGit, files{}, files{theSHM: plain("index")}, all},
		"beside which Git removes the files, and that is only open":                          {ofGit, files{theDB: db("one")}, onlyOpen, []string{theSHM, theWAL}},
		"beside which Git adds a file, and that is only open": {files{theDB: db("one")}, files{theDB: db("one"), theWAL: plain("too")}, onlyOpen,
			[]string{theWAL}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := tc.from.but(files{"a": plain("one")})
			before, after := r.tree(from), r.tree(tc.to.but(files{"a": plain("two")}))
			r.start(before)
			r.write(tc.mine)
			f := r.files(leavesNothing)

			blocked(t, "the first Check", f.Check(ctx, before, after), tc.left...)
			blocked(t, "the second Check", f.Check(ctx, before, after), tc.left...)
			if err := errors.Join(f.Check(ctx, before, after), f.Put(ctx, before, after)); err != nil {
				t.Fatal(err)
			}
			if got := f.Left(); !slices.Equal(got, tc.left) {
				t.Errorf("Left gave %v, want %v", got, tc.left)
			}
			r.has(from.but(tc.mine).but(files{"a": plain("two")}))

			// The next update does not wait for it again.
			next := r.tree(tc.to.but(files{"a": plain("three")}))
			if err := errors.Join(f.Check(ctx, after, next), f.Put(ctx, after, next)); err != nil {
				t.Errorf("the next update gave %v", err)
			}
			r.has(from.but(tc.mine).but(files{"a": plain("three")}))
		})
	}
}

// The next commit would take a database that is open and has nothing to be written, and would undo with that what somebody pushed. So the update waits until the
// application closes it, or has something of its own.
func TestAnUpdateWaitsForAnOpenDatabaseThatTheNextCommitWouldTake(t *testing.T) {
	ctx := context.Background()
	for name, mine := range map[string]files{
		"which is as Git had it":            {theWAL: plain(""), theSHM: plain("index")},
		"which the application has changed": {theDB: db("mine"), theWAL: plain(""), theSHM: plain("index")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := files{"a": plain("one"), theDB: db("one")}
			before, after := r.tree(from), r.tree(files{"a": plain("two"), theDB: db("two")})
			r.start(before)
			r.write(mine)
			f := r.files(leavesNothing)
			for range 5 {
				blocked(t, "Check", f.Check(ctx, before, after), theDB)
			}
			r.has(from.but(mine))

			r.write(files{theWAL: plain("ahead")})
			if err := errors.Join(f.Check(ctx, before, after), f.Put(ctx, before, after)); err != nil {
				t.Errorf("the update gave %v once the application had written", err)
			}
			r.has(from.but(mine).but(files{"a": plain("two"), theWAL: plain("ahead")}))
		})
	}
}

// A database that is left out of the commits, or that is written all the time, is not waited for. The files that Git has beside it are those of another one.
func TestTheFilesBesideADatabaseThatIsLeftAreLeftWithIt(t *testing.T) {
	ctx := context.Background()
	hot := files{theJournal: plain("hot")}
	for name, tc := range map[string]struct {
		from, to files
		left     []string
	}{
		"when they come with it": {files{theDB: db("one")}, files{theDB: db("two"), theSHM: plain("too"), theWAL: plain("too")},
			[]string{theDB, theSHM, theWAL}},
		"when only they come": {files{theDB: db("one")}, files{theDB: db("one"), theSHM: plain("too"), theWAL: plain("too")}, []string{theSHM, theWAL}},
		"when they go":        {files{theDB: db("one"), theSHM: plain("one")}, files{theDB: db("two")}, []string{theDB, theSHM}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := tc.from.but(files{"a": plain("one")})
			before, after := r.tree(from), r.tree(tc.to.but(files{"a": plain("two")}))
			r.start(before)
			mine := files{theDB: db("mine")}
			r.write(mine)
			f := r.files(func(o *place.Options) { o.Leave = func(path string, inGit bool) bool { return path == theDB && inGit } })
			if err := f.Check(ctx, before, after); err != nil {
				t.Fatal(err)
			}

			// A transaction can begin at any time, and is no reason to undo the update.
			r.write(hot)
			if err := f.Put(ctx, before, after); err != nil {
				t.Fatal(err)
			}
			if got := f.Left(); !slices.Equal(got, tc.left) {
				t.Errorf("Left gave %v, want %v", got, tc.left)
			}
			has := from.but(mine).but(hot).but(files{"a": plain("two")})
			r.has(has)
			if err := f.Check(ctx, after, before); err != nil {
				t.Errorf("Check gave %v for the way back", err)
			}
			if did, err := f.Back(ctx, before, after); err != nil || did.Restored != 1 {
				t.Errorf("Back gave %+v, %v, want only a put back", did, err)
			}
			r.has(has.but(files{"a": plain("one")}))
		})
	}
}

// The application has closed the database, and what it wrote is an edit that a commit takes. What Git has beside the database is not for that one.
func TestAFileDoesNotComeBesideADatabaseWithAnEdit(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := files{theDB: db("one"), theWAL: plain("one")}
	before, after := r.tree(from), r.tree(from.but(files{theWAL: plain("two")}))
	r.start(before)
	r.write(files{theDB: db("mine")})
	r.remove(theWAL)
	f := r.files(leavesNothing)
	for range 5 {
		blocked(t, "Check", f.Check(ctx, before, after), theWAL)
	}
	r.has(files{theDB: db("mine")})
}

// A link is none of the files that SQLite keeps, so it is a file of the application like any other.
func TestALinkInThePlaceOfAFileBesideADatabaseIsNotReplaced(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := files{theDB: db("one"), theWAL: plain("one")}
	before, after := r.tree(from), r.tree(files{theDB: db("two"), theWAL: plain("two")})
	r.start(before)
	mine := files{theWAL: link("elsewhere")}
	r.write(mine)
	f := r.files(leavesNothing)
	blocked(t, "Check", f.Check(ctx, before, after), theWAL)
	r.has(from.but(mine))
}

// What is in the way is named, and not what the update goes on without.
func TestOnlyADatabaseThatIsWaitedForIsNamedAsOpen(t *testing.T) {
	ctx := context.Background()
	const other = "other.db"
	r := newRepo(t)
	from := files{theDB: db("one"), other: db("one")}
	before, after := r.tree(from), r.tree(files{theDB: db("two"), other: db("two")})
	r.start(before)
	r.write(files{theWAL: plain("ahead"), other + sqlite.WALSuffix: plain("ahead")})
	f := r.files(func(o *place.Options) { o.Leave = func(path string, _ bool) bool { return path == theDB } })

	err := f.Check(ctx, before, after)
	blocked(t, "Check", err, other)
	if found, ok := errors.AsType[*place.InTheWay](err); !ok || !slices.Equal(found.Open, []string{other + sqlite.WALSuffix}) {
		t.Errorf("Check gave %+v, want only the log of %s", found, other)
	}
}

func TestTheChecksOfADatabaseInUseAreCountedInARow(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	from := files{"a": plain("one"), theDB: db("one")}
	before, after := r.tree(from), r.tree(files{"a": plain("two"), theDB: db("two")})
	r.start(before)
	f := r.files(leavesNothing)
	for i, inUse := range []bool{true, true, false, true, true} {
		if inUse {
			r.write(files{theWAL: plain("ahead")})
			blocked(t, "a Check", f.Check(ctx, before, after), theDB)
		} else {
			r.remove(theWAL)
			if err := f.Check(ctx, before, after); err != nil {
				t.Errorf("Check %d gave %v", i, err)
			}
		}
	}
	if err := f.Check(ctx, before, after); err != nil || !slices.Equal(f.Left(), []string{theDB}) {
		t.Errorf("the third Check in a row gave %v, and left %v", err, f.Left())
	}
}

// Without the commits of the application nothing says that a database is not to be waited for.
func TestAnUpdateWaitsForADatabaseInUseWhenNothingIsToBeLeft(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	before, after := r.tree(files{theDB: db("one")}), r.tree(files{theDB: db("two")})
	r.start(before)
	r.write(files{theWAL: plain("ahead")})
	f := r.files()
	for range 5 {
		blocked(t, "Check", f.Check(ctx, before, after), theDB)
	}
}

// After the update it would be a file of the branch, and a database that a .gitignore hides would be committed once it is closed.
func TestADatabaseThatGitDoesNotHaveIsNotLeft(t *testing.T) {
	ctx := context.Background()
	for name, comes := range map[string]string{"and that it adds": theDB, "and beside which it adds a file": theWAL} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			from := files{"a": plain("one")}
			before, after := r.tree(from), r.tree(files{"a": plain("two"), comes: db("two")})
			r.start(before)
			mine := files{theDB: db("mine"), theWAL: plain("ahead")}
			r.write(mine)
			f := r.files(leavesNothing)
			for range 5 {
				blocked(t, "Check", f.Check(ctx, before, after), comes)
			}
			r.has(from.but(mine))
		})
	}
}

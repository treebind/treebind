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
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/agent/checkout"
	"github.com/treebind/treebind/internal/agent/git"
	"github.com/treebind/treebind/internal/agent/gittest"
	"github.com/treebind/treebind/internal/agent/layout"
)

// What is done about a file that a cut-off update changed, for each state that the file can be in. An update of this agent leaves
// a file whole, as it was or as the update has it (internal/agent/place). One of a release up to v0.1.0-beta.2 had Git write the
// files in place, which leaves a part of one, and none for a moment, and an agent that starts after an upgrade finds its journal.
// The states are put in place by hand. The checkout, the repair and the pull that follows are real, on a real repository.

// The names of the states of a file, and what the note says of them.
const (
	stateAsItWas   = "as it was"
	stateStart     = "the start of the one the update has"
	stateAsUpdate  = "as the update has it"
	stateEmpty     = "empty"
	stateNotThere  = "not there"
	noteOnePutBack = "1 file(s) put back"
	nonePutBack    = "0 file(s) put back"
	noteLeft       = "are left as they are"
	noteOneRemoved = "1 removed"
	newLonger      = "new, longer\n"
	// The subcommands that list what an update changes, and that give the contents of files.
	listsChanges  = "diff-tree"
	givesContents = "cat-file"
)

const (
	longA     = "a2, a line that is longer than the one before\n"
	prefixA   = "a2, a line"
	newDFile  = "d, a file that the update adds\n"
	oldDFile  = "d, as the application had it\n"
	elsewhere = "target.txt"
	// A blob that is longer than what a Runner with the small limit of the tests holds of an output.
	bigBlob  = 2048
	bigLimit = 512
)

// ofARelease writes the journal of an update as releases up to v0.1.0-beta.2 did, whose Git wrote the files.
func ofARelease(p *Puller, from, to string) error {
	return os.WriteFile(filepath.Join(p.o.Layout.StateDir, journalName),
		[]byte(`{"version":1,"from":"`+from+`","to":"`+to+"\"}\n"), 0o600)
}

// ofThisAgent writes it as the pull does.
func ofThisAgent(p *Puller, from, to string) error { return p.writeJournal(from, to) }

// plantedUpdate makes a checkout, publishes the update, fetches its commit as the pull that began it did, and writes the
// journal of a release that had Git write the files, so that the work tree can be put in a state by hand.
func plantedUpdate(t *testing.T, files map[string]string, publish func(f *gittest.Fixture) string, change ...func(*Options)) *cut {
	t.Helper()
	return planted(t, ofARelease, files, publish, change...)
}

func planted(t *testing.T, journal func(p *Puller, from, to string) error, files map[string]string,
	publish func(f *gittest.Fixture) string, change ...func(*Options)) *cut {
	t.Helper()
	w := newWorldOf(t, subPath, files, change...)
	from := w.head()
	to := publish(w.f)
	w.f.InCheckout(w.l, "fetch", "--quiet", "--no-tags", "--", w.f.Bare, "+refs/heads/main:refs/remotes/origin/main")
	if err := journal(w.puller, from, to); err != nil {
		t.Fatal(err)
	}
	return &cut{world: w, from: from, to: to}
}

func put(t *testing.T, l layout.Layout, name, content string) {
	t.Helper()
	gittest.Write(t, l, name, content)
}

func plantLink(t *testing.T, l layout.Layout, name, target string) {
	t.Helper()
	path := filepath.Join(l.WorkTree, name)
	_ = os.Remove(path)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func drop(t *testing.T, l layout.Layout, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(l.WorkTree, name)); err != nil {
		t.Fatal(err)
	}
}

// stateCase is one state of one file of the update.
type stateCase struct {
	name string
	// plant puts the work tree in the state.
	plant func(t *testing.T, l layout.Layout)
	// want is the file after the repair: its content, or "" when it is not there, or "->target" for a link.
	want string
	// noted is what the note says of it, and notNoted what it does not say.
	noted, notNoted []string
	// next is what the next pull does: advance, or block.
	blocked bool
}

func runStateCases(t *testing.T, file string, setup func(t *testing.T) *cut, cases []stateCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := setup(t)
			c.plant(t, u.l)

			note, failure := u.puller.repair(context.Background(), u.head())

			if failure != nil {
				t.Fatal(failure)
			}
			if got := observed(u.l, file); got != c.want {
				t.Errorf("%s is %q after the repair, want %q", file, got, c.want)
			}
			for _, want := range c.noted {
				if !strings.Contains(note, want) {
					t.Errorf("note = %q, want it to say %q", note, want)
				}
			}
			for _, not := range c.notNoted {
				if strings.Contains(note, not) {
					t.Errorf("note = %q, want it not to say %q", note, not)
				}
			}
			if journalPresent(u.world) || u.head() != u.from {
				t.Errorf("journal present %v, HEAD %s, want the journal removed and HEAD where it was: a repair applies no update", journalPresent(u.world), u.head())
			}

			got, err := u.pull(t)
			if c.blocked {
				if e := errorOf(t, err, ReasonBlocked); !strings.Contains(e.Message, file) {
					t.Errorf("the pull was refused with %q, want it to name %s", e.Message, file)
				}
				return
			}
			if err != nil || got.Outcome != Advanced || got.To != u.to {
				t.Errorf("pull = %+v, %v, want the update applied", got, err)
			}
		})
	}
}

// observed says what is at the path: the content of a file, "" when there is nothing, and "->target" for a link.
func observed(l layout.Layout, name string) string {
	path := filepath.Join(l.WorkTree, name)
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return ""
	case info.Mode()&os.ModeSymlink != 0:
		target, _ := os.Readlink(path)
		return "->" + target
	}
	data, _ := os.ReadFile(path)
	return string(data)
}

func TestAFileThatTheUpdateChangedIsPutBackWhenItIsTheAgentsOwnAndLeftWhenItIsNot(t *testing.T) {
	setup := func(t *testing.T) *cut {
		return plantedUpdate(t, map[string]string{fileA: oldA, fileB: oldB},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, map[string]string{fileA: longA}) })
	}
	runStateCases(t, fileA, setup, []stateCase{
		{name: stateAsItWas, plant: func(*testing.T, layout.Layout) {}, want: oldA, noted: []string{nonePutBack},
			notNoted: []string{noteLeft}},
		{name: stateAsUpdate, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, longA) }, want: oldA,
			noted: []string{noteOnePutBack}},
		{name: stateStart, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, prefixA) }, want: oldA,
			noted: []string{noteOnePutBack}},
		{name: stateEmpty, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, "") }, want: oldA, noted: []string{noteOnePutBack}},
		{name: stateNotThere, plant: func(t *testing.T, l layout.Layout) { drop(t, l, fileA) }, want: oldA, noted: []string{noteOnePutBack}},
		{name: "an edit of the application", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, edited) }, want: edited,
			noted: []string{nonePutBack, "1 file(s) are left as they are", fileA}, blocked: true},
		{name: "the start of the one that was there", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, "a1") }, want: "a1",
			noted: []string{noteLeft, fileA}, blocked: true},
		{name: "longer than the one the update has", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, longA+"and more\n") },
			want: longA + "and more\n", noted: []string{noteLeft, fileA}, blocked: true},
		{name: "a link, where the commits have a file", plant: func(t *testing.T, l layout.Layout) { plantLink(t, l, fileA, elsewhere) },
			want: "->" + elsewhere, noted: []string{noteLeft, fileA}, blocked: true},
	})
}

// This agent leaves no part of a file, and takes none away: a file that is one, or that is gone, is an edit of the application.
func TestAFileThatThisAgentDoesNotLeaveIsTheApplications(t *testing.T) {
	changed := func(t *testing.T) *cut {
		return planted(t, ofThisAgent, map[string]string{fileA: oldA, fileB: oldB},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, map[string]string{fileA: longA}) })
	}
	runStateCases(t, fileA, changed, []stateCase{
		{name: stateAsItWas, plant: func(*testing.T, layout.Layout) {}, want: oldA, noted: []string{nonePutBack},
			notNoted: []string{noteLeft}},
		{name: stateAsUpdate, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, longA) }, want: oldA,
			noted: []string{noteOnePutBack}, notNoted: []string{noteLeft}},
		{name: stateStart, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, prefixA) }, want: prefixA,
			noted: []string{noteLeft, fileA}, blocked: true},
		{name: stateEmpty, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, "") }, want: "", noted: []string{noteLeft, fileA}, blocked: true},
		{name: stateNotThere, plant: func(t *testing.T, l layout.Layout) { drop(t, l, fileA) }, want: "", noted: []string{noteLeft, fileA}, blocked: true},
	})
	added := func(t *testing.T) *cut {
		return planted(t, ofThisAgent, map[string]string{fileA: oldA},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, map[string]string{fileD: newDFile}) })
	}
	runStateCases(t, fileD, added, []stateCase{
		{name: "added and " + stateAsUpdate, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileD, newDFile) }, want: "",
			noted: []string{noteOneRemoved}},
		{name: "the start of the one the update adds", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileD, newDFile[:10]) }, want: newDFile[:10],
			noted: []string{noteLeft, fileD}, blocked: true},
	})
}

func TestAFileThatTheUpdateAddedIsRemovedWhenItIsTheAgentsOwnAndLeftWhenItIsNot(t *testing.T) {
	setup := func(t *testing.T) *cut {
		return plantedUpdate(t, map[string]string{fileA: oldA},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, map[string]string{fileD: newDFile}) })
	}
	runStateCases(t, fileD, setup, []stateCase{
		{name: stateNotThere, plant: func(*testing.T, layout.Layout) {}, want: "", noted: []string{"0 file(s) put back, 0 removed"}},
		{name: stateAsUpdate, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileD, newDFile) }, want: "",
			noted: []string{"0 file(s) put back, 1 removed"}},
		{name: stateStart, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileD, newDFile[:10]) }, want: "",
			noted: []string{noteOneRemoved}},
		{name: stateEmpty, plant: func(t *testing.T, l layout.Layout) { put(t, l, fileD, "") }, want: "", noted: []string{noteOneRemoved}},
		{name: "a file of the application", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileD, oldDFile) }, want: oldDFile,
			noted: []string{"0 removed", noteLeft, fileD}, blocked: true},
		{name: "a link, where the update adds a file", plant: func(t *testing.T, l layout.Layout) { plantLink(t, l, fileD, elsewhere) },
			want: "->" + elsewhere, noted: []string{noteLeft, fileD}, blocked: true},
	})
}

// Whoever removed it, the update would have. It is put back all the same, so that its removal is not taken for one of the application's
// when the update is not the next that comes.
func TestAFileThatTheUpdateDeletedIsPutBackAndTheNextPullDeletesIt(t *testing.T) {
	setup := func(t *testing.T) *cut {
		return plantedUpdate(t, map[string]string{fileA: oldA, fileE: oldE},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, map[string]string{fileE: ""}) })
	}
	runStateCases(t, fileE, setup, []stateCase{
		{name: stateAsItWas, plant: func(*testing.T, layout.Layout) {}, want: oldE, notNoted: []string{fileE}},
		{name: "already gone", plant: func(t *testing.T, l layout.Layout) { drop(t, l, fileE) }, want: oldE, noted: []string{noteOnePutBack}},
		{name: "an edit of the application", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileE, edited) }, want: edited,
			noted: []string{noteLeft, fileE}, blocked: true},
	})
}

func TestALinkThatTheUpdateAddedIsRemovedWhenItPointsWhereTheUpdateSaysAndLeftWhenItDoesNot(t *testing.T) {
	setup := func(t *testing.T) *cut {
		return plantedUpdate(t, map[string]string{fileA: oldA},
			func(f *gittest.Fixture) string { return f.PublishLink(branchMain, "l.json", elsewhere) })
	}
	runStateCases(t, "l.json", setup, []stateCase{
		{name: stateNotThere, plant: func(*testing.T, layout.Layout) {}, want: "", noted: []string{"0 removed"}},
		{name: stateAsUpdate, plant: func(t *testing.T, l layout.Layout) { plantLink(t, l, "l.json", elsewhere) }, want: "",
			noted: []string{noteOneRemoved}},
		{name: "pointing somewhere else", plant: func(t *testing.T, l layout.Layout) { plantLink(t, l, "l.json", "other.txt") }, want: "->other.txt",
			noted: []string{noteLeft, "l.json"}, blocked: true},
		{name: "a file that holds the target", plant: func(t *testing.T, l layout.Layout) { put(t, l, "l.json", elsewhere) }, want: elsewhere,
			noted: []string{noteLeft, "l.json"}, blocked: true},
	})
}

// The file that the update writes is compared as Git writes it out, so one that is longer than what the Runner holds of the output of
// a command is told from an edit as any other is.
func TestAFileThatIsLongerThanTheRunnerHoldsIsRecognisedWholeAndAsAStart(t *testing.T) {
	big := numbered(bigBlob)
	setup := func(t *testing.T) *cut {
		return plantedUpdate(t, map[string]string{fileA: oldA},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, map[string]string{fileA: big}) },
			func(o *Options) { o.Git.MaxOutput = bigLimit })
	}
	runStateCases(t, fileA, setup, []stateCase{
		{name: "whole", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, big) }, want: oldA, noted: []string{noteOnePutBack}},
		{name: "the start of it", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, big[:bigBlob-1]) }, want: oldA,
			noted: []string{noteOnePutBack}, notNoted: []string{noteLeft}},
		{name: "a file that differs from it at its end", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, big[:bigBlob-9]+"edited") },
			want: big[:bigBlob-9] + "edited", noted: []string{noteLeft, fileA}, blocked: true},
		{name: "longer than it", plant: func(t *testing.T, l layout.Layout) { put(t, l, fileA, big+"and more\n") }, want: big + "and more\n",
			noted: []string{noteLeft, fileA}, blocked: true},
		{name: stateAsItWas, plant: func(*testing.T, layout.Layout) {}, want: oldA, notNoted: []string{noteLeft}},
	})
}

// numbered is a text of the length in which no part is as another, so that a part that is out of its place is told.
func numbered(length int) string {
	var text strings.Builder
	for i := 0; text.Len() < length; i++ {
		text.WriteString(strconv.Itoa(i) + "\n")
	}
	return text.String()[:length]
}

func TestFilesWithNamesThatAreNotPlainArePutBackToo(t *testing.T) {
	names := []string{"sp ace/f g.json", "dir/ünï.json", "-dash.json", "[glob]*.json"}
	before, after := map[string]string{}, map[string]string{}
	for _, name := range names {
		before[name], after[name] = "old "+name+"\n", "new "+name+", longer\n"
	}
	u := plantedUpdate(t, before, func(f *gittest.Fixture) string { return f.Publish(branchMain, after) })
	for _, name := range names {
		put(t, u.l, name, after[name])
	}

	note, failure := u.puller.repair(context.Background(), u.head())

	if failure != nil || !strings.Contains(note, "4 file(s) put back") {
		t.Fatalf("repair = %q, %v, want the four files put back", note, failure)
	}
	for _, name := range names {
		if got := observed(u.l, name); got != before[name] {
			t.Errorf("%s is %q, want it as it was", name, got)
		}
	}
	if u.dirty(t) != "" {
		t.Errorf("status = %q, want a clean checkout", u.dirty(t))
	}
}

// The files of an update are read as Git lists them, so an update of more files than the Runner holds the list of is undone as any other.
func TestAnUpdateWithAListOfFilesThatIsLongerThanTheRunnerHoldsIsUndone(t *testing.T) {
	const files = 20
	after := map[string]string{}
	for i := range files {
		after["many/f"+strconv.Itoa(i)+".json"] = newLonger
	}
	for name, u := range map[string]*cut{
		"of a checkout with a commit": plantedUpdate(t, map[string]string{fileA: oldA},
			func(f *gittest.Fixture) string { return f.Publish(branchMain, after) },
			func(o *Options) { o.Git.MaxOutput = bigLimit }),
		"of a checkout with no commit": plantedFirstUpdate(t, after, func(o *Options) { o.Git.MaxOutput = bigLimit }),
	} {
		t.Run(name, func(t *testing.T) {
			for file := range after {
				put(t, u.l, file, newLonger[:4])
			}

			note, failure := u.puller.repair(context.Background(), u.from)

			if failure != nil || !strings.Contains(note, "0 file(s) put back, "+strconv.Itoa(files)+" removed") {
				t.Fatalf("repair = %q, %v, want the %d files of the update removed", note, failure, files)
			}
			for file := range after {
				if got := observed(u.l, file); got != "" {
					t.Errorf("%s is %q after the repair, want it removed", file, got)
				}
			}
			if journalPresent(u.world) {
				t.Error("the journal is still there after the repair")
			}
		})
	}
}

// plantedFirstUpdate is plantedUpdate for the first commits of a repository that was empty when the checkout was made.
func plantedFirstUpdate(t *testing.T, files map[string]string, change ...func(*Options)) *cut {
	t.Helper()
	f := gittest.New(t)
	l := f.Layout(subPath)
	made, err := checkout.Open(context.Background(), f.CheckoutOptions(l, branchMain))
	if err != nil || made.Commit != "" {
		t.Fatalf("checkout = %+v, %v, want one with no commit", made, err)
	}
	to := f.Publish(branchMain, files)
	f.InCheckout(l, "fetch", "--quiet", "--no-tags", "--", f.Bare, "+refs/heads/main:refs/remotes/origin/main")
	w := &world{f: f, l: l, puller: puller(t, f, l, change...)}
	if err := ofARelease(w.puller, "", to); err != nil {
		t.Fatal(err)
	}
	return &cut{world: w, to: to}
}

// A repair whose Git fails has told nothing about the files of the update. The journal stays, so that nothing is committed of them,
// and the next repair puts them right.
func TestARepairWhoseGitFailsKeepsTheJournalAndTheNextOnePutsTheFilesRight(t *testing.T) {
	for _, subcommand := range []string{listsChanges, givesContents} {
		t.Run(subcommand, func(t *testing.T) {
			u := plantedUpdate(t, map[string]string{fileA: oldA, fileB: oldB},
				func(f *gittest.Fixture) string {
					return f.Publish(branchMain, map[string]string{fileA: longA, fileD: newDFile})
				})
			put(t, u.l, fileA, prefixA)
			put(t, u.l, fileD, newDFile[:10])
			stopped := puller(t, u.f, u.l, func(o *Options) { o.Git.Git, o.Git.Cgroup = gittest.KilledForMemoryAt(t, subcommand, "", "") })

			note, failure := stopped.repair(context.Background(), u.from)

			if failure == nil || failure.Reason != ReasonPullFailed || !git.KilledForMemory(failure) {
				t.Fatalf("repair = %q, %v, want it to fail with the kill of its Git", note, failure)
			}
			if !journalPresent(u.world) {
				t.Error("the journal was removed by a repair that put nothing right")
			}
			if a, d := observed(u.l, fileA), observed(u.l, fileD); a != prefixA || d != newDFile[:10] {
				t.Errorf("%s = %q and %s = %q, want both as they were", fileA, a, fileD, d)
			}

			if note, failure := u.puller.repair(context.Background(), u.from); failure != nil ||
				!strings.Contains(note, "1 file(s) put back, 1 removed") || journalPresent(u.world) {
				t.Errorf("the next repair = %q, %v, journal present %v, want the files put right", note, failure, journalPresent(u.world))
			}
		})
	}
}

func TestAFileOfTheApplicationWhereTheUpdateWantsADirectoryIsNotLookedInside(t *testing.T) {
	// The update adds sub/x.json, and the application has a file called sub. Nothing can be under a file: the path
	// is not there, which is not a file that could not be looked at.
	u := plantedUpdate(t, map[string]string{fileA: oldA},
		func(f *gittest.Fixture) string {
			return f.Publish(branchMain, map[string]string{"sub/x.json": newDFile})
		})
	put(t, u.l, "sub", oldDFile)

	note, failure := u.puller.repair(context.Background(), u.head())

	if failure != nil || !strings.Contains(note, "0 file(s) put back, 0 removed") || strings.Contains(note, noteLeft) {
		t.Fatalf("repair = %q, %v, want nothing to put back and nothing that could not be looked at", note, failure)
	}
	if gittest.Read(t, u.l, "sub") != oldDFile || journalPresent(u.world) {
		t.Error("the file of the application was changed, or the journal is still there")
	}
	_, err := u.pull(t)
	wantReason(t, err, ReasonBlocked)
}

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
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/layout"
)

// The directory is empty when a first checkout looks at it, and an application can start to write to it at any time after that: while
// the agent fetches, which can take minutes, and while it puts the files in place. Whatever it writes is not written over
// (docs/adr/0017, docs/adr/0105).

const (
	// A file that the application makes and the branch does not have.
	fileExtra = "extra.txt"
	// A file of the branch that is longer than what the Runner of a test holds of an output.
	fileLong = "long.bin"
	// giveContents is an argument of the command that gives the contents of the files that are put in place.
	giveContents = "--batch"
)

// standIn is a git for the Git option of a Runner that runs the shell command before each command that has the argument. It uses
// what a shell has built in, because the tests run in the image of the agent too.
func standIn(t *testing.T, f *fixture, argument, command string) string {
	t.Helper()
	path := filepath.Join(tempDir(t), "git")
	script := "#!/bin/sh\nfor arg in \"$@\"; do\n  if [ \"$arg\" = '" + argument + "' ]; then\n    " + command + "\n  fi\ndone\nexec '" + f.git + "' \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// marked reports whether the marker of an unfinished checkout is there.
func marked(l layout.Layout) bool { return exists(filepath.Join(l.StateDir, markerName)) }

// cutOff begins a first checkout that is killed once it has fetched and written its marker, and before it writes a file.
func cutOff(t *testing.T, o Options) {
	t.Helper()
	beforeCheckout = func() error { return errors.New("the pod was killed") }
	defer func() { beforeCheckout = nil }()
	if _, err := Open(context.Background(), o); err == nil || !marked(o.Layout) {
		t.Fatalf("error = %v, marker there %v, want a checkout that was cut off", err, marked(o.Layout))
	}
}

// The next try goes on once the file is out of the way, whatever else the application has written by then.
func TestAFirstCheckoutDoesNotWriteOverAFileThatTheApplicationMakesWhileItFetches(t *testing.T) {
	for _, sub := range []string{subPath, ""} {
		t.Run("sub path "+sub, func(t *testing.T) {
			f := newFixture(t)
			tip := f.publish(branchMain, tracked)
			l := f.layout(sub)
			o := f.options(l, branchMain)
			o.Git.Git = standIn(t, f, "fetch", "echo mine > '"+filepath.Join(l.WorkTree, fileA)+"'")

			_, err := Open(context.Background(), o)

			got := errorOf(t, err, ReasonDirectoryNotEmpty)
			if !strings.Contains(got.Message, fileA) || !strings.Contains(got.Message, l.WorkTree) || !strings.Contains(got.Message, "the next try goes on") {
				t.Errorf("message = %q, want it to name the file and the directory, and what to do", got.Message)
			}
			wantFiles(t, l, map[string]string{fileA: mine})

			write(t, l, fileExtra, mine)
			if err := os.Remove(filepath.Join(l.WorkTree, fileA)); err != nil {
				t.Fatal(err)
			}
			made, err := open(t, f, l, branchMain)
			if err != nil || made.Outcome != Cloned || made.Commit != tip || marked(l) {
				t.Fatalf("result = %+v, %v, marker there %v, want Cloned at %s once the file was moved away", made, err, marked(l), tip)
			}
			want := map[string]string{fileExtra: mine}
			maps.Copy(want, tracked)
			wantFiles(t, l, want)
		})
	}
}

// What there can be where a file of the branch goes, between the fetch and the first file.
func TestAFirstCheckoutLeavesWhatTheApplicationMadeBeforeTheFirstFile(t *testing.T) {
	for name, tc := range map[string]struct {
		plant func(work string) error
		// blocks is what the refusal names, and is empty for what the checkout goes on beside.
		blocks string
	}{
		"a file that differs from the one of the branch": {blocks: fileA, plant: func(work string) error {
			return os.WriteFile(filepath.Join(work, fileA), []byte(mine), 0o644)
		}},
		"the start of a file of the branch": {blocks: fileA, plant: func(work string) error {
			return os.WriteFile(filepath.Join(work, fileA), []byte(contentA[:1]), 0o644)
		}},
		"an empty file": {blocks: fileA, plant: func(work string) error {
			return os.WriteFile(filepath.Join(work, fileA), nil, 0o644)
		}},
		"a directory with a file where the branch has a file": {blocks: fileA, plant: func(work string) error {
			if err := os.Mkdir(filepath.Join(work, fileA), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(work, fileA, fileExtra), []byte(mine), 0o644)
		}},
		"a link where the branch has a file": {blocks: fileA, plant: func(work string) error {
			return os.Symlink("elsewhere", filepath.Join(work, fileA))
		}},
		"a file where the branch has a directory": {blocks: below, plant: func(work string) error {
			return os.WriteFile(filepath.Join(work, below), []byte(mine), 0o644)
		}},
		"a link where the branch has a directory": {blocks: below, plant: func(work string) error {
			return os.Symlink("..", filepath.Join(work, below))
		}},
		"an empty directory where the branch has a file": {plant: func(work string) error {
			return os.Mkdir(filepath.Join(work, fileA), 0o755)
		}},
		"a file with the content of the branch": {plant: func(work string) error {
			return os.WriteFile(filepath.Join(work, fileA), []byte(contentA), 0o644)
		}},
		"a file that the branch does not have": {plant: func(work string) error {
			return os.WriteFile(filepath.Join(work, fileExtra), []byte(mine), 0o644)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tip := f.publish(branchMain, tracked)
			l := f.layout(subPath)
			beforeCheckout = func() error { return tc.plant(l.WorkTree) }
			t.Cleanup(func() { beforeCheckout = nil })

			got, err := open(t, f, l, branchMain)

			if tc.blocks == "" {
				if err != nil || got.Outcome != Cloned || got.Commit != tip {
					t.Fatalf("result = %+v, %v, want Cloned at %s", got, err, tip)
				}
				if readA(t, l) != contentA || exists(filepath.Join(l.WorkTree, fileExtra)) != strings.Contains(name, "does not have") {
					t.Errorf("%s = %q, want the files of the branch beside what was there", fileA, readA(t, l))
				}
				if status := f.inCheckout(l, "status", "--porcelain", "--untracked-files=no"); status != "" {
					t.Errorf("status = %q, want a clean checkout", status)
				}
				return
			}
			if refused := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(refused.Message, tc.blocks) {
				t.Errorf("message = %q, want it to name %s", refused.Message, tc.blocks)
			}
			// Nothing was written beside what the application made, which is what the hook makes in an empty directory.
			entries, err := os.ReadDir(l.WorkTree)
			if err != nil || len(entries) != 1 || entries[0].Name() != tc.blocks {
				t.Errorf("the directory holds %v, %v, want only %s", entries, err, tc.blocks)
			}
			want := tempDir(t)
			if err := tc.plant(want); err != nil {
				t.Fatal(err)
			}
			if is, was := described(t, l.WorkTree, tc.blocks), described(t, want, tc.blocks); is != was {
				t.Errorf("%s is %q, want it left as %q", tc.blocks, is, was)
			}
		})
	}
}

// described says what is at the name: its kind, and the content of a file or where a link points.
func described(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(path); err == nil {
		return "a link to " + target
	}
	if info.IsDir() {
		return "a directory"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return "a file with " + strconv.Quote(string(data))
}

// The last window: the agent has looked at the places of the files, and the application makes one before the file of the branch is put
// there. It is left, and the checkout goes on once it is moved away.
func TestAFileThatTheApplicationMakesWhileTheFilesArePutInPlaceIsLeftAndTheCheckoutGoesOnOnceItIsGone(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	l := f.layout(subPath)
	o := f.options(l, branchMain)
	o.Git.Git = standIn(t, f, giveContents, "echo mine > '"+filepath.Join(l.WorkTree, fileA)+"'")

	_, err := Open(context.Background(), o)

	if got := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(got.Message, fileA) {
		t.Errorf("message = %q, want it to name %s", got.Message, fileA)
	}
	if readA(t, l) != mine || !marked(l) {
		t.Fatalf("%s = %q, marker there %v, want the application's file, and the next try told that the others are the agent's", fileA, readA(t, l), marked(l))
	}

	if _, err := open(t, f, l, branchMain); err == nil || readA(t, l) != mine {
		t.Fatalf("the next try went on beside the file of the application, %v, or wrote over it: %q", err, readA(t, l))
	}
	if err := os.Remove(filepath.Join(l.WorkTree, fileA)); err != nil {
		t.Fatal(err)
	}
	got, err := open(t, f, l, branchMain)
	if err != nil || got.Outcome != Cloned || got.Commit != tip {
		t.Fatalf("result = %+v, %v, want Cloned at %s once the file was moved away", got, err, tip)
	}
	wantFiles(t, l, tracked)
}

// What a checkout that was killed left is whole files, and what is neither one of them nor nothing is the application's. A release up to
// v0.1.0-beta.2 had Git write the files, and what that left can also be the start of one, whatever its size.
func TestACheckoutThatIsFinishedWritesOnlyOverWhatTheAgentLeft(t *testing.T) {
	const limit = 512
	long := strings.Repeat("0123456789\n", limit)
	files := map[string]string{fileA: contentA, fileB: contentB, fileLong: long}
	for name, tc := range map[string]struct {
		left map[string]string
		// blocks is the file that the refusal names, and is empty when the checkout is finished. ofRelease is the same for a checkout
		// that a release began.
		blocks, ofRelease string
		extra             string
	}{
		"nothing":                                {},
		"a file that is whole":                   {left: map[string]string{fileA: contentA}},
		"a file that is empty":                   {left: map[string]string{fileA: ""}, blocks: fileA},
		"the start of a file":                    {left: map[string]string{fileA: contentA, fileB: contentB[:1]}, blocks: fileB},
		"the start of a long file":               {left: map[string]string{fileLong: long[:len(long)-7]}, blocks: fileLong},
		"a file of the application's own":        {left: map[string]string{fileExtra: mine}, extra: fileExtra},
		"an edit of the application":             {left: map[string]string{fileA: mine, fileB: contentB}, blocks: fileA, ofRelease: fileA},
		"a long file that differs at its end":    {left: map[string]string{fileLong: long[:len(long)-7] + "edited"}, blocks: fileLong, ofRelease: fileLong},
		"a file that is longer than the agent's": {left: map[string]string{fileA: contentA + mine}, blocks: fileA, ofRelease: fileA},
	} {
		for _, release := range []bool{false, true} {
			blocks, of := tc.blocks, name+", of this agent"
			if release {
				blocks, of = tc.ofRelease, name+", of a release"
			}
			t.Run(of, func(t *testing.T) {
				f := newFixture(t)
				tip := f.publish(branchMain, files)
				l := f.layout(subPath)
				o := f.options(l, branchMain)
				o.Git.MaxOutput = limit
				cutOff(t, o)
				if release {
					if err := os.WriteFile(filepath.Join(l.StateDir, markerName), []byte(tip+"\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				for file, content := range tc.left {
					write(t, l, file, content)
				}

				got, err := Open(context.Background(), o)

				if blocks != "" {
					if refused := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(refused.Message, blocks) {
						t.Errorf("message = %q, want it to name %s", refused.Message, blocks)
					}
					// What the agent left is not touched either, and the marker is what tells the next try that it is the agent's.
					wantFiles(t, l, tc.left)
					if !marked(l) {
						t.Error("the marker is gone")
					}
					return
				}
				if err != nil || got.Outcome != Cloned || got.Commit != tip || marked(l) {
					t.Fatalf("result = %+v, %v, marker there %v, want Cloned at %s", got, err, marked(l), tip)
				}
				want := map[string]string{fileA: contentA, fileB: contentB, fileLong: long}
				if tc.extra != "" {
					want[tc.extra] = mine
				}
				wantFiles(t, l, want)
				if status := f.inCheckout(l, "status", "--porcelain", "--untracked-files=no"); status != "" {
					t.Errorf("status = %q, want a clean checkout", status)
				}
			})
		}
	}
}

// A checkout that a release began, and that is cut off again by this agent, still has what the release left.
func TestTheMarkerOfAReleaseIsKeptUntilTheCheckoutIsFinished(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	l := f.layout(subPath)
	o := f.options(l, branchMain)
	cutOff(t, o)
	if err := os.WriteFile(filepath.Join(l.StateDir, markerName), []byte(tip+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, l, fileA, contentA[:1])
	cutOff(t, o)

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Cloned || got.Commit != tip {
		t.Fatalf("result = %+v, %v, want Cloned at %s: the start of %s is what Git left", got, err, tip, fileA)
	}
	wantFiles(t, l, tracked)
}

// The two line ends say that the files are whole. A release reads the commit without them, so that it finishes the checkout too.
func TestTheMarkerIsTheCommitAndTwoLineEnds(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	l := f.layout(subPath)
	cutOff(t, f.options(l, branchMain))

	data, err := os.ReadFile(filepath.Join(l.StateDir, markerName))

	if err != nil || string(data) != tip+"\n\n" {
		t.Errorf("the marker is %q, %v, want %q", data, err, tip+"\n\n")
	}
}

// The files are in place, and the kill came before the branch was made. They are not written again.
func TestACheckoutThatWasKilledAfterItsFilesIsFinishedWithTheFilesThatAreThere(t *testing.T) {
	for name, argument := range map[string]string{"before the index": "read-tree", "before the branch": "update-ref"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tip := f.publish(branchMain, tracked)
			l := f.layout(subPath)
			o := f.options(l, branchMain)
			o.Git.Git = standIn(t, f, argument, "if [ -e '"+filepath.Join(l.WorkTree, fileA)+"' ]; then exit 137; fi")
			if _, err := Open(context.Background(), o); err == nil || !marked(l) {
				t.Fatalf("error = %v, marker there %v, want a checkout that was cut off", err, marked(l))
			}
			before, err := os.Lstat(filepath.Join(l.WorkTree, fileA))
			if err != nil {
				t.Fatal(err)
			}

			got, err := open(t, f, l, branchMain)

			if err != nil || got.Outcome != Cloned || got.Commit != tip || marked(l) {
				t.Fatalf("result = %+v, %v, marker there %v, want Cloned at %s", got, err, marked(l), tip)
			}
			if after, err := os.Lstat(filepath.Join(l.WorkTree, fileA)); err != nil || !os.SameFile(before, after) {
				t.Errorf("%s is another file now, %v, want the one that was there", fileA, err)
			}
			wantFiles(t, l, tracked)
			if status := f.inCheckout(l, "status", "--porcelain"); status != "" {
				t.Errorf("status = %q, want a clean checkout", status)
			}
		})
	}
}

// A person empties the Git directory, as the documentation offers, and the marker of the checkout that did not finish is still there. The
// next checkout may fail before it has fetched. What the marker said is not what is in the directory by then.
func TestAMarkerThatOutlivesItsGitDirectoryIsWorthNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, tracked)
	l := f.layout(subPath)
	o := f.options(l, branchMain)
	cutOff(t, o)
	entries, err := os.ReadDir(l.GitDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(l.GitDir, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	write(t, l, fileB, contentB)
	write(t, l, fileA, mine)
	o.Git.Git = standIn(t, f, "fetch", "exit 128")
	if _, err := Open(context.Background(), o); err == nil {
		t.Fatal("the fetch did not fail")
	}

	_, err = open(t, f, l, branchMain)

	wantReason(t, err, ReasonDirectoryNotEmpty)
	wantFiles(t, l, map[string]string{fileA: mine, fileB: contentB})
	if marked(l) {
		t.Error("the marker is still there")
	}
}

// The Treebind names another repository, or another directory of it, than the one that the checkout was begun for. It is not finished with
// the files of the first, whose commit is still there.
func TestACheckoutThatWasBegunForAnotherRepositoryIsNotFinished(t *testing.T) {
	f, other := newFixture(t), newFixture(t)
	f.publish(branchMain, tracked)
	tip := other.publish(branchMain, map[string]string{"c.txt": onOther})
	l := f.layout(subPath)
	o := f.options(l, branchMain)
	cutOff(t, o)
	o.URL = other.url

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Cloned || got.Commit != tip {
		t.Fatalf("result = %+v, %v, want Cloned at %s of the other repository", got, err, tip)
	}
	wantFiles(t, l, map[string]string{"c.txt": onOther})
}

func TestACheckoutThatWasBegunForAnotherDirectoryIsNotFinished(t *testing.T) {
	for name, paths := range map[string][2]string{
		"another directory":                       {repoPath, otherPath},
		"the whole repository, after a directory": {repoPath, ""},
		"a directory, after the whole repository": {"", repoPath},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(branchMain, repositoryWithDirectories)
			l := f.layout(subPath)
			o := f.options(l, branchMain)
			o.Path = paths[0]
			cutOff(t, o)
			o.Path = paths[1]

			got, err := Open(context.Background(), o)

			if err != nil || got.Outcome != Cloned {
				t.Fatalf("result = %+v, %v, want Cloned", got, err)
			}
			fresh := newFixture(t)
			fresh.publish(branchMain, repositoryWithDirectories)
			want := fresh.layout(subPath)
			if _, err := openPath(t, fresh, want, paths[1]); err != nil {
				t.Fatal(err)
			}
			if is, wanted := f.inCheckout(l, "ls-files"), fresh.inCheckout(want, "ls-files"); is != wanted {
				t.Errorf("the checkout has %q, want %q", is, wanted)
			}
			if status := f.inCheckout(l, "status", "--porcelain"); status != "" {
				t.Errorf("status = %q, want a clean checkout", status)
			}
		})
	}
}

// The branch was rewritten meanwhile, and shares its first commit with the one that the checkout was begun with. It is finished, and the pull
// that follows decides about the two.
func TestACheckoutIsFinishedWhenTheBranchWasRewrittenMeanwhile(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, tracked)
	tip := f.publish(branchMain, map[string]string{"second.txt": "2\n"})
	l := f.layout(subPath)
	o := f.options(l, branchMain)
	cutOff(t, o)
	f.plain(f.scrat, "reset", "-q", "--hard", "HEAD~1")
	f.publish(branchMain, map[string]string{"third.txt": "3\n"})

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Cloned || got.Commit != tip {
		t.Fatalf("result = %+v, %v, want Cloned at %s", got, err, tip)
	}
}

// What a kill leaves beside the files of a commit is the agent's own, and no reason to take the directory for one that holds data.
func TestADirectoryWithNothingButWhatAKillLeftBesideTheFilesIsEmpty(t *testing.T) {
	const aside = ".treebind-0123456789abcdef.tmp"
	for name, tc := range map[string]struct {
		name    string
		outcome Outcome
		also    map[string]string
	}{
		"an empty directory":                          {name: aside, outcome: Cloned},
		"a directory with the files of the branch":    {name: aside, outcome: Adopted, also: tracked},
		"a file of the application with a name alike": {name: ".treebind-notes.tmp"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(branchMain, tracked)
			l := f.layout(subPath)
			write(t, l, tc.name, "a part of a file")
			for name, content := range tc.also {
				write(t, l, name, content)
			}

			got, err := open(t, f, l, branchMain)

			if tc.outcome == "" {
				wantReason(t, err, ReasonDirectoryNotEmpty)
				return
			}
			if err != nil || got.Outcome != tc.outcome {
				t.Fatalf("result = %+v, %v, want %s", got, err, tc.outcome)
			}
			if readA(t, l) != contentA {
				t.Errorf("%s = %q", fileA, readA(t, l))
			}
		})
	}
}

// A branch that has a commit is not moved, whoever made it.
func TestAFirstCheckoutDoesNotMoveABranchThatIsThereByNow(t *testing.T) {
	f := newFixture(t)
	older := f.publish(branchMain, tracked)
	f.publish(branchMain, map[string]string{fileExtra: mine})
	l := f.layout(subPath)
	o := f.options(l, branchMain)
	ref := headsPrefix + branchMain
	o.Git.Git = standIn(t, f, "update-ref", "GIT_DIR='"+l.GitDir+"' '"+f.git+"' update-ref "+ref+" "+older)

	_, err := Open(context.Background(), o)

	wantReason(t, err, ReasonCheckoutFailed)
	if got := f.inCheckout(l, "rev-parse", ref); got != older {
		t.Errorf("the branch is at %s, want it left at %s", got, older)
	}
}

// A marker says nothing without the Git directory that it was written with. When a person has emptied that one, the marker is gone before the
// next checkout has a repository that a kill could leave beside it.
func TestAMarkerThatIsLeftWithoutItsGitDirectoryIsRemovedFirst(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	o := f.options(f.layout(subPath), branchMain)
	cutOff(t, o)
	entries, err := os.ReadDir(o.Layout.GitDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(o.Layout.GitDir, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	seen := filepath.Join(tempDir(t), "seen")
	o.Git.Git = standIn(t, f, "fetch", "[ ! -e '"+filepath.Join(o.Layout.StateDir, markerName)+"' ] || : >'"+seen+"'")

	if got, err := Open(context.Background(), o); err != nil || got.Outcome != Cloned || got.Commit != tip {
		t.Fatalf("Open = %+v, %v", got, err)
	}

	if exists(seen) {
		t.Error("the marker of the checkout before was there beside the repository of this one")
	}
}

// The commands that read or write every file have as long as the fetch has, and not the time of a command that answers at once.
func TestTheCommandsForTheFilesOfAFirstCheckoutHaveTheTimeOfAFetch(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, tracked)
	o := f.options(f.layout(subPath), branchMain)
	o.FetchTimeout = 7 * time.Minute
	var timeouts []time.Duration
	o.Git.Running = func(timeout time.Duration) func() {
		timeouts = append(timeouts, timeout)
		return func() {}
	}

	if _, err := Open(context.Background(), o); err != nil {
		t.Fatal(err)
	}

	long := len(slices.DeleteFunc(slices.Clone(timeouts), func(timeout time.Duration) bool { return timeout != o.FetchTimeout }))
	// The fetch; the look before anything is written, with the names and the places; the files, with the names again and the contents; and the
	// index and its look at the files. The look and the files are each a step that has the time, and so has each command in it, which has it
	// again for each file that it goes on to: in the names, in the names again and in the contents.
	if want := 1 + 3 + 3 + 2 + 3*len(tracked); long != want {
		t.Errorf("%d of the commands had the time of a fetch, want %d: %v", long, want, timeouts)
	}
}

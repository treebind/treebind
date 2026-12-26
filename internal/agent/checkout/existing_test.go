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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const (
	edited = "edited in the application\n"
	// below is a directory of the branch of these tests.
	below  = "sub"
	newerB = "b, newer\n"
)

// keeps are the options of a Treebind that says that the files of the directory are to be kept and committed.
func (f *fixture) keeps(sub string) Options {
	o := f.options(f.layout(sub), branchMain)
	o.KeepExisting = true
	return o
}

// The files of both sides are there after it, none that was there was touched, and what differs from the branch is a change that the next
// commit takes, on top of the branch.
func TestOpenKeepsTheFilesOfBothSidesWhenItIsTo(t *testing.T) {
	for name, tc := range map[string]struct{ there, want map[string]string }{
		"other files":              {map[string]string{fileExtra: mine}, map[string]string{fileA: contentA, fileB: contentB, fileExtra: mine}},
		"a file that differs":      {map[string]string{fileA: edited}, map[string]string{fileA: edited, fileB: contentB}},
		"all of it":                {map[string]string{fileA: edited, fileB: contentB, fileExtra: mine}, map[string]string{fileA: edited, fileB: contentB, fileExtra: mine}},
		"a file that is missing":   {map[string]string{fileA: contentA}, map[string]string{fileA: contentA, fileB: contentB}},
		"a file that is cut short": {map[string]string{fileB: contentB[:1]}, map[string]string{fileA: contentA, fileB: contentB[:1]}},
	} {
		for _, sub := range []string{subPath, ""} {
			t.Run(name+", sub path "+sub, func(t *testing.T) {
				f := newFixture(t)
				tip := f.publish(branchMain, tracked)
				o := f.keeps(sub)
				before := map[string]os.FileInfo{}
				for file, content := range tc.there {
					write(t, o.Layout, file, content)
					before[file] = infoOf(t, filepath.Join(o.Layout.WorkTree, file))
				}

				var changed []string
				for file, content := range tc.want {
					if tracked[file] != content {
						changed = append(changed, file)
					}
				}
				outcome := Joined
				if len(changed) == 0 {
					// The application had nothing that the branch does not have.
					outcome = Cloned
				}

				got, err := Open(context.Background(), o)

				if err != nil || got.Outcome != outcome || got.Commit != tip || got.Branch != branchMain {
					t.Fatalf("result = %+v, %v, want %s at %s", got, err, outcome, tip)
				}
				wantFiles(t, o.Layout, tc.want)
				for file, was := range before {
					if is := infoOf(t, filepath.Join(o.Layout.WorkTree, file)); !os.SameFile(was, is) || !was.ModTime().Equal(is.ModTime()) {
						t.Errorf("%s was written to", file)
					}
				}
				status := f.inCheckout(o.Layout, "-c", "core.quotePath=false", "status", "--porcelain", "--untracked-files=all", "--", ".", ":!"+stateName)
				if lines := strings.Split(status, "\n"); status != "" && len(lines) != len(changed) || status == "" && len(changed) > 0 {
					t.Errorf("status = %q, want the changes %v", status, changed)
				}
				if staged := f.inCheckout(o.Layout, "diff", "--cached", "--name-only"); staged != "" {
					t.Errorf("staged = %q, want the index of the branch", staged)
				}
				if marked(o.Layout) {
					t.Error("the marker of an unfinished checkout is still there")
				}
			})
		}
	}
}

// A link stays as a file does, and so does a file where the branch has a link.
func TestALinkOfOneSideIsKeptBesideTheFilesOfTheOther(t *testing.T) {
	const linked, ours = "linked", "ours"
	f := newFixture(t)
	if err := os.Symlink("theirs", filepath.Join(f.scrat, linked)); err != nil {
		t.Fatal(err)
	}
	f.publish(branchMain, map[string]string{"a": "a file\n"})
	o := f.keeps(subPath)
	write(t, o.Layout, linked, mine)
	if err := os.Symlink(ours, filepath.Join(o.Layout.WorkTree, "a")); err != nil {
		t.Fatal(err)
	}

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Joined {
		t.Fatalf("result = %+v, %v, want Joined", got, err)
	}
	if to, err := os.Readlink(filepath.Join(o.Layout.WorkTree, "a")); err != nil || to != ours {
		t.Errorf("the link of the directory is to %q, %v, want %s", to, err, ours)
	}
	if said, err := os.ReadFile(filepath.Join(o.Layout.WorkTree, linked)); err != nil || string(said) != mine {
		t.Errorf("the file in the place of a link says %q, %v, want %q", said, err, mine)
	}
	if changed := f.inCheckout(o.Layout, "ls-files", "--modified"); strings.TrimSpace(changed) != "a\n"+linked {
		t.Errorf("the next commit would take %q, want both", changed)
	}
}

// A directory that is as the branch has it needs nothing of the setting.
func TestOpenAdoptsADirectoryThatMatchesAlsoWhenItIsToKeepOthers(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	o := f.keeps(subPath)
	write(t, o.Layout, fileA, contentA)
	write(t, o.Layout, fileB, contentB)
	was := infoOf(t, filepath.Join(o.Layout.WorkTree, fileA))

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Adopted || got.Commit != tip || marked(o.Layout) {
		t.Fatalf("result = %+v, %v, marker there %v, want Adopted at %s", got, err, marked(o.Layout), tip)
	}
	if is := infoOf(t, filepath.Join(o.Layout.WorkTree, fileA)); !os.SameFile(was, is) || !was.ModTime().Equal(is.ModTime()) {
		t.Error("a file was written to")
	}
}

// Where one side has a file and the other a directory of the same name, both cannot be kept, and a person has to say which.
func TestOpenRefusesAFileInThePlaceOfADirectoryAlsoWhenItIsToKeepTheFiles(t *testing.T) {
	for name, there := range map[string]map[string]string{
		"a file in the place of a directory": {below: mine, fileExtra: mine},
		"a directory in the place of a file": {fileA + "/inside.txt": mine, fileExtra: mine},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tip := f.publish(branchMain, tracked)
			o := f.keeps(subPath)
			for file, content := range there {
				write(t, o.Layout, file, content)
			}

			_, err := Open(context.Background(), o)

			blocked := below
			if name == "a directory in the place of a file" {
				blocked = fileA
			}
			if got := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(got.Message, blocked) || strings.Contains(got.Message, fileExtra) {
				t.Errorf("message = %q, want it to name %s and no other", got.Message, blocked)
			}
			wantFiles(t, o.Layout, there)

			if err := os.RemoveAll(filepath.Join(o.Layout.WorkTree, blocked)); err != nil {
				t.Fatal(err)
			}
			got, err := Open(context.Background(), o)
			if err != nil || got.Outcome != Joined || got.Commit != tip {
				t.Fatalf("result = %+v, %v, want Joined at %s once it was moved away", got, err, tip)
			}
			wantFiles(t, o.Layout, map[string]string{fileA: contentA, fileB: contentB, fileExtra: mine})
		})
	}
}

// A checkout that was killed goes on at the commit that it began with. If it began again at a newer tip, a file that the agent itself had
// written would look like one of the application's, and be committed over the newer one.
func TestAKilledCheckoutDoesNotTakeItsOwnFilesForTheOnesThatWereThere(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	o := f.keeps(subPath)
	write(t, o.Layout, fileA, edited)
	cutOff(t, o)
	write(t, o.Layout, fileB, contentB)
	f.publish(branchMain, map[string]string{fileB: newerB})

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Joined || got.Commit != tip || marked(o.Layout) {
		t.Fatalf("result = %+v, %v, marker there %v, want Joined at %s, where it began", got, err, marked(o.Layout), tip)
	}
	wantFiles(t, o.Layout, map[string]string{fileA: edited, fileB: contentB})
	if changed := f.inCheckout(o.Layout, "diff", "--name-only"); changed != fileA {
		t.Errorf("changed = %q, want only %s, which the application had", changed, fileA)
	}
}

// Whoever takes the setting back before the checkout has ended is asked again, and nothing of theirs is written over or committed.
func TestAnUnfinishedCheckoutRefusesTheFilesOnceItIsNoLongerToKeepThem(t *testing.T) {
	for name, tc := range map[string]struct {
		file, content string
		begin         func(t *testing.T, o Options)
	}{
		"killed, with a file that differs":          {fileA, edited, cutOff},
		"killed, with one the branch has not":       {fileExtra, mine, cutOff},
		"refused, with one that the branch has not": {fileExtra, mine, refusedForAFile},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tip := f.publish(branchMain, tracked)
			o := f.keeps(subPath)
			write(t, o.Layout, tc.file, tc.content)
			tc.begin(t, o)
			o.KeepExisting = false

			_, err := Open(context.Background(), o)

			if got := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(got.Message, tc.file) {
				t.Errorf("message = %q, want it to name %s", got.Message, tc.file)
			}
			wantFiles(t, o.Layout, map[string]string{tc.file: tc.content})

			if err := os.Remove(filepath.Join(o.Layout.WorkTree, tc.file)); err != nil {
				t.Fatal(err)
			}
			if got, err := Open(context.Background(), o); err != nil || got.Outcome != Cloned || got.Commit != tip {
				t.Errorf("result = %+v, %v, want Cloned at %s once the file was moved away", got, err, tip)
			}
		})
	}
}

// refusedForAFile has a try refused for a file that is in the place of a directory of the branch, and takes the file away.
func refusedForAFile(t *testing.T, o Options) {
	t.Helper()
	write(t, o.Layout, below, mine)
	if _, err := Open(context.Background(), o); err == nil {
		t.Fatal("a file in the place of a directory was not refused")
	}
	if err := os.Remove(filepath.Join(o.Layout.WorkTree, below)); err != nil {
		t.Fatal(err)
	}
}

// A try that was refused has written nothing, so the next one begins anew: at the commit that the branch has by then, and with the files that
// the directory has by then as the application's.
func TestARefusedCheckoutThatIsToKeepTheFilesBeginsAnew(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, tracked)
	o := f.keeps(subPath)
	write(t, o.Layout, fileA, contentA)
	refusedForAFile(t, o)
	if marked(o.Layout) {
		t.Error("a checkout that wrote nothing left the marker of one that has begun")
	}
	tip := f.publish(branchMain, map[string]string{fileA: "a, newer\n"})

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Joined || got.Commit != tip {
		t.Fatalf("result = %+v, %v, want Joined at %s", got, err, tip)
	}
	wantFiles(t, o.Layout, map[string]string{fileA: contentA, fileB: contentB})
}

// Releases up to v0.1.0-beta.2 began a checkout only in an empty directory, and put the files of the branch over what is there when they
// find its marker. So they must not take this one for theirs.
func TestAReleaseBeforeTheSettingDoesNotGoOnWithSuchACheckout(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, tracked)
	o := f.keeps(subPath)
	write(t, o.Layout, fileA, edited)
	cutOff(t, o)

	said, err := os.ReadFile(filepath.Join(o.Layout.StateDir, markerName))

	if commit := strings.TrimSpace(string(said)); err != nil || commitID.MatchString(commit) {
		t.Errorf("the marker says %q, %v, which such a release reads as the commit of a directory that was empty", said, err)
	}
}

// The files of a claim that was synced before can be the ones of another branch, or of another repository, and would go over newer ones there.
func TestTheFilesOfAClaimThatWasSyncedBeforeAreNotCommitted(t *testing.T) {
	const other = "release"
	opened := func(t *testing.T, o Options, want Outcome) {
		t.Helper()
		if got, err := Open(context.Background(), o); err != nil || got.Outcome != want {
			t.Fatalf("result = %+v, %v, want %s", got, err, want)
		}
	}
	// As the refusal of a checkout of another branch says.
	emptied := func(t *testing.T, o Options) {
		t.Helper()
		entries, err := os.ReadDir(o.Layout.GitDir)
		for _, entry := range entries {
			err = errors.Join(err, os.RemoveAll(filepath.Join(o.Layout.GitDir, entry.Name())))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, before := range map[string]func(t *testing.T, o Options){
		"one that was cut off": func(t *testing.T, o Options) {
			write(t, o.Layout, fileExtra, mine)
			cutOff(t, o)
			write(t, o.Layout, fileA, contentA)
		},
		"one that was empty and was cut off": func(t *testing.T, o Options) {
			cutOff(t, o)
			write(t, o.Layout, fileA, contentA)
		},
		"one that had files of its own": func(t *testing.T, o Options) {
			write(t, o.Layout, fileExtra, mine)
			opened(t, o, Joined)
			emptied(t, o)
		},
		"one that was empty": func(t *testing.T, o Options) { opened(t, o, Cloned); emptied(t, o) },
		"one of a release before": func(t *testing.T, o Options) {
			o.KeepExisting = false
			opened(t, o, Cloned)
			_ = os.Remove(filepath.Join(o.Layout.StateDir, syncedName))
			o.KeepExisting = true
			opened(t, o, Reopened)
			emptied(t, o)
		},
		"one that cannot say whether it was": func(t *testing.T, o Options) {
			opened(t, o, Cloned)
			emptied(t, o)
			note := filepath.Join(o.Layout.StateDir, syncedName)
			if err := errors.Join(os.Remove(note), os.Mkdir(note, 0o700)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(branchMain, tracked)
			tip := f.publish(other, map[string]string{fileA: "a, newer\n"})
			o := f.keeps(subPath)
			before(t, o)
			there := filesOf(t, o.Layout)
			o.Branch = other

			_, err := Open(context.Background(), o)

			synced := filepath.Join(o.Layout.StateDir, syncedName)
			if got := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(got.Message, synced) || !strings.Contains(got.Message, fileA) {
				t.Errorf("message = %q, want it to name %s, and %s for whoever means it", got.Message, fileA, synced)
			}
			wantFiles(t, o.Layout, there)

			if err := os.Remove(synced); err != nil {
				t.Fatal(err)
			}
			if got, err := Open(context.Background(), o); err != nil || got.Outcome != Joined || got.Commit != tip {
				t.Errorf("result = %+v, %v, want Joined at %s once a person said so", got, err, tip)
			}
		})
	}
}

// A repository that has no commit yet gives nothing to a claim, which is as it was then.
func TestAClaimOfARepositoryWithoutACommitWasNotSyncedBefore(t *testing.T) {
	f := newFixture(t)
	o := f.keeps(subPath)
	write(t, o.Layout, fileExtra, mine)
	if got, err := Open(context.Background(), o); err != nil || got.Outcome != Adopted || got.Commit != "" {
		t.Fatalf("result = %+v, %v, want Adopted with no commit", got, err)
	}
	tip := f.publish(branchMain, tracked)

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Joined || got.Commit != tip {
		t.Errorf("result = %+v, %v, want Joined at %s", got, err, tip)
	}
}

// What the rules of one side hide from Git must not be pushed because of the other one.
func TestAFileThatTheRulesOfOneSideHideIsNotCommittedBecauseOfTheOther(t *testing.T) {
	const (
		rules, settings, password = ".gitignore", "settings.env", "db.pw"
		secret, template          = "PASSWORD=hunter2\n", "PASSWORD=\n"
	)
	for name, tc := range map[string]struct {
		there, branch map[string]string
		// refused is the file that the refusal names, and is empty for a checkout that is made, which leaves changed to the next commit.
		refused string
		changed []string
	}{
		"the branch has a file that the directory hides": {
			there:  map[string]string{rules: settings + "\n", settings: secret},
			branch: map[string]string{settings: template}, refused: settings,
		},
		"the same below": {
			there:  map[string]string{below + "/" + rules: "*.env\n", below + "/" + settings: secret},
			branch: map[string]string{below + "/" + settings: template}, refused: below + "/" + settings,
		},
		"each side has rules of its own": {
			there:  map[string]string{rules: "*.log\n", password: secret},
			branch: map[string]string{rules: password + "\n"}, refused: rules,
		},
		"each side has rules of its own below": {
			there:  map[string]string{below + "/" + rules: "*.log\n", below + "/" + password: secret},
			branch: map[string]string{below + "/" + rules: password + "\n"}, refused: below + "/" + rules,
		},
		"the file that is hidden is as the branch has it": {
			there:  map[string]string{rules: settings + "\n", settings: template, fileExtra: mine},
			branch: map[string]string{settings: template}, changed: []string{rules, fileExtra},
		},
		"only the branch has rules": {
			there:  map[string]string{password: secret, fileExtra: mine},
			branch: map[string]string{rules: password + "\n"}, changed: []string{fileExtra},
		},
		"only the directory has rules": {
			there:  map[string]string{rules: password + "\n", password: secret},
			branch: map[string]string{fileA: contentA}, changed: []string{rules},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(branchMain, tc.branch)
			o := f.keeps(subPath)
			for file, content := range tc.there {
				write(t, o.Layout, file, content)
			}

			got, err := Open(context.Background(), o)

			if tc.refused != "" {
				if refusal := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(refusal.Message, tc.refused) || !strings.Contains(refusal.Message, rules) {
					t.Errorf("message = %q, want it to name %s and the rules", refusal.Message, tc.refused)
				}
				wantFiles(t, o.Layout, tc.there)
				if marked(o.Layout) {
					t.Error("a checkout that wrote nothing left the marker of one that has begun")
				}
				return
			}
			if err != nil || got.Outcome != Joined {
				t.Fatalf("result = %+v, %v, want Joined", got, err)
			}
			changed := strings.Fields(f.inCheckout(o.Layout, "ls-files", "--modified", "--others", "--exclude-per-directory="+rules, "--", ".", ":!"+stateName))
			slices.Sort(changed)
			slices.Sort(tc.changed)
			if !slices.Equal(changed, tc.changed) {
				t.Errorf("the next commit would take %q, want %q", changed, tc.changed)
			}
		})
	}
}

// Only a file and a link can stay in the place of a file of the branch. Anything else is not committed, and its place would look like a removal.
func TestWhatIsNoFileIsInTheWayAlsoWhenItIsToKeepTheFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		make func(t *testing.T, f *fixture, path string)
	}{
		"a pipe in the place of a file": {func(t *testing.T, _ *fixture, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"a file in the place of a submodule": {func(t *testing.T, f *fixture, path string) {
			f.plain(f.scrat, "rm", "-q", "--cached", "z-last")
			if err := os.Remove(filepath.Join(f.scrat, "z-last")); err != nil {
				t.Fatal(err)
			}
			f.plain(f.scrat, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(f.plain(f.scrat, "rev-parse", "HEAD"))+",z-last")
			f.plain(f.scrat, "commit", "-q", "-m", "a submodule")
			f.plain(f.scrat, "push", "-q", f.bare, "HEAD:refs/heads/"+branchMain)
			if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(branchMain, map[string]string{fileA: contentA, "z-last": "the last file\n"})
			o := f.keeps(subPath)
			if err := os.MkdirAll(o.Layout.WorkTree, 0o755); err != nil {
				t.Fatal(err)
			}
			tc.make(t, f, filepath.Join(o.Layout.WorkTree, "z-last"))

			_, err := Open(context.Background(), o)

			if got := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(got.Message, "z-last") {
				t.Errorf("message = %q, want it to name what is in the way", got.Message)
			}
			if exists(filepath.Join(o.Layout.WorkTree, fileA)) || marked(o.Layout) {
				t.Error("a file of the branch was written before the refusal")
			}
		})
	}
}

// A directory can have more files than the names of which the agent holds.
func TestADirectoryOfVeryManyFilesIsKeptOrRefusedWithTheirNumber(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, tracked)
	o := f.keeps(subPath)
	o.Git.MaxOutput = 4 << 10
	for i := range 200 {
		write(t, o.Layout, fmt.Sprintf("a-file-with-a-name-that-is-not-short-%03d.txt", i), mine)
	}
	o.KeepExisting = false

	_, err := Open(context.Background(), o)

	if got := errorOf(t, err, ReasonDirectoryNotEmpty); !strings.Contains(got.Message, "202 file(s) differ") {
		t.Errorf("message = %q, want it to say how many files there are", got.Message)
	}

	o.KeepExisting = true
	if got, err := Open(context.Background(), o); err != nil || got.Outcome != Joined {
		t.Errorf("result = %+v, %v, want Joined", got, err)
	}
}

// The files of a directory of the repository are joined with the ones of the claim in the same way.
func TestOpenKeepsTheFilesOfBothSidesOfADirectoryOfTheRepository(t *testing.T) {
	f := newFixture(t)
	f.publish(branchMain, map[string]string{"apps/" + fileA: contentA, "apps/" + fileB: contentB, "NOTES.md": "not for the claim\n"})
	o := f.keeps(subPath)
	o.Path = "apps"
	write(t, o.Layout, fileA, edited)

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Joined {
		t.Fatalf("result = %+v, %v, want Joined", got, err)
	}
	wantFiles(t, o.Layout, map[string]string{fileA: edited, fileB: contentB})
	if changed := f.inCheckout(o.Layout, "diff", "--name-only"); changed != fileA {
		t.Errorf("changed = %q, want only %s", changed, fileA)
	}
}

// A first checkout into an empty directory in which the application makes a file meanwhile goes on beside it.
func TestAFileThatTheApplicationMakesDuringTheCheckoutIsKeptToo(t *testing.T) {
	f := newFixture(t)
	tip := f.publish(branchMain, tracked)
	o := f.keeps(subPath)
	o.Git.Git = standIn(t, f, giveContents, "echo mine > '"+filepath.Join(o.Layout.WorkTree, fileA)+"'")

	got, err := Open(context.Background(), o)

	if err != nil || got.Outcome != Joined || got.Commit != tip {
		t.Fatalf("result = %+v, %v, want Joined at %s", got, err, tip)
	}
	wantFiles(t, o.Layout, map[string]string{fileA: mine, fileB: contentB})
}

func infoOf(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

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

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/checkout"
	"github.com/treebind/treebind/internal/agent/commit"
	"github.com/treebind/treebind/internal/agent/config"
	"github.com/treebind/treebind/internal/agent/gittest"
	"github.com/treebind/treebind/internal/agent/layout"
	"github.com/treebind/treebind/internal/agent/pull"
	"github.com/treebind/treebind/internal/agent/scan"
	"github.com/treebind/treebind/internal/agent/settle"
)

// scannerFunc and pullerFunc are a scanner and a puller that are a function.
type (
	scannerFunc func(context.Context) (scan.Result, error)
	pullerFunc  func(context.Context) (pull.Result, error)
)

func (f scannerFunc) Scan(ctx context.Context) (scan.Result, error) { return f(ctx) }
func (f pullerFunc) Pull(ctx context.Context) (pull.Result, error)  { return f(ctx) }

// busyWorld is an agent on a real repository that syncs both ways, with an application that writes before scans or pulls.
type busyWorld struct {
	f     *gittest.Fixture
	where layout.Layout
	r     *running

	mu sync.Mutex
	// blocked and moved are when, on the clock, the first pull was refused and the first after it moved the checkout, and pulls is how many there were.
	blocked, moved time.Duration
	pulls          int
}

const (
	busyInterval = 30 * time.Second
	aOfGit       = "from Git\n"
	bOfGit       = "from Git too\n"
)

// app is what the application does before the scan, or the pull, with the number.
type app struct{ beforeScan, beforePull func(w *busyWorld, n int) }

func newBusyWorld(t *testing.T, does app, change ...func(*Options)) *busyWorld {
	t.Helper()
	f := gittest.New(t)
	f.Publish(testBranch, map[string]string{jsonA: "a\n", jsonB: "b\n"})
	w := &busyWorld{f: f, where: f.Layout(subDir)}
	clock := newTickWall()
	w.r = start(t, func(o *Options) {
		o.Config.MountPath, o.Config.SubPath = f.Claim, subDir
		o.Config.RepoURL, o.Config.RepoBranch = f.URL, testBranch
		o.Config.SyncInterval, o.Config.SettleTime = busyInterval, settleFor
		o.Config.SyncDirection, o.Config.ConflictPolicy = config.DirectionBidirectional, string(pull.FollowRemote)
		o.Config.CommitAuthorName, o.Config.CommitAuthorEmail, o.Config.CommitMessageTemplate = authorOfTheTests, emailOfTheTests, templateOfTests
		o.SyncClock, o.SyncRandom = clock, func() float64 { return 0.5 }
		o.ScanInterval, o.ScanGap = scanEvery, scanGap
		o.Checkout = func(ctx context.Context, options checkout.Options) (checkout.Result, error) {
			options.Git, options.FetchTimeout = f.GitOptions(), time.Minute
			return checkout.Open(ctx, options)
		}
		o.NewPuller = func(options pull.Options) (Puller, error) {
			// The commit of a resolved conflict has the author of the agent.
			author := options.Git.Identity
			options.Git = f.GitOptions()
			options.Git.Identity = author
			puller, err := pull.New(options)
			n := 0
			return pullerFunc(func(ctx context.Context) (pull.Result, error) {
				if does.beforePull != nil {
					does.beforePull(w, n)
				}
				n++
				result, err := puller.Pull(ctx)
				w.mu.Lock()
				defer w.mu.Unlock()
				w.pulls = n
				failure, failed := errors.AsType[*pull.Error](err)
				switch {
				case failed && failure.Reason == pull.ReasonBlocked && w.blocked == 0:
					w.blocked = clock.seconds()
				case err == nil && result.Outcome != pull.UpToDate && result.Outcome != pull.Ahead && w.blocked > 0 && w.moved == 0:
					w.moved = clock.seconds()
				}
				return result, err
			}), err
		}
		o.NewScanner = func(options scan.Options) (Scanner, error) {
			options.Git = f.GitOptions()
			scanner, err := scan.New(options)
			n := 0
			return scannerFunc(func(ctx context.Context) (scan.Result, error) {
				if does.beforeScan != nil {
					does.beforeScan(w, n)
				}
				n++
				return scanner.Scan(ctx)
			}), err
		}
		o.NewCommitter = func(options commit.Options) (Committer, error) {
			options.Git = f.GitOptions()
			return commit.New(options)
		}
		for _, c := range change {
			c(o)
		}
	})
	return w
}

// pulled is how many pulls there were.
func (w *busyWorld) pulled() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pulls
}

// wasBlocked says whether a pull was refused.
func (w *busyWorld) wasBlocked() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.blocked > 0
}

// waited is how long the updates waited for the file.
func (w *busyWorld) waited(t *testing.T) time.Duration {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.blocked == 0 || w.moved == 0 {
		t.Fatalf("no pull was refused, or none moved the checkout after that: %v, %v", w.blocked, w.moved)
	}
	return w.moved - w.blocked
}

// line is what the application writes for the n-th time. Each is longer than the one before, because two scans of a test can fall in the same tick of the clock of
// the file system, and a file that has the length and the times that it had is one that nobody wrote.
func line(n int) string { return fmt.Sprintf("line %d%s\n", n, strings.Repeat(".", max(n, -n))) }

// A file that the application writes all the time never settles, so it is never committed and never out of the way.
func TestAFileThatTheApplicationDoesNotStopWritingDoesNotStopTheSync(t *testing.T) {
	w := newBusyWorld(t, app{beforeScan: func(w *busyWorld, n int) { gittest.Write(t, w.where, jsonA, line(n)) }})
	w.r.waitForLog(t, "1 waiting")

	w.f.Publish(testBranch, map[string]string{jsonA: aOfGit, jsonB: bOfGit})

	w.r.waitForLog(t, "went on without 1 file(s)")
	if b := gittest.Read(t, w.where, jsonB); b != bOfGit {
		t.Errorf("%s has %q, want what the repository has", jsonB, b)
	}
	// The application may be writing it at this moment.
	eventually(t, "what the application writes", func() bool { return strings.HasPrefix(gittest.Read(t, w.where, jsonA), "line ") })
	// It has been written for two intervals and the settle time by then, which is before Synced says after four that the pull is blocked.
	if waited := w.waited(t); waited >= 4*busyInterval || w.moved < 2*busyInterval+settleFor {
		t.Errorf("the updates waited %v for the file, and went on at %v", waited, w.moved)
	}
}

// The time is two intervals and the settle time, from the first of the writes that the scans saw.
func TestAnUpdateDoesNotWaitOnceAFileHasBeenWrittenForTwoIntervalsAndTheSettleTime(t *testing.T) {
	s := &scans{a: &agent{}, tracker: settle.New(settleFor), out: newLeftOut(func(string) bool { return true })}
	s.a.Config.SyncInterval, s.a.Config.SettleTime = busyInterval, settleFor
	began, enough := time.Now(), 2*busyInterval+settleFor
	for written := time.Duration(0); written <= enough; written += time.Second {
		s.tracker.Observe(began.Add(written), []scan.Change{changed(jsonA, scan.Modified, int64(written))})
		if stays := s.stays(jsonA, true); stays != (written >= enough) {
			t.Fatalf("the update goes on without the file after %v: %v, want it to from %v on", written, stays, enough)
		}
	}
}

// Once that is known of a file no update waits for it any more.
func TestAnUpdateDoesNotWaitForAFileThatHasBeenWrittenForLong(t *testing.T) {
	w := newBusyWorld(t, app{
		beforeScan: func(w *busyWorld, n int) { gittest.Write(t, w.where, jsonA, line(n)) },
		beforePull: func(w *busyWorld, n int) {
			if n >= 4 {
				w.f.Publish(testBranch, map[string]string{jsonA: line(-n), jsonB: line(-n)})
			}
		},
	})
	eventually(t, "three updates", func() bool { return w.r.logs.count("went on without 1 file(s)") >= 3 })
	if w.wasBlocked() {
		t.Error("an update waited for the file")
	}
}

// A file that is left out of the commits is never out of the way either, however long it is still, so there is nothing to wait for.
func TestAFileThatIsLeftOutOfTheCommitsDoesNotStopTheSync(t *testing.T) {
	w := newBusyWorld(t, app{beforeScan: func(w *busyWorld, n int) {
		if n == 0 {
			gittest.Write(t, w.where, jsonA, "of this place\n")
		}
	}}, func(o *Options) { o.Config.PathsExclude = []string{jsonA} })
	w.r.waitForLog(t, "no local changes")

	w.f.Publish(testBranch, map[string]string{jsonA: aOfGit, jsonB: bOfGit})

	w.r.waitForLog(t, "went on without 1 file(s)")
	if a, b := gittest.Read(t, w.where, jsonA), gittest.Read(t, w.where, jsonB); a != "of this place\n" || b != bOfGit {
		t.Errorf("%s has %q and %s has %q", jsonA, a, jsonB, b)
	}
	if w.wasBlocked() {
		t.Error("the update waited for the file")
	}
}

// A file that spec.paths leaves out can be hidden from Git here as well. After an update that adds it, it would be a file of the branch, and be committed as
// soon as the spec has it again.
func TestAFileThatTheSpecLeavesOutIsNotLeftWhereGitAddsIt(t *testing.T) {
	const private = "private.env"
	w := newBusyWorld(t, app{beforePull: func(w *busyWorld, n int) {
		switch n {
		case 0:
			gittest.Write(t, w.where, private, "of this place\n")
		case 1:
			w.f.Publish(testBranch, map[string]string{private: aOfGit, jsonB: bOfGit})
		}
	}}, func(o *Options) { o.Config.PathsExclude = []string{private} })

	eventually(t, "more pulls than a file is waited for", func() bool { return w.pulled() > 6 })
	if a, b := gittest.Read(t, w.where, private), gittest.Read(t, w.where, jsonB); a != "of this place\n" || b != "b\n" {
		t.Errorf("%s has %q and %s has %q, want what was there", private, a, jsonB, b)
	}
	if !w.wasBlocked() {
		t.Error("the update did not say that the file is in its way")
	}
}

// An edit that is over is committed, and the conflict policy decides, as if there were no file that is written all the time.
func TestAnUpdateWaitsForAnEditThatCanBeCommitted(t *testing.T) {
	w := newBusyWorld(t, app{beforePull: editAndUpdate(t, 1)})

	w.r.waitForLog(t, "check=Conflict outcome=Passed")
	if a, b := gittest.Read(t, w.where, jsonA), gittest.Read(t, w.where, jsonB); a != aOfGit || b != bOfGit {
		t.Errorf("%s has %q and %s has %q, want what the repository has", jsonA, a, jsonB, b)
	}
	if waited, got := w.waited(t), w.r.logs.count("went on without"); waited != busyInterval || got > 0 {
		t.Errorf("the update waited %v for the edit, and went on without it %d times", waited, got)
	}
}

// editAndUpdate has the application edit a file once, at the moment in which the repository changes it, before the pull with the number.
func editAndUpdate(t *testing.T, at int) func(*busyWorld, int) {
	return func(w *busyWorld, n int) {
		if n == at {
			gittest.Write(t, w.where, jsonA, "an edit\n")
			w.f.Publish(testBranch, map[string]string{jsonA: aOfGit, jsonB: bOfGit})
		}
	}
}

// On a network volume an edit can be found minutes after it was made, when updates have been waiting for the file for long. It was only seen a moment ago
// then, and is no file that the application does not stop writing.
func TestAnUpdateWaitsForAnEditThatWasFoundLate(t *testing.T) {
	for at := range 4 {
		t.Run(fmt.Sprintf("made before pull %d", at+1), func(t *testing.T) {
			t.Parallel()
			w := newBusyWorld(t, app{beforePull: editAndUpdate(t, at+1)}, func(o *Options) {
				o.Config.SyncInterval, o.ScanInterval = settleFor, 6*settleFor
			})
			w.r.waitForLog(t, "check=Conflict outcome=Passed")
			if a, b := gittest.Read(t, w.where, jsonA), gittest.Read(t, w.where, jsonB); a != aOfGit || b != bOfGit {
				t.Errorf("%s has %q and %s has %q, want what the repository has", jsonA, a, jsonB, b)
			}
			if got := w.r.logs.count("went on without"); got > 0 {
				t.Errorf("an update went on without the edit %d times", got)
			}
		})
	}
}

// An edit that is over and cannot be committed for now, as with a wrong key to sign with, is not one that no commit takes. The update waits for it for
// as long as that lasts.
func TestAnUpdateDoesNotGoOnWithoutAnEditWhoseCommitFails(t *testing.T) {
	w := newBusyWorld(t, app{beforePull: editAndUpdate(t, 1)}, func(o *Options) {
		o.NewCommitter = func(commit.Options) (Committer, error) {
			return refusedCommitter{err: &commit.Error{Reason: commit.ReasonSigningFailed, Message: "no key"}}, nil
		}
	})

	eventually(t, "more pulls than a file is waited for", func() bool { return w.pulled() > 6 })
	if a, b := gittest.Read(t, w.where, jsonA), gittest.Read(t, w.where, jsonB); a != "an edit\n" || b != "b\n" {
		t.Errorf("%s has %q and %s has %q, want what was there", jsonA, a, jsonB, b)
	}
	if got := w.r.logs.count("went on without"); got > 0 {
		t.Errorf("an update went on without the edit %d times", got)
	}
}

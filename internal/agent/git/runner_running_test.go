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

package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// runningLog is what the hook Options.Running was told, in order: a command that starts, with the longest it
// may take, and a command that has ended.
type runningLog struct {
	mu     sync.Mutex
	events []string
}

func (l *runningLog) running(timeout time.Duration) func() {
	l.add(fmt.Sprintf("start %s", timeout))
	return func() { l.add("end") }
}

func (l *runningLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *runningLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

func (l *runningLog) want(t *testing.T, want ...string) {
	t.Helper()
	if got := l.snapshot(); !slices.Equal(got, want) {
		t.Errorf("the hook was told %q, want %q", got, want)
	}
}

func TestRunningIsToldWhenARealCommandStartsAndEndsWithTheRunnersTimeout(t *testing.T) {
	r := newRepo(t, outsideWork)
	log := &runningLog{}
	runner := r.runner(func(o *Options) { o.Timeout = 90 * time.Second; o.Running = log.running })

	if _, err := r.run(runner, cmdRevParse, refHead); err != nil {
		t.Fatal(err)
	}

	log.want(t, "start 1m30s", "end")
}

func TestRunningIsToldTheTimeoutOfTheCallAndTheDefaultWhenNeitherSaysOne(t *testing.T) {
	r := newRepo(t, outsideWork)
	log := &runningLog{}
	runner := r.runner(func(o *Options) { o.Timeout = 0; o.Running = log.running })

	if _, err := r.run(runner, cmdRevParse, refHead); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunTimeout(context.Background(), 7*time.Second, cmdRevParse, refHead); err != nil {
		t.Fatal(err)
	}

	log.want(t, "start "+DefaultTimeout.String(), "end", "start 7s", "end")
}

func TestRunningIsToldWhenACommandFailsToo(t *testing.T) {
	r := newRepo(t, outsideWork)
	log := &runningLog{}
	runner := r.runner(func(o *Options) { o.Running = log.running })

	if _, err := r.run(runner, cmdRevParse, "--verify", "refs/heads/does-not-exist"); err == nil {
		t.Fatal("a command for a branch that is not there did not fail")
	}

	log.want(t, "start 1m0s", "end")
}

func TestRunningIsToldWhenACommandIsStoppedAtItsTimeoutAndTheEndIsBeforeTheCallReturns(t *testing.T) {
	log := &runningLog{}
	r := fakeGit(t, tempDir(t), "while :; do :; done", func(o *Options) { o.Running = log.running })

	_, err := r.RunTimeout(context.Background(), 200*time.Millisecond, cmdStatus)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("got %v, want a timeout", err)
	}

	// The end is told once the command has been stopped, and not when the timeout came: until then it was
	// running, and the promise that was made with it has not been kept or broken yet.
	log.want(t, "start 200ms", "end")
}

func TestRunningIsToldBeforeTheGitDirectoryIsLookedAt(t *testing.T) {
	// A volume that does not answer holds the look at the Git directory, and the beat that says how long the
	// command may take is what a watcher of the agent holds that look to.
	r := agentRepo(t)
	r.write("new.txt", "new\n")
	writeInGitDir(t, r, "info/attributes", "* filter=x\n")
	log := &runningLog{}
	runner := r.runner(func(o *Options) { o.VerifyGitDir = true; o.Running = log.running })

	_, err := r.run(runner, stage("new.txt")...)

	if !errors.Is(err, ErrGitDirUntrusted) {
		t.Fatalf("got %v, want the Git directory refused", err)
	}
	log.want(t, "start 1m0s", "end")
}

func TestRunningIsNotToldOfACommandThatIsNotRunBecauseItIsNotAllowed(t *testing.T) {
	r := newRepo(t, outsideWork)
	log := &runningLog{}
	runner := r.runner(func(o *Options) { o.Running = log.running })

	if _, err := r.run(runner, "gc"); err == nil {
		t.Fatal("a command that is not on the list was run")
	}

	log.want(t)
}

func TestARunnerWorksWhenTheHookReturnsNoEnd(t *testing.T) {
	r := newRepo(t, outsideWork)
	runner := r.runner(func(o *Options) { o.Running = func(time.Duration) func() { return nil } })
	if _, err := r.run(runner, cmdRevParse, refHead); err != nil {
		t.Fatal(err)
	}
}

// The time of a call whose output is read is for each part of it, with what is done with that, and not for all of them: a list of many files on
// a slow volume takes as long as it needs. The hook is told so with each, so that the agent does not look stuck.
func TestTheTimeOfACallBeginsAnewWithEachPartOfItsOutput(t *testing.T) {
	const count, limit = 8, 2 * time.Second
	id := strings.Repeat("a", 40)
	for what, c := range map[string]struct {
		output string
		read   func(r *Runner, done func()) error
	}{
		"records": {"a\\0", func(r *Runner, done func()) error {
			return r.EachTimeout(context.Background(), limit, func(string) error { done(); return nil }, "ls-files", "-z")
		}},
		"blobs": {id + " blob 1\\nx\\n", func(r *Runner, done func()) error {
			return r.Blobs(context.Background(), limit, slices.Repeat([]string{id}, count), func(int, int64, io.Reader) error { done(); return nil })
		}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			log := &runningLog{}
			r := fakeGit(t, tempDir(t), "cat > /dev/null; printf '"+strings.Repeat(c.output, count)+"'", func(o *Options) { o.Running = log.running })
			calls := 0

			err := c.read(r, func() { calls++; time.Sleep(300 * time.Millisecond) })

			if err != nil || calls != count {
				t.Errorf("%d of %d parts were given, and the call ended with %v", calls, count, err)
			}
			log.want(t, slices.Repeat([]string{"start 2s", "end"}, count+1)...)
		})
	}
}

// The time is Git's: what is done with a record can take longer than a command may.
func TestWhatIsDoneWithARecordIsNoTimeOfTheCall(t *testing.T) {
	t.Parallel()
	r := fakeGit(t, tempDir(t), "printf 'a\\0b\\0'")
	calls := 0

	err := r.EachTimeout(context.Background(), 500*time.Millisecond, func(string) error { calls++; time.Sleep(time.Second); return nil }, "ls-files", "-z")

	if err != nil || calls != 2 {
		t.Errorf("%d of 2 records were given, and the call ended with %v", calls, err)
	}
}

// A command that says nothing for longer than that is ended, whatever it said before.
func TestACommandThatFallsSilentIsEndedInTheTimeOfOnePart(t *testing.T) {
	const limit = 500 * time.Millisecond
	id := strings.Repeat("a", 40)
	for what, c := range map[string]struct {
		output string
		read   func(r *Runner) error
	}{
		"after a record": {"a\\0b\\0", func(r *Runner) error {
			return r.EachTimeout(context.Background(), limit, func(string) error { return nil }, "ls-files", "-z")
		}},
		"in a blob": {id + " blob 9\\nhalf", func(r *Runner) error {
			return r.Blobs(context.Background(), limit, []string{id}, func(_ int, _ int64, content io.Reader) error {
				_, err := io.Copy(io.Discard, content)
				return err
			})
		}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			r := fakeGit(t, tempDir(t), "printf '"+c.output+"'; sleep 60")
			started := time.Now()

			err := c.read(r)

			if !errors.Is(err, ErrTimeout) {
				t.Errorf("the call = %v, want its time to be over", err)
			}
			if took := time.Since(started); took > 30*time.Second {
				t.Errorf("the call took %s", took)
			}
		})
	}
}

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

package bridge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const interval = 30 * time.Second

// slow is an application whose calls take a time. It keeps when each list and each import began, counted from the start of the loop.
type slow struct {
	*memory
	listTakes, putTakes time.Duration
	start               time.Time
	lists, puts         []time.Duration
	now, most           int
	// onList changes the application at each list.
	onList func()
}

func (s *slow) List(ctx context.Context) ([]Listed, error) {
	s.with(func() {
		s.lists = append(s.lists, time.Since(s.start))
		s.now++
		s.most = max(s.most, s.now)
		if s.onList != nil {
			s.onList()
		}
	})
	time.Sleep(s.listTakes)
	s.with(func() { s.now-- })
	return s.memory.List(ctx)
}

func (s *slow) Put(ctx context.Context, changes []Change, say Say) error {
	s.with(func() { s.puts = append(s.puts, time.Since(s.start)) })
	select {
	case <-time.After(s.putTakes):
		return s.memory.Put(ctx, changes, say)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// passes gives when the passes began, to the second.
func (s *slow) passes() (at []time.Duration) {
	s.with(func() { at = slices.Clone(s.lists) })
	return at
}

// imports gives when the calls of Put began.
func (s *slow) imports() (at []time.Duration) {
	s.with(func() { at = slices.Clone(s.puts) })
	return at
}

// loopOf runs a loop on the world until the test ends or it is stopped, and waits for the end of its first pass.
func loopOf(w *world, after func(Result, error)) (l *Loop, app *slow, stop func()) {
	w.t.Helper()
	if after == nil {
		after = func(Result, error) {}
	}
	app = &slow{memory: w.app, start: time.Now()}
	w.bridge.s.App = app
	l, err := NewLoop(w.bridge, interval, after)
	w.must(err)
	ctx, cancel := context.WithCancel(w.t.Context())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	stop = func() { cancel(); <-done }
	w.t.Cleanup(stop)
	synctest.Wait()
	return l, app, stop
}

func seconds(at ...int) (out []time.Duration) {
	for _, s := range at {
		out = append(out, time.Duration(s)*time.Second)
	}
	return out
}

func TestTheLoopMakesAPassAtOnceAndThenOnItsTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.inStep("a")
		_, app, _ := loopOf(w, nil)
		time.Sleep(time.Second)
		w.app.with(func() { w.app.objects["a"] = body("two") })
		time.Sleep(2*interval + interval/2)
		// The export is made at the second pass, and looked at in a moment. After that nothing is new.
		if want := seconds(0, 30, 31, 61); !slices.Equal(app.passes(), want) {
			t.Errorf("the passes began at %v, want %v", app.passes(), want)
		}
		w.same("a", body("two"))
	})
}

// The agent commits a file one second after it was written at the soonest, so what comes back from Git after that is of somebody who had it.
func TestAPushThatFollowsAnExportAtOnceIsNoConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.inStep("a")
		l, _, _ := loopOf(w, nil)
		w.app.with(func() { w.app.objects["a"] = body("two") })
		time.Sleep(interval + 2*time.Second)
		if got := w.file("a"); got != body("two") {
			t.Fatalf("the file has %q, so this tests nothing", got)
		}
		w.pull("a", body("three"))
		w.must(l.Ask(t.Context()))
		w.same("a", body("three"))
	})
}

// An application can take seconds to say what it has. The file that the pass before wrote is looked at before it is asked.
func TestAPushWhileTheApplicationIsAskedAfterAnExportIsNoConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.inStep("a")
		l, app, _ := loopOf(w, nil)
		w.app.with(func() {
			w.app.objects["a"] = body("two")
			app.listTakes = 5 * time.Second
		})
		// The export is made after 35 seconds, and the application is asked again from the next one on.
		time.Sleep(interval + 5*time.Second + 3*time.Second)
		if got := w.file("a"); got != body("two") || len(app.passes()) != 3 {
			t.Fatalf("the file has %q after the passes at %v, so this tests nothing", got, app.passes())
		}
		w.pull("a", body("three"))
		w.must(l.Ask(t.Context()))
		w.same("a", body("three"))
	})
}

// An application that changes an object at each look would be asked every second, and each time there would be a commit.
func TestAnApplicationThatIsNeverStillIsNotAskedAllTheTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.inStep("a")
		_, app, _ := loopOf(w, nil)
		n := 0
		w.app.with(func() { app.onList = func() { n++; w.app.objects["a"] = body(fmt.Sprint(n)) } })
		time.Sleep(95 * time.Second)
		if want := seconds(0, 30, 31, 61, 62, 92, 93); !slices.Equal(app.passes(), want) {
			t.Errorf("the passes began at %v, want %v", app.passes(), want)
		}
	})
}

// The agent asks right after a pass that is made again soon: what this one writes is looked at in a moment as well.
func TestAPassThatTheAgentAskedForIsMadeAgainSoonAlsoAfterAnEarlyOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.inStep("a")
		l, app, _ := loopOf(w, nil)
		n := 0
		w.app.with(func() { app.onList = func() { n++; w.app.objects["a"] = body(fmt.Sprint(n)) } })
		time.Sleep(32 * time.Second)
		w.must(l.Ask(t.Context()))
		time.Sleep(6 * time.Second)
		if want := seconds(0, 30, 31, 32, 33); !slices.Equal(app.passes(), want) {
			t.Errorf("the passes began at %v, want %v", app.passes(), want)
		}
	})
}

// A pass can take longer than the time between two of them.
func TestTheTimeBetweenTwoPassesBeginsAtTheEndOfTheFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.inStep("a")
		app := &slow{memory: w.app, start: time.Now(), listTakes: 2 * interval}
		w.bridge.s.App = app
		l, err := NewLoop(w.bridge, interval, nil)
		w.must(err)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go l.Run(ctx)
		time.Sleep(4 * interval)
		if want := seconds(0, 90); !slices.Equal(app.passes(), want) {
			t.Errorf("the passes began at %v, want %v", app.passes(), want)
		}
		cancel()
		time.Sleep(2 * interval)
	})
}

func TestTheAgentGetsTheAnswerOfAPassThatBeganAfterItAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.called()
		l, app, _ := loopOf(w, nil)
		app.with(func() { app.listTakes = 5 * time.Second })
		time.Sleep(interval + time.Second)
		// A pass is under way, and may have read the files already.
		w.pull("a", body("git"))
		if err := l.Ask(t.Context()); err != nil {
			t.Errorf("the agent is answered %v", err)
		}
		w.same("a", body("git"))
		if want := seconds(0, 30, 35); !slices.Equal(app.passes(), want) || app.most != 1 {
			t.Errorf("the passes began at %v with %d at once, want %v one after the other", app.passes(), app.most, want)
		}
	})
}

func TestTheAgentIsToldWhatIsNotImported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.app.refused["a"] = errors.New("no such credential")
		l, _, _ := loopOf(w, nil)
		w.pull("a", body("git"))
		if err := l.Ask(t.Context()); err == nil || !strings.Contains(err.Error(), "no such credential") {
			t.Errorf("the agent is answered %v, want the reason", err)
		}
		w.app.with(func() { w.app.listing = errors.New("connection refused") })
		if err := l.Ask(t.Context()); err == nil || !strings.Contains(err.Error(), "connection refused") {
			t.Errorf("the agent is answered %v, want the reason", err)
		}
	})
}

func TestHowLongAPassHasBeenUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.called()
		l, app, _ := loopOf(w, nil)
		app.with(func() { app.listTakes = 20 * time.Second })
		if got := l.Running(); got != 0 {
			t.Errorf("a pass has been under way for %s between two", got)
		}
		time.Sleep(interval + 15*time.Second)
		if got := l.Running(); got != 15*time.Second {
			t.Errorf("the pass has been under way for %s, want 15s", got)
		}
		time.Sleep(6 * time.Second)
		if got := l.Running(); got != 0 {
			t.Errorf("a pass has been under way for %s after its end", got)
		}
	})
}

func TestAllWhoAskDuringAPassShareTheNextOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.called()
		l, app, _ := loopOf(w, nil)
		app.with(func() { app.listTakes = 5 * time.Second })
		time.Sleep(interval + time.Second)
		var all sync.WaitGroup
		for range 5 {
			all.Go(func() {
				if err := l.Ask(t.Context()); err != nil {
					t.Errorf("one who asked is answered %v", err)
				}
			})
		}
		all.Wait()
		if want := seconds(0, 30, 35); !slices.Equal(app.passes(), want) {
			t.Errorf("the passes began at %v, want one for all who asked, %v", app.passes(), want)
		}
	})
}

func TestOneWhoGivesUpDuringAnotherPassIsLetGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.called()
		l, app, _ := loopOf(w, nil)
		app.with(func() { app.listTakes = 20 * time.Second })
		time.Sleep(interval + time.Second)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		began := time.Now()
		if err := l.Ask(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) != time.Second {
			t.Errorf("the agent is answered %v after %s, want that its time is over", err, time.Since(began))
		}
		// Nobody waits for the pass that it asked for.
		time.Sleep(interval)
		if want := seconds(0, 30); !slices.Equal(app.passes(), want) {
			t.Errorf("the passes began at %v, want %v", app.passes(), want)
		}
	})
}

// The agent gives up after its timeout and goes on with its loop, so a pull can write files again.
func TestAPassWhoseAgentGaveUpUsesNoFileThatChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.called()
		l, app, _ := loopOf(w, nil)
		app.with(func() { app.listTakes = 5 * time.Second })
		time.Sleep(time.Second)
		w.pull("a", body("git"))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := l.Ask(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the agent is answered %v, want that its time is over", err)
		}
		time.Sleep(4 * time.Second)
		if w.object("a") != "" {
			t.Errorf("the application has %q of a file that may still be written", w.object("a"))
		}
		// The next pass is made in a moment, sees the same file, and imports it.
		time.Sleep(MinEvery + 6*time.Second)
		w.same("a", body("git"))
	})
}

func TestAnImportGoesOnWhenTheAgentGaveUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		l, app, _ := loopOf(w, nil)
		app.with(func() { app.putTakes = 20 * time.Second })
		w.pull("a", body("git"))
		short, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := l.Ask(short); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the agent is answered %v, want that its time is over", err)
		}
		if err := l.Ask(t.Context()); err != nil {
			t.Errorf("the agent that asks again is answered %v", err)
		}
		w.same("a", body("git"))
		if n := len(app.imports()); n != 1 {
			t.Errorf("%d imports began, want the one that went on", n)
		}
	})
}

// An import that is cut off in the middle leaves an object that nobody can tell from what a person made.
func TestAStopLetsThePassComeToItsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		l, app, stop := loopOf(w, nil)
		app.with(func() { app.putTakes = 20 * time.Second })
		w.app.form = own("x")
		w.pull("a", body("git"))
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { first <- l.Ask(t.Context()) }()
		time.Sleep(time.Second)
		go func() { second <- l.Ask(t.Context()) }()
		synctest.Wait()
		began := time.Now()
		stop()
		if took := time.Since(began); took != 19*time.Second {
			t.Errorf("the stop took %s, want the rest of the import", took)
		}
		if err := <-first; err != nil {
			t.Errorf("the one who asked for the pass is answered %v", err)
		}
		if err := <-second; !errors.Is(err, ErrStopped) {
			t.Errorf("the one who asked for the next is answered %v", err)
		}
		if err := l.Ask(t.Context()); !errors.Is(err, ErrStopped) {
			t.Errorf("one who asks after the end is answered %v", err)
		}
		w.open(Options{})
		w.want(w.called())
	})
}

func TestEachPassIsTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		var told []string
		l, _, stop := loopOf(w, func(r Result, err error) {
			switch {
			case err != nil:
				told = append(told, err.Error())
			case r.NotStarted:
				told = append(told, "not started")
			}
			for _, o := range r.Outcomes {
				told = append(told, string(o.Do)+" "+o.ID)
			}
		})
		w.app.with(func() { w.app.objects["a"] = body("one") })
		if err := l.Ask(t.Context()); err != nil {
			t.Errorf("the agent is answered %v", err)
		}
		w.app.with(func() { w.app.listing = errors.New("down") })
		time.Sleep(MinEvery)
		synctest.Wait()
		stop()
		if len(told) != 3 || told[0] != "not started" || told[1] != exportA || !strings.Contains(told[2], "down") {
			t.Errorf("what was told is %q, want that it has not started, the export and the error", told)
		}
	})
}

// A call for one file can cost seconds and hundreds of MiB, and a credential that is not there will not be there in thirty seconds.
func TestAnImportThatFailsIsTriedLessAndLess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, Options{})
		w.called()
		w.app.refused["a"] = errors.New(noCredential)
		w.pull("a", body("git"))
		var last Result
		l, app, _ := loopOf(w, func(r Result, _ error) { last = r })
		time.Sleep(time.Hour)
		// The first pass waits for a second look at the file.
		at := app.imports()
		if want := seconds(5, 35, 95, 215, 455, 755, 1055); len(at) != 15 || !slices.Equal(at[:len(want)], want) {
			t.Errorf("%d imports, at %v, want 15 that begin with %v", len(at), at, want)
		}
		synctest.Wait()
		w.want(last, "import a: "+noCredential)

		// The agent asks: at once. Another version of the file: at once, and from the start.
		more := func(want int, what string) {
			t.Helper()
			if n := len(app.imports()) - len(at); n != want {
				t.Errorf("%s: %d imports more than in the first hour, want %d", what, n, want)
			}
		}
		if err := l.Ask(t.Context()); err == nil {
			t.Error("the agent is told that all is well")
		}
		more(1, "the agent asked")
		w.pull("a", body("git again"))
		time.Sleep(interval + MinEvery + time.Second)
		more(2, "another version")
		time.Sleep(interval)
		more(3, "the other version once more")
		w.app.with(func() { delete(w.app.refused, "a") })
		time.Sleep(2 * interval)
		w.same("a", body("git again"))
	})
}

func TestAPassThatWroteAFileOrSawOneMoveIsMadeAgainSoon(t *testing.T) {
	wrote, moving := Outcome{Action: Action{Do: Export}}, Outcome{Action: Action{Do: Wait, Why: FileMoving}}
	for _, c := range []struct {
		outcomes []Outcome
		again    time.Duration
	}{
		{outcomes: []Outcome{wrote}, again: time.Second},
		{outcomes: []Outcome{{Action: Action{Do: Export, Why: BothChanged}}}, again: time.Second},
		{outcomes: []Outcome{{Action: Action{Do: RemoveFile}}}, again: time.Second},
		{outcomes: []Outcome{moving}, again: MinEvery},
		// A second look at a file that may be written is not to come too soon.
		{outcomes: []Outcome{wrote, moving}, again: MinEvery},
		{outcomes: []Outcome{moving, wrote}, again: MinEvery},
		{outcomes: []Outcome{{Action: Action{Do: Export}, Err: errFull}}},
		{outcomes: []Outcome{{Action: Action{Do: RemoveFile}, Err: errFull}}},
		{outcomes: []Outcome{{Action: Action{Do: Wait, Why: NotAsked}}}},
		{outcomes: []Outcome{{Action: Action{Do: Import}}}},
		{outcomes: []Outcome{{Action: Action{Do: RemoveObject}}}},
		{outcomes: []Outcome{{Action: Action{Do: Conflict, Why: BothChanged}}}},
		{outcomes: []Outcome{{Action: Action{Do: Agree}}}},
		{},
	} {
		if got := (Result{Outcomes: c.outcomes}).again(); got != c.again {
			t.Errorf("after %v the next pass comes in %s, want %s", c.outcomes, got, c.again)
		}
	}
}

func TestALoopThatWouldTurnTooFastIsRefused(t *testing.T) {
	if _, err := NewLoop(nil, MinEvery-1, nil); err == nil {
		t.Error("the time between two passes is taken")
	}
	if _, err := NewLoop(nil, MinEvery, nil); err != nil {
		t.Errorf("the least time is refused: %v", err)
	}
}

func TestTheFilesAreWholeForAsLongAsOneStillWaits(t *testing.T) {
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if whole(nil) != nil {
		t.Error("a pass that nobody asked for has somebody who waits")
	}
	if !whole([]ask{{ctx: over}, {ctx: t.Context()}})() {
		t.Error("one still waits")
	}
	if whole([]ask{{ctx: over}, {ctx: over}})() {
		t.Error("nobody waits")
	}
}

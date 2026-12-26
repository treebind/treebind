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
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/treebind/treebind/internal/agent/checkout"
	"github.com/treebind/treebind/internal/agent/git"
	"github.com/treebind/treebind/internal/agent/owed"
)

// repair puts right what a pull that was cut off left, before the next one begins (docs/adr/0028). It reads first, and
// writes only when there is something to put right, after the fence has checked the writer lock. It never applies an
// update: it puts the checkout back as it was before the update began, and the pull that follows applies the update with
// every check it has. It returns what it did, in words for the Pull check, also when it fails.
func (p *Puller) repair(ctx context.Context, head string) (string, *Error) {
	state, err := p.indexState(ctx, head)
	if err != nil {
		return "", p.fail(ReasonPullFailed, "the index of the checkout in %s cannot be checked: %v", p.o.Layout.GitDir, err)
	}
	found, present, problem := p.readJournal()
	if state == indexClean && !present {
		return "", nil
	}
	// Both write, so the lock is checked as late as it can be, and not at all when there is nothing to put right.
	if p.o.Fence != nil {
		if err := p.o.Fence(ctx); err != nil {
			return "", p.fail(ReasonRefused, "the checkout was not put right, because the lock could not be checked: %v", err)
		}
	}
	var notes []string
	if state != indexClean {
		note, failure := p.resetIndex(ctx, head, state)
		if failure != nil {
			return "", failure
		}
		notes = append(notes, note)
	}
	if present {
		note, failure := p.recoverUpdate(ctx, head, found, problem)
		if note != "" {
			notes = append(notes, note)
		}
		if failure != nil {
			return strings.Join(notes, "; "), failure
		}
	}
	// The files that were put back, and an index that was made again, are not known to be the ones of the commit: a scan would read them
	// each time. When it cannot be said, that is all that it costs.
	_, _ = p.git.RunTimeout(ctx, p.o.FetchTimeout, "update-index", "-q", "--refresh")
	return strings.Join(notes, "; "), nil
}

// indexStatus says what is wrong with the index, if anything.
type indexStatus int

const (
	// indexClean is an index that can be read and holds what the commit that the checkout is at holds.
	indexClean indexStatus = iota
	// indexStaged is an index that holds something else: a file that is staged, which nothing here stages for long.
	indexStaged
	// indexUnreadable is an index that Git cannot read.
	indexUnreadable
)

// indexState looks at the index with one command that reads it and writes nothing. An error is only for a command that
// was stopped, which says nothing about the index.
func (p *Puller) indexState(ctx context.Context, head string) (indexStatus, error) {
	var err error
	if head == "" {
		// A checkout with no commit has no file in its index: anything there is staged.
		var out git.Result
		out, err = p.git.Run(ctx, "ls-files", "-z", "--cached")
		switch {
		case err == nil && len(out.Stdout) == 0:
			return indexClean, nil
		case err == nil, errors.Is(err, git.ErrOutputLimit):
			return indexStaged, nil
		}
	} else {
		// Exit status 1 is the answer that the index differs from the commit, and any other failure is Git not reading it.
		_, err = p.git.Run(ctx, "diff-index", "--cached", "--quiet", "HEAD")
		if err == nil {
			return indexClean, nil
		}
		if gitErr, ok := errors.AsType[*git.Error](err); ok && gitErr.ExitCode == 1 {
			return indexStaged, nil
		}
	}
	if errors.Is(err, git.ErrCanceled) || errors.Is(err, git.ErrTimeout) {
		return indexClean, err
	}
	return indexUnreadable, nil
}

// resetIndex makes the index what the commit that the checkout is at holds, which is nothing when it has none. It does
// not touch the work tree, so what the application changed stays a change of the application's.
func (p *Puller) resetIndex(ctx context.Context, head string, state indexStatus) (string, *Error) {
	args := []string{"read-tree", "HEAD"}
	what := "the commit the checkout is at (" + short(head) + ")"
	if head == "" {
		args, what = []string{"read-tree", "--empty"}, "empty, as the checkout has no commit"
	}
	if _, err := p.git.Run(ctx, args...); err != nil {
		return "", p.fail(ReasonPullFailed, "the index of the checkout in %s cannot be made again: %v", p.o.Layout.GitDir, err)
	}
	if state == indexUnreadable {
		return "the index could not be read, and was made again from " + what, nil
	}
	return "the index had files staged, which nothing here stages for long, and was reset to " + what, nil
}

// recoverUpdate deals with the journal of an update that was begun. Whatever it finds, it removes the journal, unless
// something could not be done that the next pull is to try again.
func (p *Puller) recoverUpdate(ctx context.Context, head string, j journal, problem error) (string, *Error) {
	if problem == nil && p.o.OweHooks {
		// The files of the update, or some, were on the volume while no agent ran, and an application that started in that time read
		// them. When this cannot be kept, the hooks are told of what differs, as after any other update.
		_ = owed.Try(p.o.Layout.StateDir, j.To)
	}
	switch {
	case problem != nil:
		note := fmt.Sprintf("a journal of an update was found that cannot be used, and was ignored: %v", problem)
		return note, p.dropJournal()
	case head == j.To:
		return fmt.Sprintf("the update to %s had finished, and its journal was removed", short(j.To)), p.dropJournal()
	case head != j.From:
		return fmt.Sprintf("the journal of the update from %s to %s was removed: the checkout is at %s, which is neither",
			commitName(j.From), short(j.To), commitName(head)), p.dropJournal()
	}
	// An update that a release without the check left half applied, and that brings in such a pair, is not undone: the volume
	// holds one file for the two names, so removing what the update added removes the file that was there, which the next scan
	// would commit. The journal stays, so that nothing is committed.
	if refused := p.checkCollisions(ctx, j.To); refused != nil {
		if refused.Reason == ReasonCaseCollision && !p.o.CaseUnknown {
			refused.Message += checkout.StartAgainHint(p.o.Layout.GitDir)
		}
		return "", refused
	}
	return p.undo(ctx, j)
}

// dropJournal removes the journal, and fails when it cannot. A journal that stays keeps the commit step from committing
// anything (docs/adr/0028, commit.Deferred), so a pull that leaves it has not put the update right, and its Pull check
// says so as a failure and not in a note of a check that passed.
func (p *Puller) dropJournal() *Error {
	if err := p.removeJournal(); err != nil {
		return p.fail(ReasonPullFailed,
			"the journal %s of an update that was begun cannot be removed, and while it is there no commit is made: %v",
			filepath.Join(p.o.Layout.StateDir, journalName), err)
	}
	return nil
}

// commitName says a commit for a message, or that there is none.
func commitName(commit string) string {
	if commit == "" {
		return "no commit"
	}
	return short(commit)
}

// touch is one file that an update changes: its mode and id in the commit before and in the commit after, which are
// empty for a commit that has no such file.
type touch struct {
	path             string
	oldMode, newMode string
	oldID, newID     string
}

// undo puts the files that a cut-off update changed back as the commit before has them, as far as they are the agent's own: a file that
// is neither as the update nor as the commit before has it is the application's, and is left. It removes the journal, unless a
// file could not be put back.
func (p *Puller) undo(ctx context.Context, j journal) (string, *Error) {
	// The objects of a commit that was fetched can be lost with the node. The files of it cannot be told from the application's then.
	known, err := p.try(ctx, "rev-parse", "--verify", "--quiet", j.To+"^{commit}")
	if err != nil {
		return "", p.fail(ReasonPullFailed, "the checkout in %s cannot be read: %v", p.o.Layout.GitDir, err)
	}
	if known == "" {
		return fmt.Sprintf("the update from %s to %s was cut off, and the commit is gone, so none of its files was put back, and the next "+
			"pull is Blocked by any that it cannot write over", commitName(j.From), short(j.To)), p.dropJournal()
	}
	undone, err := p.placer(j.parts).Back(ctx, j.From, j.To)
	if err != nil {
		return "", p.fail(ReasonPullFailed, "the files of the update that was cut off cannot be put back: %v", err)
	}
	note := fmt.Sprintf("the update from %s to %s was cut off, and was undone, and the next pull applies it again: %d file(s) put back, %d removed",
		commitName(j.From), short(j.To), undone.Restored, undone.Removed)
	if len(undone.Kept) > 0 {
		note += fmt.Sprintf("; %d file(s) are left as they are, because they are neither as the update nor as the commit before has them, "+
			"and the next pull is Blocked by them: %s", len(undone.Kept), NameSome(undone.Kept))
	}
	return note, p.dropJournal()
}

// chunks splits the names into batches.
func chunks[T any](names []T, size int) func(yield func([]T) bool) {
	return func(yield func([]T) bool) {
		for len(names) > 0 {
			n := min(size, len(names))
			if !yield(names[:n]) {
				return
			}
			names = names[n:]
		}
	}
}

// NameSome names the first few of the files, and how many more there are, for a message. The agent says the files of a
// resolution that were left out with it.
func NameSome(names []string) string {
	shown := names[:min(len(names), maxNamed)]
	text := strings.Join(shown, ", ")
	if more := len(names) - len(shown); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

// rawDiff lists what differs between two trees, a file at a time: a rename is a delete and an add. What Git writes for the list is
// bounded as the output of a command is, because each file of it is held.
func (p *Puller) rawDiff(ctx context.Context, from, to string) ([]touch, error) {
	var files []touch
	var size int64
	err := p.eachTouch(ctx, from, to, func(file touch, listed int) error {
		if size += int64(listed); size > p.git.MaxOutput() {
			return &git.Error{Subcommand: diffTree, Cause: git.ErrOutputLimit, MaxOutput: p.git.MaxOutput()}
		}
		files = append(files, file)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

const diffTree = "diff-tree"

// eachTouch gives each file that differs between two trees as Git lists it, with the bytes that Git wrote for it, and keeps none.
func (p *Puller) eachTouch(ctx context.Context, from, to string, each func(file touch, listed int) error) error {
	return p.eachTouchOf(ctx, nil, each, from, to)
}

// eachTouchOf is eachTouch for what the arguments say to compare, and what the input does.
func (p *Puller) eachTouchOf(ctx context.Context, input io.Reader, each func(file touch, listed int) error, what ...string) error {
	return p.git.EachPairOf(ctx, input, func(header, path string) error {
		// :<old mode> SP <new mode> SP <old id> SP <new id> SP <status>
		meta := strings.Fields(strings.TrimPrefix(header, ":"))
		if len(meta) != 5 {
			return fmt.Errorf("%s wrote %q where a change was expected", diffTree, header)
		}
		file := touch{path: path, oldMode: noMode(meta[0]), newMode: noMode(meta[1]), oldID: meta[2], newID: meta[3]}
		return each(file, len(header)+len(path)+2)
	}, append([]string{diffTree, "-r", "--no-renames", "-z", "--raw", "--no-abbrev"}, what...)...)
}

// noMode turns the mode that Git gives a file that is not there into an empty one.
func noMode(mode string) string {
	if mode == "000000" {
		return ""
	}
	return mode
}

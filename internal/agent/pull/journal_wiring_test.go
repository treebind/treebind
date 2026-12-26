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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/agent/gittest"
)

// The journal is written before the files are put in place and removed after the branch is moved (docs/adr/0028).

// beforeFiles is a stand-in for git that runs what the body says when it is asked for the contents of files, and then is the real one.
func beforeFiles(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(gittest.TempDir(t), "git")
	script := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = --batch ]; then
    %s
  fi
done
exec '%s' "$@"
`, body, gittest.Binary(t))
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheJournalIsThereWhileTheFilesArePutInPlaceAndIsGoneWhenTheUpdateHasEnded(t *testing.T) {
	eachLayout(t, func(t *testing.T, sub string) {
		seen := filepath.Join(gittest.TempDir(t), "seen")
		w := newWorld(t, sub)
		from := w.head()
		journal := filepath.Join(w.l.StateDir, journalName)
		// Copied with what a shell has built in, because the image of the agent has no cp.
		w.puller = puller(t, w.f, w.l, func(o *Options) {
			o.Git.Git = beforeFiles(t, fmt.Sprintf(`while IFS= read -r line; do printf '%%s\n' "$line"; done < '%s' > '%s'`, journal, seen))
		})
		to := w.f.Publish(branchMain, map[string]string{fileA: aChanged})

		got, err := w.pull(t)

		if err != nil || got.Outcome != Advanced {
			t.Fatalf("pull = %+v, %v, want the update applied", got, err)
		}
		data, readErr := os.ReadFile(seen)
		if readErr != nil || !strings.Contains(string(data), `"from":"`+from+`"`) || !strings.Contains(string(data), `"to":"`+to+`"`) {
			t.Errorf("the update had the journal %q, %v, want one with the commits of the update", data, readErr)
		}
		if journalPresent(w) {
			t.Error("the journal is still there after the update was applied")
		}
	})
}

// Releases up to v0.1.0-beta.2 have the version first, take these three fields in any order and no other, and undo the update of the journal
// after a downgrade. That it comes last here tells this agent that no file is there in part.
func TestTheJournalHasTheFieldsOfTheReleasesAndItsVersionLast(t *testing.T) {
	w := newWorld(t, subPath)
	from, to := strings.Repeat("a", 40), strings.Repeat("b", 40)

	if err := w.puller.writeJournal(from, to); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(w.l.StateDir, journalName))
	if want := `{"from":"` + from + `","to":"` + to + `","version":1}` + "\n"; err != nil || string(data) != want {
		t.Errorf("the journal is %q, %v, want %q", data, err, want)
	}
	if j, there, err := w.puller.readJournal(); err != nil || !there || j != (journal{From: from, To: to, Version: 1}) {
		t.Errorf("read %+v, %t, %v, want what was written, with no file in part", j, there, err)
	}
}

func TestAnUpdateThatIsBlockedLeavesNoJournal(t *testing.T) {
	w := newWorld(t, subPath)
	gittest.Write(t, w.l, fileA, edited)
	w.f.Publish(branchMain, map[string]string{fileA: aChanged})

	_, err := w.pull(t)

	wantReason(t, err, ReasonBlocked)
	if journalPresent(w) {
		t.Error("the journal is there after an update that wrote nothing: the next pull would look for files that were never written")
	}
}

func TestTheJournalStaysWhenTheFilesCouldNotBePutInPlace(t *testing.T) {
	// An update can fail in the middle of the files, for a full volume, and the ones that are in place are a part of it.
	w := newWorld(t, subPath)
	w.puller = puller(t, w.f, w.l, func(o *Options) {
		o.Git.Git = beforeFiles(t, `echo "fatal: the objects cannot be read" >&2; exit 1`)
	})
	w.f.Publish(branchMain, map[string]string{fileA: aChanged})

	_, err := w.pull(t)

	wantReason(t, err, ReasonPullFailed)
	if !journalPresent(w) {
		t.Error("the journal was removed after an update that failed: the files that it wrote could not be put back")
	}
}

func TestAnUpdateIsNotAppliedWhenItsJournalCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in a directory that it has no right to")
	}
	w := newWorld(t, subPath)
	before := w.head()
	w.f.Publish(branchMain, map[string]string{fileA: aChanged})
	if err := os.Chmod(w.l.StateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(w.l.StateDir, 0o700) })

	_, err := w.pull(t)

	failure := errorOf(t, err, ReasonPullFailed)
	if !strings.Contains(failure.Message, "its journal cannot be written") {
		t.Errorf("error = %q, want it to say that the journal cannot be written", failure.Message)
	}
	if w.head() != before || gittest.Read(t, w.l, fileA) != contentA {
		t.Error("the update was applied without a journal")
	}
}

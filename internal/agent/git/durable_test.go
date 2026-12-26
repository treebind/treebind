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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// A node can lose its power right after a commit. What was never brought to the disk can then be an empty file, and Git opens no
// repository with an empty object or an empty ref.
func TestWhatACommitWritesIsBroughtToTheDisk(t *testing.T) {
	needGit(t, 2, 36, "is the first with core.fsync")
	r := newRepo(t, outsideWork)
	trace := filepath.Join(r.root, "trace")
	runner := r.runner(func(o *Options) {
		o.Git = r.script("counting", fmt.Sprintf(`GIT_TRACE2_EVENT='%s' exec '%s' "$@"`, trace, r.git))
	})
	many := make([]string, 50)
	for i := range many {
		many[i] = fmt.Sprintf("new-%d.txt", i)
		r.write(many[i], fmt.Sprintf("new %d\n", i))
	}

	for _, step := range []struct {
		writes      string
		least, most int
		args        []string
	}{
		{"the contents of the files at once, and the index", 2, 5, stage(many...)},
		{"the directory, the commit and the branch", 3, 9, []string{subcommandCommit, flagQuiet, "--message=new"}},
		{"a ref", 1, 2, strings.Fields("update-ref refs/treebind/recovery/00000001 HEAD")},
	} {
		_ = os.Remove(trace)
		if _, err := r.run(runner, step.args...); err != nil {
			t.Fatal(err)
		}
		said, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		flushed := 0
		for _, m := range regexp.MustCompile(`"hardware-flush","count":(\d+)`).FindAllSubmatch(said, -1) {
			n, _ := strconv.Atoi(string(m[1]))
			flushed += n
		}
		if flushed < step.least || flushed > step.most {
			t.Errorf("git %s waited for the disk %d times, want %d to %d, for %s", step.args[0], flushed, step.least, step.most, step.writes)
		}
	}
}

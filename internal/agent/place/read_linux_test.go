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
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
)

// The kernel notes the time of a read when the last one is not after the last change, and then holds what it knows of the file until that is on the
// disk. Git reads every file after a first checkout, and tens of thousands of them got the sync container killed for memory (docs/adr/0116).
func TestTheFirstReadOfAFileThatWasPutThereChangesNothing(t *testing.T) {
	const before, changed = "changed.txt", "one\n"
	few := files{before: plain("two\n"), "new.txt": plain("new\n"), "bin/run": program("#!/bin/sh\n"), "link": link("new.txt")}
	many := files{}
	for i := range 40 {
		many[fmt.Sprintf("d/%02d", i)] = plain(fmt.Sprintf("%d\n", i))
	}
	for name, want := range map[string]files{"a few files, brought to the disk one by one": few, "more, brought to it at once": many} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			from, to := r.tree(files{before: plain(changed)}), r.tree(want)
			r.start(from)

			if err := r.files().Put(t.Context(), from, to); err != nil {
				t.Fatal(err)
			}

			for name := range want {
				info, err := os.Lstat(r.at(name))
				if err != nil {
					t.Fatal(err)
				}
				stat := info.Sys().(*syscall.Stat_t)
				read, change := time.Unix(stat.Atim.Unix()), time.Unix(stat.Ctim.Unix())
				if !read.After(change) || !read.After(info.ModTime()) {
					t.Errorf("%s: last read %v, changed %v, written %v: the next read is noted", name, read, change, info.ModTime())
				}
				if now := time.Now(); info.ModTime().After(now) || read.After(now.Add(2*time.Minute)) {
					t.Errorf("%s: written %v, last read %v, and it is %v", name, info.ModTime(), read, now)
				}
			}
			r.has(want)
		})
	}
}

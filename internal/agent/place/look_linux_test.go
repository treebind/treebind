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

package place

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What the application does to a file after it was compared is seen right before the file is taken away or replaced, also when the size and
// the time of the file are as they were.
func TestAFileThatChangedSinceItWasFoundIsLeft(t *testing.T) {
	const name, mine = "a", "ONE"
	for what, do := range map[string]func(path string, was os.FileInfo) error{
		"it is written": func(path string, _ os.FileInfo) error { return os.WriteFile(path, []byte(mine), 0o644) },
		"it is written and has its time back": func(path string, was os.FileInfo) error {
			return errors.Join(os.WriteFile(path, []byte(mine), 0o644), os.Chtimes(path, was.ModTime(), was.ModTime()))
		},
		"it is replaced, with its size and its time": func(path string, was os.FileInfo) error {
			other := path + "-other"
			return errors.Join(os.WriteFile(other, []byte(mine), 0o644), os.Chtimes(other, was.ModTime(), was.ModTime()), os.Rename(other, path))
		},
		"it is made executable":       func(path string, _ os.FileInfo) error { return os.Chmod(path, 0o755) },
		"it is removed":               func(path string, _ os.FileInfo) error { return os.Remove(path) },
		"a directory takes its place": func(path string, _ os.FileInfo) error { return errors.Join(os.Remove(path), os.Mkdir(path, 0o755)) },
	} {
		for step, run := range map[string]func(*item) (bool, error){"take": (*item).take, "put": (*item).put} {
			t.Run(step+", "+what, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				path := filepath.Join(dir, name)
				if err := errors.Join(os.WriteFile(path, []byte("one"), 0o644), os.WriteFile(filepath.Join(dir, asideOf(name)), []byte("two"), 0o644)); err != nil {
					t.Fatal(err)
				}
				// The clock of a file system ticks every few milliseconds.
				time.Sleep(20 * time.Millisecond)
				work, err := os.OpenRoot(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = work.Close() }()
				m := &mover{work: work, open: map[string]*directory{}}
				defer func() { _ = m.release() }()
				in, err := m.directory(".", false)
				if err != nil {
					t.Fatal(err)
				}
				found, err := in.names.Lstat(name)
				if err != nil {
					t.Fatal(err)
				}
				if err := do(path, found); err != nil {
					t.Fatal(err)
				}
				before, gone := os.Lstat(path)

				did, err := run(&item{change: change{path: name}, in: in, found: found})

				if did || err != nil {
					t.Errorf("it said %t and %v, want that it left the file", did, err)
				}
				after, still := os.Lstat(path)
				if (gone == nil) != (still == nil) || gone == nil && !os.SameFile(before, after) {
					t.Errorf("the path has %v (%v), and had %v (%v)", after, still, before, gone)
				}
			})
		}
	}
}

// A release wrote the files in parts. One that the application makes shorter while it is compared is not the start of anything.
func TestAFileThatGetsShorterWhileItIsReadIsNotTheStartOfAnother(t *testing.T) {
	start, err := sameStart(strings.NewReader("on"), strings.NewReader("one of these"), 3)
	if start || err != nil {
		t.Errorf("sameStart gave %v, %v", start, err)
	}
}

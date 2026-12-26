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
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// The look before a new file gets its name cannot see one that the application makes right after it. The rename does not replace it.
func TestANewFileNeverTakesTheNameOfOneThatIsThere(t *testing.T) {
	const aside, name = "aside", "name"
	for kind, plant := range map[string]func(path string) error{
		"a file":      func(path string) error { return os.WriteFile(path, []byte("theirs"), 0o644) },
		"a link":      func(path string) error { return os.Symlink("elsewhere", path) },
		"a directory": func(path string) error { return os.Mkdir(path, 0o755) },
	} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, aside), []byte("ours"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := plant(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			in, err := os.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = in.Close() }()

			err = renameNew(in, aside, name)

			if errors.Is(err, errors.ErrUnsupported) {
				t.Skip("the volume of the test cannot do it")
			}
			if !errors.Is(err, fs.ErrExist) {
				t.Errorf("error = %v, want one that says that the name is taken", err)
			}
			if after, err := os.Lstat(filepath.Join(dir, name)); err != nil || !os.SameFile(before, after) {
				t.Errorf("another is there now, %v", err)
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
			if err := renameNew(in, aside, name); err != nil {
				t.Errorf("a name that is free: %v", err)
			}
		})
	}
}

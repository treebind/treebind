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

package statefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestAFileOfTheStateDirectoryIsReplacedWholeAndIsTheAgentsAlone(t *testing.T) {
	const name = "a-state"
	dir := t.TempDir()
	// What a kill between the two steps leaves is written over.
	if err := os.WriteFile(filepath.Join(dir, name+".new"), []byte("a longer one that a kill has left"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"first\n", "second, and longer\n", "3\n"} {
		if err := Write(dir, name, []byte(content)); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != content {
			t.Errorf("the file has %q, %v, want %q", data, err, content)
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, %v, want 0600", info.Mode(), err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Errorf("the directory holds %v, %v, want the file alone", entries, err)
		}
	}
}

func TestAFileThatCannotTakeItsPlaceLeavesNothingBehindAndTheOneBefore(t *testing.T) {
	const name = "a-state"
	dir := t.TempDir()
	// A directory is no place for a file.
	if err := os.MkdirAll(filepath.Join(dir, name, "inside"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := Write(dir, name, []byte("x")); err == nil {
		t.Error("the file was written where a directory is")
	}

	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Errorf("the directory holds %v, %v, want what was there", entries, err)
	}
	if err := Write(filepath.Join(dir, "gone"), name, nil); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v for a state directory that is not there", err)
	}
}

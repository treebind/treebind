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

package sqlite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The files beside a database say whether an application has it open, and whether it holds changes that the database does not have.
func TestTheFilesBesideADatabaseSayWhetherItIsOpenAndInUse(t *testing.T) {
	const name = "app.db"
	hot, wal := "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7 pages", "\x37\x7f\x06\x82 frames"
	for _, tc := range []struct {
		what   string
		files  map[string]string
		is     bool
		open   []string
		beside string
	}{
		{"alone", map[string]string{name: Header}, true, nil, ""},
		{"with an empty log", map[string]string{name: Header, name + WALSuffix: ""}, true, []string{name + WALSuffix}, ""},
		{"with a log", map[string]string{name: Header, name + WALSuffix: wal}, true, []string{name + WALSuffix}, name + WALSuffix},
		{"with an index of a log", map[string]string{name: Header, name + SHMSuffix: "index"}, true, []string{name + SHMSuffix}, ""},
		{"in a transaction", map[string]string{name: Header, name + JournalSuffix: hot}, true, []string{name + JournalSuffix}, name + JournalSuffix},
		{"after a transaction", map[string]string{name: Header, name + JournalSuffix: strings.Repeat("\x00", 512)}, true, nil, ""},
		{"gone, with its log", map[string]string{name + WALSuffix: wal}, true, []string{name + WALSuffix}, name + WALSuffix},
		{"another file", map[string]string{name: "a text that is no database", name + WALSuffix: "text"}, false,
			[]string{name + WALSuffix}, name + WALSuffix},
		{"nothing", nil, false, nil, ""},
	} {
		t.Run(tc.what, func(t *testing.T) {
			dir := t.TempDir()
			for file, content := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()

			if is, err := Is(root, name); err != nil || is != tc.is {
				t.Errorf("Is = %v, %v, want %v", is, err, tc.is)
			}
			if open, err := Open(root, name); err != nil || !slices.Equal(open, tc.open) {
				t.Errorf("Open = %q, %v, want %q", open, err, tc.open)
			}
			if beside, err := InUse(root, name); err != nil || beside != tc.beside {
				t.Errorf("InUse = %q, %v, want %q", beside, err, tc.beside)
			}
		})
	}
}

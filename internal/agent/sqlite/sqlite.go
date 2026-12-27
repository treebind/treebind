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

// Package sqlite tells the SQLite databases on the volume that are in use.
//
// A database in use is not one file: what the application has written can be in a file beside it, and the database
// file can hold half of a transaction. A copy of it alone, however long the file has been still, can be old or broken,
// so the agent does not commit it (docs/adr/0052). Another one in the place of a database that is only open is broken by what
// the application writes beside it from then on, so an update does not replace that (docs/adr/0111). SQLite is the database that
// is told, by what its files hold and not by what they are called: a name alone never leaves a file out.
package sqlite

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/treebind/treebind/internal/agent/paths"
)

const (
	// Header is how every SQLite database file begins.
	Header = "SQLite format 3\x00"
	// journalHeader is the length of the header of a rollback journal, which journal_mode=PERSIST writes over with
	// zeroes when a transaction is done.
	journalHeader = 28

	// The files that SQLite keeps beside a database, by what it adds to the name: the rollback journal, the
	// write-ahead log and the index of that log in shared memory.
	JournalSuffix = "-journal"
	WALSuffix     = "-wal"
	SHMSuffix     = "-shm"
)

// begins is how the files begin that a database can be read with when it is opened next, by what is added to its name.
var begins = map[string][]string{
	WALSuffix:     {"\x37\x7f\x06\x82", "\x37\x7f\x06\x83"},
	JournalSuffix: {"\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"},
}

// Database is a SQLite database that is in use.
type Database struct {
	// Path is the database file, and Beside the file that says it is in use. Both are relative to the directory that
	// was looked in, with slashes.
	Path, Beside string
}

// Of returns the path of the database that SQLite keeps a file of the name beside, and nothing for any other name. It does not
// say that there is one.
func Of(path string) string {
	for _, suffix := range []string{JournalSuffix, WALSuffix, SHMSuffix} {
		if name, ok := strings.CutSuffix(path, suffix); ok && name != "" && !strings.HasSuffix(name, "/") {
			return name
		}
	}
	return ""
}

// Look says whether a file of the work tree is left out because of a SQLite database: DatabaseSidecar for a
// file that SQLite keeps beside a database, LiveDatabase for a database that is in use, and Synced for every other
// file. The database that it returns is the one in question, and its Beside is empty when it is not in use. The path
// is one that a scan lists, of a regular file that is there.
//
// A database is in use when its write-ahead log is not empty, or when its rollback journal has a header that is not
// all zeroes. The log holds changes that the database file does not have, and the journal says that a transaction may
// have written a part of itself to the file.
func Look(root *os.Root, path string) (paths.Reason, Database, error) {
	if name := Of(path); name != "" {
		is, err := isDatabase(root, name)
		if err != nil {
			return "", Database{}, err
		}
		if is {
			beside, err := InUse(root, name)
			return paths.DatabaseSidecar, Database{Path: name, Beside: beside}, err
		}
	}
	// Most files have nothing beside them, so that is looked at first, and the file is read only when something is.
	beside, err := InUse(root, path)
	if err != nil || beside == "" {
		return paths.Synced, Database{}, err
	}
	is, err := isDatabase(root, path)
	if err != nil || !is {
		return paths.Synced, Database{}, err
	}
	return paths.LiveDatabase, Database{Path: path, Beside: beside}, nil
}

// InUse returns the file that says that a database of the name is in use, as Look tells it, or nothing.
func InUse(root *os.Root, name string) (string, error) {
	size, err := sizeOf(root, name+WALSuffix)
	if err != nil {
		return "", err
	}
	if size > 0 {
		return name + WALSuffix, nil
	}
	return journal(root, name)
}

// Open returns the files that say that an application has a database of the name open, or was killed when it had: the write-ahead log and
// its index, also with nothing in them, because SQLite removes both when the last one closes the database, and the journal of a transaction. An
// application that has a database without a write-ahead log open and does nothing with it leaves no sign.
func Open(root *os.Root, name string) ([]string, error) {
	var signs []string
	for _, suffix := range []string{WALSuffix, SHMSuffix} {
		info, err := root.Lstat(filepath.FromSlash(name + suffix))
		if err != nil && !notThere(err) {
			return nil, err
		}
		if err == nil && info.Mode().IsRegular() {
			signs = append(signs, name+suffix)
		}
	}
	hot, err := journal(root, name)
	if hot != "" {
		signs = append(signs, hot)
	}
	return signs, err
}

// Is says whether there is a database of the name. One that is gone, or that has nothing in it, is told by the log or the journal that it has
// left, because SQLite reads that with the next database that gets the name.
func Is(root *os.Root, name string) (bool, error) {
	is, err := isDatabase(root, name)
	if is || err != nil {
		return is, err
	}
	if size, err := sizeOf(root, name); err != nil || size > 0 {
		return false, err
	}
	for suffix, all := range begins {
		found, err := start(root, name+suffix, len(all[0]))
		if err != nil && !errors.Is(err, fs.ErrPermission) {
			return false, err
		}
		if slices.Contains(all, string(found)) {
			return true, nil
		}
	}
	return false, nil
}

// journal returns the rollback journal of a database of the name when it is that of a transaction.
func journal(root *os.Root, name string) (string, error) {
	size, err := sizeOf(root, name+JournalSuffix)
	if err != nil || size == 0 {
		return "", err
	}
	header, err := start(root, name+JournalSuffix, journalHeader)
	switch {
	case errors.Is(err, fs.ErrPermission):
		// A journal that cannot be read may be that of a transaction.
		return name + JournalSuffix, nil
	case err != nil:
		return "", err
	case slices.ContainsFunc(header, func(b byte) bool { return b != 0 }):
		return name + JournalSuffix, nil
	}
	return "", nil
}

// isDatabase reports whether the file is a SQLite database. One that the agent cannot read is not told, and Git says
// what is wrong with it when it is to be committed.
func isDatabase(root *os.Root, name string) (bool, error) {
	size, err := sizeOf(root, name)
	if err != nil || size < int64(len(Header)) {
		return false, err
	}
	header, err := start(root, name, len(Header))
	if errors.Is(err, fs.ErrPermission) {
		return false, nil
	}
	return string(header) == Header, err
}

// sizeOf is the size of a regular file, and zero for a path where there is none. A link is not followed.
func sizeOf(root *os.Root, name string) (int64, error) {
	info, err := root.Lstat(filepath.FromSlash(name))
	if notThere(err) {
		return 0, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return 0, err
	}
	return info.Size(), nil
}

// start reads the first bytes of a file, fewer when the file has fewer, and none when it is gone.
func start(root *os.Root, name string, length int) ([]byte, error) {
	// Without O_NONBLOCK, the open of a pipe that took the place of the file would wait for a writer.
	f, err := root.OpenFile(filepath.FromSlash(name), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if notThere(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, length)
	n, err := io.ReadFull(f, buf)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return buf[:n], err
}

// notThere reports whether an error says that there is no file of the name. A name that is too long, which a name
// with a suffix can be, is the name of no file.
func notThere(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG)
}

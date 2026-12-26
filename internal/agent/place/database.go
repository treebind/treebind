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
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"

	"github.com/treebind/treebind/internal/agent/sqlite"
)

// verdict is what a move does with a SQLite database.
//
// A database and the files that SQLite keeps beside it are one thing. What an application has written can be in any of them, and one of them with
// another of another time is a broken database. So a move puts all of them in their place or none, and decides that once.
type verdict int

const (
	// noDatabase is for every other file.
	noDatabase verdict = iota
	// putsAll is for a database that no application has open, and that is as one of the commits has it.
	putsAll
	// waitsForAll is for one that is in the way, and leavesAll for one that the move goes on without.
	waitsForAll
	leavesAll
)

// checksOfADatabase is in how many checks in a row a database has to be open until an update goes on without it. A transaction is over by then, and an
// application that has it open for good is not waited for.
const checksOfADatabase = 3

// asDatabase says what is at the place of a file when the other files of its database count too. is is what was found of the file alone, and stays what it
// is for a file that is of none.
func (m *mover) asDatabase(ctx context.Context, i *item, is state) (state, error) {
	name, err := m.databaseOf(i)
	if err != nil || name == "" {
		return is, err
	}
	i.database = path.Join(path.Dir(i.path), name)
	if i.verdict = m.databases[i.database]; i.verdict == noDatabase {
		if i.verdict, err = m.decide(ctx, i, is); err != nil {
			return neither, err
		}
		m.databases[i.database] = i.verdict
	}
	switch {
	case i.verdict != putsAll:
		return neither, nil
	case is == neither && i.path != i.database && (i.found == nil || i.found.Mode().IsRegular()):
		// SQLite has removed the file when the database was closed, or has written zeroes over it.
		return before, nil
	}
	return is, nil
}

// databaseOf returns the name of the database that the file is, or that SQLite keeps it beside, and nothing for a file that is of none.
func (m *mover) databaseOf(i *item) (string, error) {
	if i.in == nil {
		return "", nil
	}
	base := i.base()
	if name := sqlite.Of(base); name != "" {
		// The move can have taken the database away by now.
		if m.databases[path.Join(path.Dir(i.path), name)] != noDatabase {
			return name, nil
		}
		if is, err := sqlite.Is(i.in.names, name); is || err != nil {
			return name, err
		}
	}
	if i.sqlite {
		return base, nil
	}
	if i.found == nil {
		if is, err := sqlite.Is(i.in.names, base); is || err != nil {
			return base, err
		}
	}
	return "", nil
}

// decide says what the move does with the database of the file, of which is is what was found.
func (m *mover) decide(ctx context.Context, i *item, is state) (verdict, error) {
	database := i
	if i.path != i.database {
		var err error
		if database, is, err = m.at(ctx, i.in, i.database); err != nil {
			return noDatabase, err
		}
	}
	open, err := m.opened(ctx, i)
	if err != nil {
		return noDatabase, err
	}
	inGit := !database.old.none()
	switch {
	case !open && is != neither:
		return putsAll, nil
	case m.back || m.o.Leave == nil:
		return waitsForAll, nil
	case m.o.Leave(i.database, inGit):
		return leavesAll, nil
	case !open:
		// It has an edit, which a commit takes.
		return waitsForAll, nil
	}
	if m.dry {
		m.used[i.database] = true
		m.checks[i.database]++
	}
	if !inGit || m.checks[i.database] < checksOfADatabase {
		// One that Git does not have may be hidden from it here, and is not to become a file of the branch.
		return waitsForAll, nil
	}
	if !database.new.none() && database.new != database.old {
		// The next commit takes one with nothing to be written to it, and would undo with that what the update brings.
		if inUse, err := sqlite.InUse(i.in.names, path.Base(i.database)); err != nil || inUse == "" {
			return waitsForAll, err
		}
	}
	return leavesAll, nil
}

// opened says whether an application has the database of the file open, or was killed when it had. A file beside the database that is as one of the commits has
// it says nothing: somebody committed it, and no application has written it here.
func (m *mover) opened(ctx context.Context, i *item) (bool, error) {
	signs, err := sqlite.Open(i.in.names, path.Base(i.database))
	if err != nil {
		return false, err
	}
	for _, sign := range signs {
		sign = path.Join(path.Dir(i.database), sign)
		_, is, err := m.at(ctx, i.in, sign)
		if err != nil {
			return false, err
		}
		if is == neither {
			m.signs[i.database] = sign
			return true, nil
		}
	}
	return false, nil
}

// at gives what the commits have at the path, which is one in the directory, and what is there.
func (m *mover) at(ctx context.Context, in *directory, name string) (i *item, is state, err error) {
	i = &item{change: change{path: name}, in: in}
	if i.old, err = m.entryOf(ctx, m.from, name); err != nil {
		return nil, neither, err
	}
	if i.new, err = m.entryOf(ctx, m.to, name); err != nil {
		return nil, neither, err
	}
	i.found, err = in.names.Lstat(i.base())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		i.found = nil
		return i, m.nothing(i.change), nil
	case err != nil, i.old.none() && i.new.none():
		return i, neither, err
	}
	if is, err = m.compare(ctx, i); errors.Is(err, fs.ErrPermission) {
		// What the agent may not look at can be anything.
		return i, neither, nil
	}
	return i, is, err
}

// entryOf gives the file or the link that the commit has at the path, and none for a directory, a submodule, or when there is no commit.
func (m *mover) entryOf(ctx context.Context, commit, name string) (entry, error) {
	if commit == "" {
		return entry{}, nil
	}
	found, err := m.o.Git.List(ctx, "ls-tree", "-z", "--full-tree", commit, "--", ":(literal)"+name)
	if err != nil || len(found) != 1 {
		return entry{}, err
	}
	// <mode> SP <type> SP <id> TAB <path>
	about, _, _ := strings.Cut(found[0], "\t")
	fields := strings.Fields(about)
	if len(fields) != 3 || fields[1] != "blob" {
		return entry{}, nil
	}
	return entry{mode: fields[0], id: fields[2]}, nil
}

// begin keeps the first bytes of what is written to it, as many as the header of a database has.
type begin struct {
	bytes [len(sqlite.Header)]byte
	n     int
}

func (b *begin) Write(p []byte) (int, error) {
	b.n += copy(b.bytes[b.n:], p)
	return len(p), nil
}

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
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/treebind/treebind/internal/agent/git"
	"github.com/treebind/treebind/internal/agent/sqlite"
)

// state is what is at the place of a file, told by what the two commits of a move have there.
type state int

// looks is how many times a file is compared that is saved again and again as it is.
const looks = 3

const (
	// neither is something that the application has there, or that it has removed what was.
	neither state = iota
	// before is the file of the commit before, or nothing when that has none.
	before
	// after is the file of the commit after, or nothing when that has none.
	after
)

// item is a file of a move, with what is at its place.
type item struct {
	change
	// in is the directory of the file, or nil when it is not there.
	in *directory
	// found is what is at its place, or nil for nothing.
	found fs.FileInfo
	// sqlite says that what was found begins as a SQLite database does, database is the one that the file is of, or empty, and verdict what the move
	// does with that.
	sqlite   bool
	database string
	verdict  verdict
}

func (i *item) base() string { return path.Base(i.path) }

// look says what is at the place of the file. When something is in the way of the directory of the file, the item has the path of that. What
// the agent may not look at can be anything, so it is the application's, and so is every file of a database that is.
func (m *mover) look(ctx context.Context, c change) (*item, state, error) {
	i := &item{change: c}
	is, err := m.lookAt(ctx, i)
	if err == nil && is != after && i.path == c.path {
		is, err = m.asDatabase(ctx, i, is)
	}
	switch {
	case errors.Is(err, fs.ErrPermission):
		return i, neither, nil
	case m.back && errors.Is(err, syscall.ENAMETOOLONG):
		// The volume cannot have a file with the name.
		return i, m.nothing(c), nil
	}
	return i, is, err
}

// lookAt goes through no link, and unless nothing is to be written it removes what a move that was killed has left beside the place.
func (m *mover) lookAt(ctx context.Context, i *item) (is state, err error) {
	i.in, err = m.directory(path.Dir(i.path), false)
	if inTheWay, blocked := errors.AsType[*notDirectory](err); blocked {
		if goes, err := m.goesFirst(ctx, inTheWay.path); err != nil || goes || i.new.none() {
			return m.nothing(i.change), err
		}
		i.path = inTheWay.path
		return neither, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return m.nothing(i.change), nil
	}
	if err != nil {
		return neither, err
	}
	if !m.dry {
		if err := i.in.names.Remove(asideOf(i.base())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return neither, err
		}
	}
	i.found, err = i.in.names.Lstat(i.base())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		i.found = nil
		return m.nothing(i.change), nil
	case err != nil:
		return neither, err
	case !i.found.IsDir():
		return m.compare(ctx, i)
	case i.new.none(), i.new.submodule():
		// A commit has files and no directories: the file that goes is not there.
		return after, nil
	case i.old.none():
		return m.lookInside(ctx, i)
	}
	return neither, nil
}

// whileStill runs what is done to a file only as long as it is as it was found, and returns whether it was done. When the file is another by
// now it is compared again, because an application can save a file as it is, or give it another time.
func (m *mover) whileStill(ctx context.Context, i *item, do func() (bool, error)) (bool, error) {
	for range looks {
		if i.verdict == putsAll {
			// The application can have opened the database since.
			if open, err := m.opened(ctx, i); err != nil || open {
				return false, err
			}
		}
		if done, err := do(); done || err != nil {
			return done, err
		}
		now, err := i.in.names.Lstat(i.base())
		if errors.Is(err, fs.ErrNotExist) || i.found == nil || i.found.IsDir() {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		i.found = now
		if is, err := m.compare(ctx, i); err != nil || is != before {
			return false, err
		}
	}
	return false, nil
}

// nothing is the state of a file that is not there.
func (m *mover) nothing(c change) state {
	switch {
	case c.new.none():
		return after
	case c.old.none(), m.o.Parts:
		return before
	}
	return neither
}

// goesFirst says, when nothing is written, whether the commit before has a file or a link at the path. It goes before the files come that
// are below the path, unless it is one to leave.
func (m *mover) goesFirst(ctx context.Context, name string) (bool, error) {
	if !m.dry || m.from == "" || m.left[name] {
		return false, nil
	}
	if m.last.path != name {
		found, err := m.entryOf(ctx, m.from, name)
		if err != nil {
			return false, err
		}
		m.last.path, m.last.goes = name, !found.none()
	}
	return m.last.goes, nil
}

// lookInside is the state of a file that is new when a directory is at its place: one that has nothing in it but directories is as good as
// nothing, and when nothing is written so is one with the files of the commit before, which go before the file comes.
func (m *mover) lookInside(ctx context.Context, i *item) (state, error) {
	goes := map[string]bool{}
	if m.dry && m.from != "" {
		names, err := m.o.Git.List(ctx, "ls-tree", "-r", "-z", "--name-only", "--full-tree", m.from, "--", ":(literal)"+i.path)
		if err != nil {
			return neither, err
		}
		for _, name := range names {
			goes[name] = true
		}
	}
	err := hollow(i.in, i.path, goes, false)
	if errors.Is(err, syscall.ENOTEMPTY) {
		return neither, nil
	}
	if len(goes) > 0 {
		m.replaced = append(m.replaced, i.path)
	}
	return before, err
}

// compare says which of the commits has the file, or the link, that was found. It takes the id that Git would give the content, so that a
// file of any size is compared with nothing of it held.
func (m *mover) compare(ctx context.Context, i *item) (state, error) {
	like, link := cmp.Or(i.old.id, i.new.id), i.found.Mode()&fs.ModeSymlink != 0
	var sum hash.Hash
	switch {
	case link:
		target, err := i.in.names.Readlink(i.base())
		if err != nil {
			return neither, err
		}
		sum = hashOf(like, int64(len(target)))
		_, _ = io.WriteString(sum, target)
	case i.found.Mode().IsRegular():
		file, err := i.read()
		if err != nil || file == nil {
			return neither, err
		}
		defer func() { _ = file.Close() }()
		sum = hashOf(like, i.found.Size())
		begins := &begin{}
		if _, err := io.Copy(io.MultiWriter(sum, begins), file); err != nil {
			return neither, err
		}
		i.sqlite = string(begins.bytes[:]) == sqlite.Header
	default:
		return neither, nil
	}
	id := hex.EncodeToString(sum.Sum(nil))
	is := func(e entry) bool {
		executable := i.found.Mode()&0o100 != 0
		return e.id == id && (e.mode == modeLink) == link && (link || m.o.IgnoreMode || (e.mode == modeExecutable) == executable)
	}
	switch {
	case is(i.new):
		return after, nil
	case is(i.old):
		return before, nil
	case !m.o.Parts || link:
		return neither, nil
	}
	// The commit that the update goes to is the one before for what undoes it.
	written := i.new
	if m.back {
		written = i.old
	}
	start, err := m.startOf(ctx, i, written)
	if err != nil || !start {
		return neither, err
	}
	return before, nil
}

// read opens the file that was found, and gives none when another is there by now. It does not wait at a pipe.
func (i *item) read() (*os.File, error) {
	file, err := i.in.names.OpenFile(i.base(), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info, err := file.Stat(); err != nil || !os.SameFile(info, i.found) {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// startOf says whether the file that was found is the start of the one that Git was writing, which is what a write that was cut off leaves.
// A file with nothing in it is the start of any.
func (m *mover) startOf(ctx context.Context, i *item, written entry) (start bool, err error) {
	if written.none() || written.mode == modeLink || written.submodule() {
		return false, nil
	}
	file, err := i.read()
	if err != nil || file == nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	err = m.o.Git.Blobs(ctx, m.o.Timeout, []string{written.id}, func(_ int, size int64, content io.Reader) error {
		if i.found.Size() >= size {
			return nil
		}
		start, err = sameStart(file, content, i.found.Size())
		return err
	})
	return start, err
}

// sameStart says whether the two have the same first bytes, as many as are given.
func sameStart(a, b io.Reader, n int64) (bool, error) {
	one, two := make([]byte, 32<<10), make([]byte, 32<<10)
	for n > 0 {
		part := min(n, int64(len(one)))
		if _, err := io.ReadFull(a, one[:part]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				// The application has made it shorter since it was looked at.
				err = nil
			}
			return false, err
		}
		if _, err := io.ReadFull(b, two[:part]); err != nil {
			return false, err
		}
		if !bytes.Equal(one[:part], two[:part]) {
			return false, nil
		}
		n -= part
	}
	return true, nil
}

// hashOf begins the id of a file with the size, of the kind that the other id is of.
func hashOf(like string, size int64) hash.Hash {
	sum := git.FormatOf(like).New()
	_, _ = fmt.Fprintf(sum, "blob %d\x00", size)
	return sum
}

// still says whether what is at the place of the file is what was found. It cannot tell a write that leaves the size as it was and falls in the
// same tick of the clock of the file system, a few milliseconds, as the one before it.
func (i *item) still() (bool, error) {
	if there, err := i.in.inPlace(); err != nil || !there {
		return false, err
	}
	now, err := i.in.names.Lstat(i.base())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return i.found == nil, nil
	case err != nil:
		return false, err
	case i.found == nil:
		return false, nil
	case i.found.IsDir():
		return now.IsDir(), nil
	}
	return os.SameFile(i.found, now) && i.found.Size() == now.Size() && i.found.Mode() == now.Mode() &&
		i.found.ModTime().Equal(now.ModTime()) && changedAt(i.found) == changedAt(now), nil
}

// take removes the file, and returns false when what is there is not what was found: the application has changed or removed it since.
// Between this look and the removal is the time of a system call.
func (i *item) take() (bool, error) {
	same, err := i.still()
	if err != nil || !same {
		return false, err
	}
	err = i.in.names.Remove(i.base())
	return err == nil, err
}

// put gives the file its name, and returns false as take does, or when the application has made one where none was. Between its look and the
// rename is the time of a system call, and none for a file that is new on a volume that can tell.
func (i *item) put() (bool, error) {
	same, err := i.still()
	if err != nil || !same {
		return false, err
	}
	from, to := asideOf(i.base()), i.base()
	if i.found != nil && i.found.IsDir() {
		if hollow(i.in, to, nil, true) != nil {
			return false, nil
		}
		i.found = nil
	}
	if i.found == nil {
		err := renameNew(i.in.self, from, to)
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			return err == nil, err
		}
	}
	err = i.in.names.Rename(from, to)
	return err == nil, err
}

// directory is a directory that is held open, so that the files in it are reached whatever is put in its place.
type directory struct {
	names *os.Root
	// self is the directory as a file, for what an os.Root cannot do.
	self *os.File
	// work is the synced directory, and name the path in it that the directory was opened at.
	work *os.Root
	name string
	// changed says that a file in it got its name, or lost it, and that this may not be on the disk.
	changed bool
}

// inPlace says whether the directory is still the one with its name, and not one that the application has moved away.
func (d *directory) inPlace() (bool, error) {
	self, err := d.self.Stat()
	if err != nil {
		return false, err
	}
	now, err := d.work.Lstat(d.name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	return err == nil && os.SameFile(self, now), err
}

func (d *directory) close() error { return errors.Join(d.self.Close(), d.names.Close()) }

// notDirectory is the error of a path that leads through something that is not a directory, which a link to one is not either.
type notDirectory struct{ path string }

func (e *notDirectory) Error() string { return e.path + " is not a directory" }

// directory opens the directory with the name, which is "." for the synced directory, and goes through no link. One that is not there is made
// when create says so, and is an fs.ErrNotExist when it does not.
func (m *mover) directory(name string, create bool) (*directory, error) {
	if in := m.open[name]; in != nil {
		return in, nil
	}
	at, err := m.work.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	if name != "." {
		way := ""
		for part := range strings.SplitSeq(name, "/") {
			way = path.Join(way, part)
			if create {
				err := at.Mkdir(part, 0o777)
				if err == nil {
					m.made, m.whole = append(m.made, way), true
				} else if !errors.Is(err, fs.ErrExist) {
					return nil, errors.Join(err, at.Close())
				}
			}
			next, err := openPart(at, part)
			_ = at.Close()
			if errors.Is(err, syscall.ENOTDIR) {
				return nil, &notDirectory{path: way}
			}
			if err != nil {
				return nil, err
			}
			at = next
		}
	}
	in, err := opened(at)
	if err != nil {
		return nil, err
	}
	in.work, in.name = m.work, name
	m.open[name] = in
	return in, nil
}

// openPart opens a directory in another, and is a syscall.ENOTDIR for a link to one.
func openPart(in *os.Root, part string) (*os.Root, error) {
	seen, err := in.Lstat(part)
	if err != nil {
		return nil, err
	}
	if !seen.IsDir() {
		return nil, syscall.ENOTDIR
	}
	next, err := in.OpenRoot(part)
	if err != nil {
		return nil, err
	}
	// OpenRoot follows a link that was put there since.
	if now, err := next.Stat("."); err != nil || !os.SameFile(seen, now) {
		return nil, errors.Join(syscall.ENOTDIR, err, next.Close())
	}
	return next, nil
}

func opened(names *os.Root) (*directory, error) {
	self, err := names.Open(".")
	if err != nil {
		return nil, errors.Join(err, names.Close())
	}
	return &directory{names: names, self: self}, nil
}

// hollow returns nil for a directory that has nothing in it but directories, and removes it and them when it is told to. It is a
// syscall.ENOTEMPTY for one that has a file, unless that is one of the files that go. in is the directory that it is in, and the names
// of the files begin as the name does.
func hollow(in *directory, name string, goes map[string]bool, remove bool) error {
	names, err := openPart(in.names, path.Base(name))
	if err != nil {
		return err
	}
	inside, err := opened(names)
	if err != nil {
		return err
	}
	defer func() { _ = inside.close() }()
	entries, err := inside.self.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if below := path.Join(name, entry.Name()); entry.IsDir() {
			err = hollow(inside, below, goes, remove)
		} else if !goes[below] {
			err = syscall.ENOTEMPTY
		}
		if err != nil {
			return err
		}
	}
	if remove {
		return removeDirectory(in.self, path.Base(name))
	}
	return nil
}

// removeDirectory removes a directory with nothing in it, and nothing else, whatever is there by now.
func removeDirectory(in *os.File, base string) error {
	return unix.Unlinkat(int(in.Fd()), base, unix.AT_REMOVEDIR)
}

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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
)

const (
	// GroupFiles and GroupBytes are how much is written beside the files that it replaces before it is put in place: so many files, or
	// this much of them, or one that is longer. A group is on the disk before the first of it gets its name, so that a node that is lost
	// leaves no file that is there with nothing in it.
	GroupFiles = 256
	GroupBytes = 64 << 20
	// fewFiles are brought to the disk one by one, which does not wait for what others have written to the volume.
	fewFiles = 16
	// maxTarget is more than a link can point to: Linux takes 4096.
	maxTarget = 64 << 10
)

// Aside is the pattern of the names that files are written under before they are put in place, for the patterns of Git.
const Aside = ".treebind-" + asideDigits + ".tmp"

const asideDigits = "[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]" +
	"[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]"

// IsAside says whether a file with the name is one that a kill has left before it was put in place.
func IsAside(base string) bool {
	is, err := path.Match(Aside, base)
	return err == nil && is
}

// asideOf is the name that a file is written under, beside the one that it replaces, before it is put in its place. It is the same for
// every update, so that one that a kill has left is found again, and it ends as those that never leave the volume.
func asideOf(base string) string {
	sum := sha256.Sum256([]byte(base))
	return ".treebind-" + hex.EncodeToString(sum[:8]) + ".tmp"
}

// mover is a move that is under way.
type mover struct {
	*Files
	work *os.Root
	// strict ends the move at a file that is as neither of the commits has it.
	strict bool
	// back says that the move is that of a Back, so that the commit before is the one that the update went to.
	back bool
	// dry says that nothing is written.
	dry bool
	// from and to are the commit before and the one after. One of them can be empty, for none.
	from, to string
	// databases has what the move does with each database that it has come to, signs the file that says of one that it is open, and used the ones that a
	// look that writes nothing has found so.
	databases map[string]verdict
	signs     map[string]string
	used      map[string]bool
	// replaced are the directories in whose place a file or a link comes.
	replaced []string
	// last is what goesFirst found last.
	last struct {
		path string
		goes bool
	}

	// folded are the new files of a look that writes nothing with something in their way that may be a file that goes.
	folded []*item

	did Undone
	// waiting are the files that come and are not written yet, at most a group.
	waiting []change
	// open are the directories that are held open.
	open map[string]*directory
	// emptied are the directories that something was removed from, in the order of their names, made those that were not there, and
	// submodules the ones that come.
	emptied, made, submodules []string
	// whole says that the volume is synced as a whole at the end, and not each directory that has changed.
	whole bool
}

// kept leaves a file to the application. The change is the one that found it in the way, and of is what the move does with the database that it is of.
func (m *mover) kept(name string, c change, of verdict) error {
	if m.leaves(name, c, of) {
		m.left[name] = true
		return nil
	}
	if n := len(m.did.Kept); n == 0 || m.did.Kept[n-1] != name {
		m.did.Kept = append(m.did.Kept, name)
	}
	if m.strict {
		return m.inTheWay()
	}
	return nil
}

// inTheWay is the error of the files that are kept.
func (m *mover) inTheWay() error {
	maps.DeleteFunc(m.signs, func(database, _ string) bool { return m.databases[database] == leavesAll })
	return &InTheWay{Paths: m.did.Kept, Open: slices.Sorted(maps.Values(m.signs))}
}

// leaves says whether the move goes on without a file that is in its way. It does not for one that others depend on: a file in the place of a directory,
// which a submodule is too, or in a directory that gives its place to a file.
func (m *mover) leaves(name string, c change, of verdict) bool {
	switch {
	case m.back, m.o.Leave == nil, name != c.path, c.new.submodule(),
		slices.ContainsFunc(m.replaced, func(directory string) bool { return strings.HasPrefix(name, directory+"/") }):
		return false
	case of != noDatabase:
		return of == leavesAll
	}
	return m.o.Leave(name, !c.old.none())
}

// denied says whether the volume does not let the agent write a file while an update is undone. The file is left then: it is whole, and the
// others are not to wait for it.
func (m *mover) denied(err error) bool { return m.back && errors.Is(err, fs.ErrPermission) }

// bring brings the files from the one commit to the other. The files that go are first, so that they give their room and their names to
// the ones that come.
func (m *mover) bring(ctx context.Context, from, to string) error {
	if from != "" {
		if err := m.each(ctx, from, to, func(c change) error { return m.remove(ctx, c) }); err != nil {
			return err
		}
	}
	if to != "" {
		if err := m.each(ctx, from, to, func(c change) error { return m.add(ctx, c) }); err != nil {
			return err
		}
		if err := m.write(ctx); err != nil {
			return err
		}
	}
	return m.finish()
}

// enter closes the directories that are held open unless the one with the name is among them: the files come in the order of their paths,
// so the ones before are done with.
func (m *mover) enter(name string) error {
	if m.open[name] != nil {
		return nil
	}
	return m.release()
}

// check looks at the place of a file that differs, and names it when it is in the way.
func (m *mover) check(ctx context.Context, c change) error {
	if err := ctx.Err(); err != nil || c.old.submodule() && (c.new.none() || c.new.submodule()) {
		return err
	}
	if err := m.enter(path.Dir(c.path)); err != nil {
		return err
	}
	if c.old.submodule() {
		c.old = entry{}
	}
	i, is, err := m.look(ctx, c)
	if err != nil {
		return fmt.Errorf("%s cannot be looked at: %w", c.path, err)
	}
	switch {
	case is != neither:
		return nil
	case m.o.FoldsCase && c.old.none() && i.found != nil && i.path == c.path:
		m.folded = append(m.folded, i)
		return nil
	}
	return m.kept(i.path, c, i.verdict)
}

// unfold names the new files that are in the way on a volume that takes two names that differ in their case for one. What is there under the
// new name can be the file that goes from the old one.
func (m *mover) unfold(ctx context.Context, from, to string) error {
	if len(m.folded) == 0 {
		return nil
	}
	err := m.each(ctx, from, to, func(c change) error {
		if !c.goes() || c.old.submodule() {
			return nil
		}
		if err := m.enter(path.Dir(c.path)); err != nil {
			return err
		}
		i, is, err := m.look(ctx, change{path: c.path, old: c.old})
		if err != nil {
			return fmt.Errorf("%s cannot be looked at: %w", c.path, err)
		}
		if is == before {
			m.folded = slices.DeleteFunc(m.folded, func(comes *item) bool { return os.SameFile(comes.found, i.found) })
		}
		return nil
	})
	for _, i := range m.folded {
		_ = m.kept(i.path, i.change, i.verdict)
	}
	slices.Sort(m.did.Kept)
	return err
}

// remove takes away what the commit before has at the path, when it goes.
func (m *mover) remove(ctx context.Context, c change) error {
	if err := ctx.Err(); err != nil || !c.goes() {
		return err
	}
	name := path.Dir(c.path)
	if err := m.enter(name); err != nil {
		return err
	}
	if c.old.submodule() {
		// One with something in it stays, as Git leaves it.
		if in, err := m.directory(name, false); err == nil && removeDirectory(in.self, path.Base(c.path)) == nil {
			m.emptied = append(m.emptied, name)
		}
		return nil
	}
	i, is, err := m.look(ctx, change{path: c.path, old: c.old})
	if err != nil {
		return fmt.Errorf("%s cannot be looked at: %w", c.path, err)
	}
	if is == before {
		took, err := m.whileStill(ctx, i, i.take)
		if err != nil && !m.denied(err) {
			return fmt.Errorf("%s cannot be removed: %w", c.path, err)
		}
		if !took {
			is = neither
		}
	}
	switch is {
	case neither:
		return m.kept(i.path, c, i.verdict)
	case before:
		m.changed(i.in)
		m.did.Removed++
		if n := len(m.emptied); n == 0 || m.emptied[n-1] != name {
			m.emptied = append(m.emptied, name)
		}
	}
	return nil
}

// add has a file of the commit after written, when it is another than the one before.
func (m *mover) add(ctx context.Context, c change) error {
	if err := ctx.Err(); err != nil || c.new.none() || c.old.submodule() && c.new.submodule() {
		return err
	}
	if c.new.submodule() {
		m.submodules = append(m.submodules, c.path)
		return nil
	}
	if c.goes() {
		c.old = entry{}
	}
	if m.waiting = append(m.waiting, c); len(m.waiting) < GroupFiles {
		return nil
	}
	return m.write(ctx)
}

// write writes the files that wait, and puts them in their place.
func (m *mover) write(ctx context.Context) (err error) {
	defer func() { err = errors.Join(err, m.release()) }()
	var items []*item
	var ids []string
	for _, c := range m.waiting {
		i, is, err := m.look(ctx, c)
		if err != nil {
			return fmt.Errorf("%s cannot be looked at: %w", c.path, err)
		}
		switch is {
		case neither:
			// The others of the group are looked at too, so that an error names them all.
			_ = m.kept(i.path, c, i.verdict)
		case before:
			items, ids = append(items, i), append(ids, c.new.id)
		}
	}
	m.waiting = m.waiting[:0]
	if m.strict && len(m.did.Kept) > 0 {
		return m.inTheWay()
	}

	few := len(items) <= fewFiles
	var group []*item
	bytes := int64(0)
	err = m.o.Git.Blobs(ctx, m.o.Timeout, ids, func(n int, size int64, content io.Reader) error {
		err := m.aside(items[n], size, content, few)
		if inTheWay, blocked := errors.AsType[*notDirectory](err); blocked {
			err = m.kept(inTheWay.path, items[n].change, noDatabase)
		} else if err == nil {
			group, bytes = append(group, items[n]), bytes+size
		} else {
			err = fmt.Errorf("%s cannot be written: %w", items[n].path, err)
			if m.denied(err) {
				err = m.kept(items[n].path, items[n].change, items[n].verdict)
			}
		}
		if err != nil || bytes < GroupBytes && n < len(items)-1 {
			return err
		}
		err = m.put(ctx, group, few)
		group, bytes = nil, 0
		return err
	})
	if err != nil {
		for _, i := range items {
			if i.in != nil {
				_ = i.in.names.Remove(asideOf(i.base()))
			}
		}
	}
	return err
}

// aside writes the file beside its place.
func (m *mover) aside(i *item, size int64, content io.Reader, toDisk bool) (err error) {
	if i.in == nil {
		if i.in, err = m.directory(path.Dir(i.path), true); err != nil {
			return err
		}
	}
	sum := hashOf(i.new.id, size)
	content = io.TeeReader(content, sum)
	if i.new.mode == modeLink {
		target, err := io.ReadAll(io.LimitReader(content, maxTarget))
		if err != nil {
			return err
		}
		if err := i.in.names.Symlink(string(target), asideOf(i.base())); err != nil {
			return err
		}
		readAlready(i.in.self, asideOf(i.base()))
	} else {
		mode := fs.FileMode(0o666)
		if i.new.mode == modeExecutable {
			mode = 0o777
		}
		file, err := i.in.names.OpenFile(asideOf(i.base()), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		if _, err = io.Copy(file, content); err == nil {
			readAlready(i.in.self, asideOf(i.base()))
			if toDisk {
				err = file.Sync()
			}
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != i.new.id {
		return fmt.Errorf("what Git gave for %s is %s", i.new.id, got)
	}
	return nil
}

// put gives the files that are written their names.
func (m *mover) put(ctx context.Context, group []*item, onDisk bool) error {
	if !onDisk && len(group) > 0 {
		// All that waits for the volume, which is one wait and not one for each file.
		if err := syncVolume(group[0].in.self); err != nil {
			return err
		}
	}
	for _, i := range group {
		put, err := m.whileStill(ctx, i, i.put)
		if err != nil && !m.denied(err) {
			return fmt.Errorf("%s cannot be put in its place: %w", i.path, err)
		}
		if !put {
			if err := errors.Join(i.in.names.Remove(asideOf(i.base())), m.kept(i.path, i.change, i.verdict)); err != nil {
				return err
			}
			continue
		}
		m.changed(i.in)
		m.did.Restored++
	}
	return nil
}

// finish removes the directories that have nothing in them any more, makes those of the submodules, and brings what has changed to the
// disk.
func (m *mover) finish() error {
	if err := m.release(); err != nil {
		return err
	}
	for _, name := range slices.Backward(m.emptied) {
		for ; name != "." && m.removeEmpty(name); name = path.Dir(name) {
		}
	}
	for _, name := range m.submodules {
		_, err := m.directory(name, true)
		if inTheWay, blocked := errors.AsType[*notDirectory](err); blocked {
			err = m.kept(inTheWay.path, change{}, noDatabase)
		}
		if err = errors.Join(err, m.release()); err != nil {
			return err
		}
	}
	if !m.whole {
		return nil
	}
	self, err := m.work.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(syncVolume(self), self.Close())
}

// removeEmpty removes the directory when it has nothing in it, and says whether it did.
func (m *mover) removeEmpty(name string) bool {
	defer func() { _ = m.release() }()
	in, err := m.directory(path.Dir(name), false)
	return err == nil && removeDirectory(in.self, path.Base(name)) == nil
}

// changed says that a file in the directory got its name, or lost it.
func (m *mover) changed(in *directory) {
	in.changed = true
	if m.did.Restored+m.did.Removed >= fewFiles {
		m.whole = true
	}
}

// release closes the directories that are held open, and brings to the disk what has changed in them.
func (m *mover) release() error {
	var failed error
	for name, in := range m.open {
		if in.changed && !m.whole {
			if err := in.self.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) {
				failed = errors.Join(failed, err)
			}
		}
		failed = errors.Join(failed, in.close())
		delete(m.open, name)
	}
	return failed
}

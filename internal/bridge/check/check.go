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

// Package check tries whether the driver of an application keeps the rules that the bridge relies on (docs/adr/0117). The bridge cannot see that one is
// broken, and changes get lost then.
package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/treebind/treebind/internal/bridge"
	"github.com/treebind/treebind/internal/canonical"
)

// caller is the put or the remove of an application.
type caller func(context.Context, []bridge.Change, bridge.Say) error

// Result is what came of one rule.
type Result struct {
	Rule string
	// Err is why the rule is broken, and nil when it holds.
	Err error
	// Note is what a person should know of a rule that holds.
	Note string
}

// FilesError is the error of files that the rules cannot be tried with.
type FilesError struct{ error }

// seen is an object of a list, and its form.
type seen struct {
	bridge.Listed
	form []byte
}

type checker struct {
	app    bridge.App
	form   canonical.Form
	report func(Result)
	// ours has the objects that the check gave to the application, with the last revision that is known. It is empty for one of which nothing says that it is
	// there. listed are those that were in a list.
	ours   map[string]string
	listed map[string]bool
	// revisions has all that the object of the check had.
	revisions map[string]bool
}

// Driver tries the driver of an application, and says what came of each rule when it is known. Without files it only reads. With two of them, which are two
// versions of an object that the application does not have, it makes that object, changes it and removes it again.
//
// There is an error when the rules cannot be tried, which is a FilesError when that comes from the files.
func Driver(ctx context.Context, app bridge.App, form canonical.Form, files [][]byte, say func(Result)) error {
	c := &checker{app: app, form: form, report: say, ours: map[string]string{}, listed: map[string]bool{}, revisions: map[string]bool{}}
	var id string
	var versions [2][]byte
	var err error
	if len(files) > 0 {
		if id, versions, err = c.versions(files); err != nil {
			return FilesError{err}
		}
	}
	listed, err := c.lists(ctx)
	if err != nil || len(files) == 0 {
		return err
	}
	for _, l := range listed {
		if strings.EqualFold(l.ID, id) {
			return FilesError{fmt.Errorf("the application has %q: the files have to be of an object that it does not have", l.ID)}
		}
	}
	c.writes(ctx, id, versions, listed)
	c.cleanUp(context.WithoutCancel(ctx))
	return ctx.Err()
}

// versions reads the two files.
func (c *checker) versions(files [][]byte) (id string, forms [2][]byte, err error) {
	if len(files) != len(forms) {
		return "", forms, errors.New("it takes two files, which are two versions of one object")
	}
	for i, raw := range files {
		which := []string{"first", "second"}[i]
		var fields map[string]json.RawMessage
		var has string
		if err := json.Unmarshal(raw, &fields); err != nil {
			return "", forms, fmt.Errorf("the %s file has no object: %w", which, err)
		}
		if err := json.Unmarshal(fields[c.form.ID], &has); err != nil {
			return "", forms, fmt.Errorf("the %s file has no text as its %s", which, c.form.ID)
		}
		if !bridge.IsID(has) {
			return "", forms, fmt.Errorf("%q is not a name for a file", has)
		}
		if i > 0 && has != id {
			return "", forms, fmt.Errorf("the files are not of the same object, but of %q and %q", id, has)
		}
		id = has
		if forms[i], err = c.form.Of(id, raw); err != nil {
			return "", forms, fmt.Errorf("the %s file: %w", which, err)
		}
	}
	if bytes.Equal(forms[0], forms[1]) {
		return "", forms, errors.New("nothing that is kept differs between the two files")
	}
	return id, forms, nil
}

// lists looks at two lists. Nobody is to change anything in the application meanwhile.
func (c *checker) lists(ctx context.Context) ([]bridge.Listed, error) {
	one, err := c.app.List(ctx)
	if err != nil {
		return nil, err
	}
	has, wrong := c.usable(one)
	c.say(ctx, Result{Rule: "a list can be used", Err: several(wrong), Note: fmt.Sprintf("objects: %d", len(one))})
	two, err := c.app.List(ctx)
	if err != nil {
		return nil, err
	}
	next, _ := c.usable(two)
	wrong = nil
	ids := maps.Clone(has)
	maps.Copy(ids, next)
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		before, was := has[id]
		after, is := next[id]
		switch {
		case !was || !is:
			wrong = append(wrong, fmt.Errorf("%q is in one of two lists only", id))
		case before.Revision != after.Revision:
			wrong = append(wrong, fmt.Errorf("%q has another revision", id))
		case !bytes.Equal(before.form, after.form):
			wrong = append(wrong, fmt.Errorf("%q differs in %s", id, differs(before.form, after.form)))
		}
	}
	c.say(ctx, Result{Rule: "the next list is the same", Err: several(wrong)})
	return two, nil
}

// usable gives the objects that the bridge can use, and what is wrong with the list.
func (c *checker) usable(list []bridge.Listed) (map[string]seen, []error) {
	has, spelt := map[string]seen{}, map[string]string{}
	wrong := make([]error, 0, len(list))
	for _, l := range list {
		folded := strings.ToLower(l.ID)
		other, there := spelt[folded]
		spelt[folded] = l.ID
		form, err := c.form.Of(l.ID, l.Body)
		switch {
		case !bridge.IsID(l.ID):
			err = fmt.Errorf("%q is not a name for a file", l.ID)
		case there && other == l.ID:
			err = fmt.Errorf("it has %q twice", l.ID)
		case there:
			err = fmt.Errorf("%q and %q differ only in capital letters, and the agent commits no such files", min(other, l.ID), max(other, l.ID))
		case l.Revision == "":
			err = fmt.Errorf("%q has no revision", l.ID)
		case err != nil:
			err = fmt.Errorf("%q: %w", l.ID, err)
		default:
			has[l.ID] = seen{Listed: l, form: form}
			continue
		}
		wrong = append(wrong, err)
	}
	return has, wrong
}

// writes tries the rules of put and remove. It ends at a broken one without which the next ones say nothing.
func (c *checker) writes(ctx context.Context, id string, versions [2][]byte, listed []bridge.Listed) {
	made, err := c.put(ctx, id, "", versions[0])
	c.say(ctx, Result{Rule: "an object is made, and is in the next list", Err: err, Note: adds(versions[0], made.form)})
	if err != nil {
		return
	}
	again, err := c.put(ctx, id, made.Revision, made.form)
	if err == nil && !bytes.Equal(again.form, made.form) {
		err = fmt.Errorf("it differs in %s: each pull would be followed by a commit", differs(made.form, again.form))
	}
	c.say(ctx, Result{Rule: "what the application has stays the same when it is put back", Err: err})
	if again.Revision == "" {
		return
	}

	now, err := c.put(ctx, id, again.Revision, versions[1])
	switch {
	case err != nil:
	case bytes.Equal(now.form, again.form):
		err = errors.New("the application has it as before the change")
	case now.Revision == again.Revision:
		err = errors.New("the revision is the one from before the change")
	}
	c.say(ctx, Result{Rule: "a change is taken, and gives another revision", Err: err, Note: adds(versions[1], now.form)})
	if err != nil {
		return
	}
	c.say(ctx, Result{Rule: "a change leaves what is not in the file", Err: c.gone(again, now)})

	for _, try := range []struct {
		rule     string
		revision string
		body     []byte
		call     caller
	}{
		{"an object that has changed since is not written", again.Revision, again.form, c.app.Put},
		{"an object that is there is not made again", "", again.form, c.app.Put},
		{"an object that has changed since is not removed", again.Revision, nil, c.app.Remove},
	} {
		now, err = c.untouched(ctx, bridge.Change{ID: id, Revision: try.revision, Body: try.body}, now, try.call)
		c.say(ctx, Result{Rule: try.rule, Err: err})
		if now.Revision == "" {
			return
		}
	}

	back, err := c.put(ctx, id, now.Revision, again.form)
	c.say(ctx, Result{Rule: "the old content gets a new revision when it comes back", Err: errors.Join(err, c.used(back.Revision))})
	if err != nil {
		return
	}
	now, err = c.two(ctx, back, versions[1], again.Revision, listed)
	c.say(ctx, Result{Rule: "a call says what became of each of its objects", Err: err})
	if now.Revision == "" {
		return
	}
	c.say(ctx, Result{Rule: "an object is removed, and is in no list", Err: c.remove(ctx, now)})
}

// say reports a result, unless the check was stopped: an error comes from that then.
func (c *checker) say(ctx context.Context, r Result) {
	if ctx.Err() == nil {
		c.report(r)
	}
}

// call makes one call, and gives what the driver said of each object.
func (c *checker) call(ctx context.Context, do caller, changes ...bridge.Change) (map[string]bridge.Reply, error) {
	replies := map[string]bridge.Reply{}
	for _, change := range changes {
		c.ours[change.ID] += ""
	}
	err := do(ctx, changes, func(id string, r bridge.Reply) {
		if replies[id] = r; r.Now != nil {
			c.ours[id] = r.Now.Revision
		}
	})
	for _, change := range changes {
		if _, said := replies[change.ID]; !said && err == nil {
			err = fmt.Errorf("the driver did not say what became of %q", change.ID)
		}
	}
	return replies, err
}

// look gives an object as the next list has it. Its revision is empty when it is not there.
func (c *checker) look(ctx context.Context, id string) (seen, error) {
	list, err := c.app.List(ctx)
	if err != nil {
		return seen{}, err
	}
	for _, l := range list {
		if l.ID != id {
			continue
		}
		if l.Revision == "" {
			return seen{}, errors.New("the next list has no revision of it")
		}
		c.ours[id], c.listed[id] = l.Revision, true
		form, err := c.form.Of(id, l.Body)
		return seen{Listed: l, form: form}, err
	}
	if c.listed[id] {
		// It is gone. One that was in no list may be there all the same, when the driver said so.
		c.ours[id] = ""
	}
	return seen{}, nil
}

// put writes the object, and gives what the next list has of it.
func (c *checker) put(ctx context.Context, id, revision string, body []byte) (seen, error) {
	c.revisions[revision] = true
	replies, err := c.call(ctx, c.app.Put, bridge.Change{ID: id, Revision: revision, Body: body})
	if err != nil {
		return seen{}, err
	}
	return c.written(ctx, id, replies[id])
}

// written looks whether the next list has what the driver said of a write.
func (c *checker) written(ctx context.Context, id string, r bridge.Reply) (seen, error) {
	switch {
	case r.Err != nil:
		return seen{}, r.Err
	case r.Now == nil:
		return seen{}, errors.New("the driver did not say what the application has now")
	}
	now, err := c.look(ctx, id)
	switch {
	case err != nil:
		return seen{}, err
	case now.Revision == "":
		return seen{}, errors.New("the next list does not have it")
	case now.Revision != r.Now.Revision:
		return seen{}, errors.New("the next list has another revision of it than the answer")
	}
	return now, nil
}

// used is an error for a revision that the object had before.
func (c *checker) used(revision string) error {
	if revision != "" && c.revisions[revision] {
		return errors.New("the revision is one that the object had before")
	}
	return nil
}

// untouched makes a call that has to be refused, and gives the object as it is after it.
func (c *checker) untouched(ctx context.Context, change bridge.Change, before seen, do caller) (seen, error) {
	c.revisions[before.Revision] = true
	replies, failed := c.call(ctx, do, change)
	now, err := c.look(ctx, change.ID)
	refused := replies[change.ID].Err != nil
	same := now.Revision == before.Revision && bytes.Equal(now.form, before.form)
	switch {
	case failed != nil || err != nil:
		return now, errors.Join(failed, err)
	case now.Revision == "":
		return now, errors.New("it was removed")
	case !same && refused:
		return now, errors.New("the driver gives an error, and the object has changed all the same")
	case !same:
		return now, errors.New("it was written over")
	case !refused:
		return now, errors.New("the driver gives no error")
	}
	return now, nil
}

// two puts the object together with one that somebody has removed since.
func (c *checker) two(ctx context.Context, before seen, body []byte, revision string, listed []bridge.Listed) (seen, error) {
	other, removed, err := c.another(before.ID, body, listed)
	if err != nil {
		return seen{}, err
	}
	c.revisions[before.Revision] = true
	replies, err := c.call(ctx, c.app.Put, bridge.Change{ID: other, Revision: revision, Body: removed},
		bridge.Change{ID: before.ID, Revision: before.Revision, Body: body})
	if err != nil {
		return seen{}, err
	}
	now, err := c.written(ctx, before.ID, replies[before.ID])
	made, lost := c.look(ctx, other)
	if err = errors.Join(err, lost); made.Revision != "" {
		err = errors.Join(err, errors.New("an object that was removed was made again"))
	} else if replies[other].Err == nil {
		err = errors.Join(err, errors.New("the driver gives no error for an object that was removed"))
	}
	return now, err
}

// another gives an ID that the application does not have, in the same form as one that it takes, and the object with it.
func (c *checker) another(id string, body []byte, listed []bridge.Listed) (string, []byte, error) {
	for _, last := range "0123456789abcdef" {
		other := id[:len(id)-1] + string(last)
		if strings.EqualFold(other, id) || slices.ContainsFunc(listed, func(l bridge.Listed) bool { return strings.EqualFold(l.ID, other) }) {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return "", nil, err
		}
		fields[c.form.ID] = json.RawMessage(`"` + other + `"`)
		raw, err := json.Marshal(fields)
		if err != nil {
			return "", nil, err
		}
		form, err := c.form.Of(other, raw)
		return other, form, err
	}
	return "", nil, fmt.Errorf("the application has every object with an ID like %q", id)
}

// gone names the fields that the application had beside those of the file, and lost with a change.
func (c *checker) gone(before, after seen) error {
	var had, kept, has map[string]json.RawMessage
	if err := errors.Join(json.Unmarshal(before.Body, &had), json.Unmarshal(before.form, &kept), json.Unmarshal(after.Body, &has)); err != nil {
		return err
	}
	maps.DeleteFunc(had, func(name string, _ json.RawMessage) bool {
		_, inFile := kept[name]
		_, still := has[name]
		return inFile || still
	})
	if len(had) == 0 {
		return nil
	}
	return fmt.Errorf("the application has lost %s", strings.Join(slices.Sorted(maps.Keys(had)), ", "))
}

func (c *checker) remove(ctx context.Context, now seen) error {
	replies, err := c.call(ctx, c.app.Remove, bridge.Change{ID: now.ID, Revision: now.Revision})
	if err = errors.Join(err, replies[now.ID].Err); err != nil {
		return err
	}
	after, err := c.look(ctx, now.ID)
	switch {
	case err != nil:
		return err
	case after.Revision != "":
		return errors.New("it is still in the next list")
	case replies[now.ID].Now != nil:
		return errors.New("the driver says that the application still has it")
	}
	delete(c.ours, now.ID)
	return nil
}

// cleanUp removes what the check has made and is still there.
func (c *checker) cleanUp(ctx context.Context) {
	for _, id := range slices.Sorted(maps.Keys(c.ours)) {
		now, err := c.look(ctx, id)
		if now.ID, now.Revision = id, c.ours[id]; err == nil && now.Revision == "" {
			continue
		}
		if err = errors.Join(err, c.remove(ctx, now)); err != nil {
			c.report(Result{Rule: "the application is as it was before", Err: fmt.Errorf("%q is still in the application: remove it there (%w)", id, err)})
		}
	}
}

// adds says what the application has made of a file.
func adds(file, form []byte) string {
	if form == nil || bytes.Equal(file, form) {
		return ""
	}
	return "the application makes something else of " + differs(file, form) + ", which the bridge then writes to the file"
}

// differs names the fields in which two forms differ.
func differs(a, b []byte) string {
	var one, two map[string]json.RawMessage
	if err := errors.Join(json.Unmarshal(a, &one), json.Unmarshal(b, &two)); err != nil {
		return "something that is no object"
	}
	names := maps.Clone(one)
	maps.Copy(names, two)
	maps.DeleteFunc(names, func(name string, _ json.RawMessage) bool { return bytes.Equal(one[name], two[name]) })
	return strings.Join(slices.Sorted(maps.Keys(names)), ", ")
}

// most is how many objects are named for one rule.
const most = 5

// several puts what is wrong with many objects in one error.
func several(wrong []error) error {
	if len(wrong) > most {
		wrong = append(slices.Clone(wrong[:most]), fmt.Errorf("and %d more", len(wrong)-most))
	}
	return errors.Join(wrong...)
}

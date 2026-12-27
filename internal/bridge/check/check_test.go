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

package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/bridge"
	"github.com/treebind/treebind/internal/canonical"
)

var form = canonical.Form{ID: "id", Keep: []string{text, "tags"}}

// text is a field that people write, and owner one that the application adds.
const (
	text  = "text"
	owner = "owner"

	somebody = "somebody"
)

const (
	first  = `{"id":"new1","text":"one"}`
	second = `{"id":"new1","text":"two"}`
)

// kept is an object of the application, with its content and how often it was written.
type kept struct {
	body  map[string]any
	saves int
}

// application keeps to all rules, but for the faults that a test gives it.
type application struct {
	objects map[string]kept
	// saves counts the writes of all objects, and lists the lists.
	saves, lists int

	// revision, taken and listed take the place of what is right.
	revision func(kept) string
	taken    func(before map[string]any, content map[string]any) map[string]any
	listed   func([]bridge.Listed) []bridge.Listed
	// overwrites and removesAny do not look at the revision, remakes does not where it is empty, and complains says that a change was not taken and takes it.
	overwrites, removesAny, remakes, complains bool
	// silent says nothing of what it did, stays removes nothing, and stops fails the whole call for an object that is not there.
	silent, stays, stops, makes bool
	// strict refuses to remove what is not there.
	strict  bool
	refuses error
}

func newApplication() *application {
	return &application{objects: map[string]kept{
		"a": {body: map[string]any{"id": "a", text: "a", owner: somebody}, saves: 1},
		"b": {body: map[string]any{"id": "b", text: "b", owner: somebody}, saves: 1},
	}}
}

func (a *application) at(id string) string {
	k, there := a.objects[id]
	switch {
	case !there:
		return ""
	case a.revision != nil:
		return a.revision(k)
	}
	return fmt.Sprintf("r%d", k.saves)
}

func (a *application) now(id string) bridge.Listed {
	body, err := json.Marshal(a.objects[id].body)
	if err != nil {
		panic(err)
	}
	return bridge.Listed{ID: id, Body: body, Revision: a.at(id)}
}

func (a *application) List(ctx context.Context) ([]bridge.Listed, error) {
	a.lists++
	out := []bridge.Listed{}
	for _, id := range slices.Sorted(maps.Keys(a.objects)) {
		out = append(out, a.now(id))
	}
	if a.listed != nil {
		out = a.listed(out)
	}
	return out, ctx.Err()
}

func (a *application) Put(_ context.Context, changes []bridge.Change, say bridge.Say) error {
	for _, c := range changes {
		_, there := a.objects[c.ID]
		if a.refuses != nil {
			say(c.ID, bridge.Reply{Err: a.refuses})
			continue
		}
		wrong := c.Revision != a.at(c.ID)
		if !there && c.Revision != "" && a.stops {
			return errors.New("it is not there")
		}
		takes := !wrong || a.complains || !there && a.makes || there && (a.overwrites || a.remakes && c.Revision == "")
		if !takes {
			say(c.ID, bridge.Reply{Err: errors.New("it is at another revision")})
			continue
		}
		a.write(c)
		now := a.now(c.ID)
		switch {
		case a.silent:
		case wrong && a.complains:
			say(c.ID, bridge.Reply{Err: errors.New("it is at another revision")})
		default:
			say(c.ID, bridge.Reply{Now: &now})
		}
	}
	return nil
}

func (a *application) write(c bridge.Change) {
	content := map[string]any{}
	if err := json.Unmarshal(c.Body, &content); err != nil {
		panic(err)
	}
	before := a.objects[c.ID].body
	if before == nil {
		before = map[string]any{owner: somebody}
	}
	if a.taken != nil {
		content = a.taken(before, content)
	} else {
		content[owner] = before[owner]
	}
	a.saves++
	a.objects[c.ID] = kept{body: content, saves: a.saves + 1}
}

func (a *application) Remove(_ context.Context, changes []bridge.Change, say bridge.Say) error {
	for _, c := range changes {
		if _, there := a.objects[c.ID]; there && c.Revision != a.at(c.ID) && !a.removesAny || !there && a.strict {
			say(c.ID, bridge.Reply{Err: errors.New("it is at another revision")})
			continue
		}
		if !a.stays {
			delete(a.objects, c.ID)
		}
		say(c.ID, bridge.Reply{})
	}
	return nil
}

// failed gives the rules that were found to be broken, with what was seen.
func failed(results []Result) []string {
	out := []string{}
	for _, r := range results {
		if r.Err != nil {
			out = append(out, r.Rule+": "+r.Err.Error())
		}
	}
	return out
}

func try(t *testing.T, a *application, samples ...string) ([]Result, error) {
	t.Helper()
	files := make([][]byte, 0, len(samples))
	for _, s := range samples {
		files = append(files, []byte(s))
	}
	var results []Result
	err := Driver(t.Context(), a, form, files, func(r Result) { results = append(results, r) })
	return results, err
}

func TestADriverThatKeepsTheRulesPasses(t *testing.T) {
	for _, samples := range [][]string{nil, {first, second}} {
		a := newApplication()
		results, err := try(t, a, samples...)
		if bad := failed(results); err != nil || len(bad) > 0 {
			t.Errorf("with %d files: %v, %q", len(samples), err, bad)
		}
		if want := []int{2, 12}[len(samples)/2]; len(results) != want {
			t.Errorf("with %d files there are %d results, want %d: %v", len(samples), len(results), want, results)
		}
		if got := slices.Sorted(maps.Keys(a.objects)); !slices.Equal(got, []string{"a", "b"}) || a.objects["a"].saves != 1 || a.objects["b"].saves != 1 {
			t.Errorf("the application has %v afterwards", a.objects)
		}
		if len(samples) == 0 && a.saves != 0 {
			t.Error("something was written without files")
		}
	}
}

func TestEachBrokenRuleIsFound(t *testing.T) {
	adding := func(add string) func(map[string]any, map[string]any) map[string]any {
		return func(before, content map[string]any) map[string]any {
			content[owner], content[text] = before[owner], fmt.Sprint(content[text], add)
			return content
		}
	}
	for name, c := range map[string]struct {
		fault func(*application)
		// want is what has to be said, and reading that it is found without files.
		want    string
		reading bool
	}{
		"an ID that is no name of a file": {func(a *application) { a.objects["a/b"] = a.objects["a"] }, `"a/b"`, true},
		"IDs that differ in their case": {func(a *application) {
			a.objects["A"] = kept{body: map[string]any{"id": "A", text: "a"}}
		}, `"A" and "a"`, true},
		"an object twice": {func(a *application) {
			a.listed = func(l []bridge.Listed) []bridge.Listed { return append(l, l[0]) }
		}, `"a" twice`, true},
		"an object without a revision": {func(a *application) {
			a.listed = func(l []bridge.Listed) []bridge.Listed { l[0].Revision = ""; return l }
		}, `"a" has no revision`, true},
		"something that is no object": {func(a *application) {
			a.listed = func(l []bridge.Listed) []bridge.Listed { l[0].Body = []byte("[]"); return l }
		}, `"a"`, true},
		"a revision that changes by itself": {func(a *application) {
			a.revision = func(k kept) string { return fmt.Sprint(k.saves, " ", a.lists) }
		}, "another revision", true},
		"a content that changes by itself": {func(a *application) {
			a.listed = func(l []bridge.Listed) []bridge.Listed {
				l[0].Body = fmt.Appendf(nil, `{"id":"a","text":"%d"}`, a.lists)
				return l
			}
		}, text, true},
		"a list that has something missing": {func(a *application) {
			a.listed = func(l []bridge.Listed) []bridge.Listed { return l[a.lists%2:] }
		}, `"a"`, true},

		"it takes nothing":        {func(a *application) { a.refuses = errors.New("no such thing") }, "no such thing", false},
		"it says nothing":         {func(a *application) { a.silent = true }, "did not say", false},
		"a list that lags behind": {func(a *application) { a.listed = without("new1") }, "the next list does not have it", false},
		"a change that is not taken": {func(a *application) {
			a.taken = func(before, _ map[string]any) map[string]any { return asFirst(before) }
		}, "as before the change", false},
		"a revision of the content":   {func(a *application) { a.revision = func(k kept) string { return fmt.Sprint(k.body[text]) } }, "revision", false},
		"a revision that stays":       {func(a *application) { a.revision = func(kept) string { return "same" } }, "revision", false},
		"it writes over a change":     {func(a *application) { a.overwrites = true }, "written over", false},
		"it writes and complains":     {func(a *application) { a.complains = true }, "has changed all the same", false},
		"it removes a change":         {func(a *application) { a.removesAny = true }, "removed", false},
		"it makes one that is there":  {func(a *application) { a.remakes = true }, "written over", false},
		"it adds something each time": {func(a *application) { a.taken = adding("!") }, text, false},
		"it drops what is not in the file": {func(a *application) {
			a.taken = func(_, content map[string]any) map[string]any {
				if content[text] == "one" {
					content[owner] = somebody
				}
				return content
			}
		}, owner, false},
		"it stops at one that is not there": {func(a *application) { a.stops = true }, "it is not there", false},
		"it makes one that was removed":     {func(a *application) { a.makes = true }, "was made", false},
		"it does not remove":                {func(a *application) { a.stays = true }, "still", false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, samples := range [][]string{nil, {first, second}} {
				a := newApplication()
				c.fault(a)
				results, err := try(t, a, samples...)
				said := strings.Join(failed(results), "\n")
				if err != nil {
					t.Fatal(err)
				}
				if found := strings.Contains(said, c.want); found != (c.reading || len(samples) > 0) {
					t.Errorf("with %d files it says %q, want %q", len(samples), said, c.want)
				}
				if !c.reading && len(samples) == 0 && said != "" {
					t.Errorf("without files it says %q", said)
				}
			}
		})
	}
}

// asFirst is an object that stays as it was made.
func asFirst(before map[string]any) map[string]any {
	return map[string]any{"id": "new1", text: "one", owner: before[owner]}
}

// without leaves an object out of a list.
func without(id string) func([]bridge.Listed) []bridge.Listed {
	return func(l []bridge.Listed) []bridge.Listed {
		return slices.DeleteFunc(l, func(o bridge.Listed) bool { return o.ID == id })
	}
}

// What an application adds by itself is no fault as long as it adds it once: the next pass writes it to the file.
func TestAnotherFormThanTheFileIsANote(t *testing.T) {
	a := newApplication()
	a.taken = func(before, content map[string]any) map[string]any {
		content[owner] = before[owner]
		if content["tags"] == nil {
			content["tags"] = []any{}
		}
		return content
	}
	results, err := try(t, a, first, second)
	if bad := failed(results); err != nil || len(bad) > 0 {
		t.Fatalf("%v, %q", err, bad)
	}
	if !slices.ContainsFunc(results, func(r Result) bool { return strings.Contains(r.Note, "tags") }) {
		t.Errorf("nothing says that the application adds the tags: %v", results)
	}
}

func TestTheObjectOfTheCheckIsGoneAfterwards(t *testing.T) {
	for name, fault := range map[string]func(*application){
		"when a rule is broken":        func(a *application) { a.overwrites = true },
		"when nothing is said":         func(a *application) { a.silent = true },
		"when another one was made":    func(a *application) { a.makes = true },
		"when a change is not taken":   func(a *application) { a.complains = true },
		"when the revision stays":      func(a *application) { a.revision = func(kept) string { return "same" } },
		"when it was removed too soon": func(a *application) { a.removesAny, a.strict = true, true },
		"when no rule is broken":       func(a *application) { a.strict = true },
		"when the list lags behind":    func(a *application) { a.listed = without("new1") },
	} {
		a := newApplication()
		fault(a)
		results, err := try(t, a, first, second)
		if err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(failed(results), "\n"); strings.Contains(said, "still in the application") {
			t.Errorf("%s it says %q", name, said)
		}
		if got := slices.Sorted(maps.Keys(a.objects)); !slices.Equal(got, []string{"a", "b"}) {
			t.Errorf("%s the application has %v afterwards", name, got)
		}
	}
}

func TestAnObjectThatStaysIsNamed(t *testing.T) {
	a := newApplication()
	a.stays = true
	results, err := try(t, a, first, second)
	if err != nil {
		t.Fatal(err)
	}
	if said := strings.Join(failed(results), "\n"); !strings.Contains(said, `"new1" is still in the application: remove it there`) {
		t.Errorf("it says %q", said)
	}
}

// A person who stops the command does not find its object in the application.
func TestAStopRemovesTheObjectToo(t *testing.T) {
	a := newApplication()
	ctx, cancel := context.WithCancel(t.Context())
	a.taken = func(before, content map[string]any) map[string]any {
		cancel()
		content[owner] = before[owner]
		return content
	}
	err := Driver(ctx, a, form, [][]byte{[]byte(first), []byte(second)}, func(Result) {})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("it ends with %v", err)
	}
	if got := slices.Sorted(maps.Keys(a.objects)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("the application has %v afterwards", got)
	}
}

func TestFilesThatCannotBeTriedAreRefusedBeforeAnythingIsWritten(t *testing.T) {
	for name, c := range map[string]struct {
		files []string
		want  string
	}{
		"one file":                     {[]string{first}, "two files"},
		"no object":                    {[]string{"[]", second}, "the first file"},
		"no ID":                        {[]string{`{"text":"one"}`, second}, "the first file"},
		"an ID that is a number":       {[]string{first, `{"id":7,"text":"two"}`}, "the second file"},
		"an ID that is no name":        {[]string{`{"id":"a/b","text":"one"}`, `{"id":"a/b","text":"two"}`}, "a/b"},
		"two objects":                  {[]string{first, `{"id":"new2","text":"two"}`}, "the same object"},
		"the same twice":               {[]string{first, `{"text":"one","id":"new1","more":1}`}, "nothing that is kept differs"},
		"one that the application has": {[]string{`{"id":"a","text":"one"}`, `{"id":"a","text":"two"}`}, "the application has"},
		"one that differs in its case": {[]string{`{"id":"A","text":"one"}`, `{"id":"A","text":"two"}`}, "the application has"},
	} {
		a := newApplication()
		_, err := try(t, a, c.files...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if a.saves != 0 || len(a.objects) != 2 {
			t.Errorf("%s: something was written", name)
		}
	}
}

func TestADriverThatDoesNotListIsAnError(t *testing.T) {
	a := newApplication()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Driver(ctx, a, form, nil, func(Result) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("it ends with %v", err)
	}
}

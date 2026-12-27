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

package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const checking = "check"

// versions writes the files of two versions of an object.
func versions(t *testing.T, one, two string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	first, second := filepath.Join(dir, "one.json"), filepath.Join(dir, "two.json")
	for path, content := range map[string]string{first: one, second: two} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return first, second
}

func TestADriverIsTriedWithTheCommand(t *testing.T) {
	p := newPlace(t, object{"a", "1", body("a", "one")})
	before, err := os.ReadFile(p.app)
	if err != nil {
		t.Fatal(err)
	}
	first, second := versions(t, form("new1", "one"), form("new1", "two"))
	for _, c := range []struct {
		files []string
		want  []string
	}{
		{nil, []string{
			"ok      a list can be used (objects: 1)\n", "ok      the next list is the same\n",
			"The driver keeps the 2 rules that were tried.\n",
		}},
		{[]string{first, second}, []string{
			"ok      an object is removed, and is in no list\n", "The driver keeps the 12 rules that were tried.\n",
		}},
	} {
		code, out, errs := command(t, append([]string{checking, configFlag, p.config}, c.files...)...)
		if code != exitOK {
			t.Errorf("it ends with %d: %s%s", code, out, errs)
		}
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("it does not say %q:\n%s", want, out)
			}
		}
		if len(c.files) > 0 && !strings.Contains(errs, "a note of the driver\n") {
			t.Errorf("what the driver says is not there: %q", errs)
		}
	}
	if after, err := os.ReadFile(p.app); err != nil || string(after) != string(before) {
		t.Errorf("the application has %s afterwards, %v, want %s", after, err, before)
	}
}

func TestABrokenRuleIsSaidAndEndsTheCommandWithOne(t *testing.T) {
	p := newPlace(t, object{"a/b", "1", body("a/b", "one")})
	code, out, _ := command(t, checking, configFlag, p.config)
	want := "FAILED  a list can be used: \"a/b\" is not a name for a file\n"
	if code != exitFailed || !strings.Contains(out, want) || !strings.Contains(out, "Rules tried: 2, broken: 1.") {
		t.Errorf("it ends with %d and says %s, want %s", code, out, want)
	}
}

func TestWhatCannotBeTriedIsSaid(t *testing.T) {
	p := newPlace(t, object{"a", "1", body("a", "one")})
	first, second := versions(t, form("a", "one"), form("a", "two"))
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{first, second}, exitConfig, `the application has "a"`},
		{[]string{first}, exitConfig, "usage"},
		{[]string{first, filepath.Join(p.dir, "nothing")}, exitConfig, "no such file"},
	} {
		code, out, errs := command(t, append([]string{checking, configFlag, p.config}, c.args...)...)
		if c.want == "usage" {
			c.want = usage
		}
		if code != c.code || !strings.Contains(errs, c.want) {
			t.Errorf("it ends with %d and says %s%s, want %d and %s", code, out, errs, c.code, c.want)
		}
	}
	objects, err := read(p.app)
	if got := slices.Collect(maps.Keys(objects)); err != nil || !slices.Equal(got, []string{"a"}) {
		t.Errorf("the application has %v, %v", got, err)
	}
}

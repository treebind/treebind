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

package grafana

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// export is what Grafana answers: a group for each of the texts "folder/group: uid uid".
func export(groups ...string) string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		where, uids, _ := strings.Cut(group, ": ")
		folder, name, _ := strings.Cut(where, "/")
		var rules []string
		for uid := range strings.FieldsSeq(uids) {
			rules = append(rules, `{"uid":"`+uid+`","title":"Rule `+uid+`","data":[{"model":{"maxDataPoints":43200}}]}`)
		}
		out = append(out, `{"orgId":1,"name":"`+name+`","folder":"`+folder+`","interval":"1m","rules":[`+strings.Join(rules, ",")+`]}`)
	}
	return `{"apiVersion":1,"groups":[` + strings.Join(out, ",") + `]}`
}

// asked answers for a rule that the export does not have. One that is not named was removed.
func asked(hidden ...string) func(string) (State, error) {
	return func(uid string) (State, error) {
		if slices.Contains(hidden, uid) {
			return Hidden, nil
		}
		return Removed, nil
	}
}

// made is the file that rules makes, as text.
func made(export string, before []byte, ask func(string) (State, error), most int) ([]byte, []string, error) {
	file, hidden, err := rules([]byte(export), before, ask, most)
	if err != nil {
		return nil, nil, err
	}
	text, err := json.Marshal(file)
	return text, hidden, err
}

// file is the file that an export gives when there was none.
func file(t *testing.T, groups ...string) []byte {
	t.Helper()
	got, _, err := made(export(groups...), nil, asked(), 10)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTheFileHasTheGroupsInOneOrder(t *testing.T) {
	rule := func(uid string) string {
		return `{"data":[{"model":{"maxDataPoints":43200}}],"title":"Rule ` + uid + `","uid":"` + uid + `"}`
	}
	want := `{"id":"alert-rules","apiVersion":1,"groups":[` +
		`{"orgId":1,"name":"slow","folder":"Payments","interval":"1m","rules":[` + rule("c") + `]},` +
		`{"orgId":1,"name":"fast","folder":"Web","interval":"1m","rules":[` + rule("b") + "," + rule("a") + `]}]}`
	for _, groups := range [][]string{{"Web/fast: b a", "Payments/slow: c"}, {"Payments/slow: c", "Web/fast: b a"}} {
		if got := string(file(t, groups...)); got != want {
			t.Errorf("the file is\n%s\nwant\n%s", got, want)
		}
	}
}

// A Grafana that reads the file keeps a rule that is no longer in it, so the file has to say that it is gone.
func TestARuleThatIsGoneIsNamedAsRemoved(t *testing.T) {
	before := file(t, "Web/fast: a b", "Payments/slow: c")
	for _, tc := range []struct {
		what    string
		export  string
		hidden  []string
		removed string
		has     string
	}{
		{"nothing changed", export("Web/fast: a b", "Payments/slow: c"), nil, "", "a b c"},
		{"one of a group", export("Web/fast: a", "Payments/slow: c"), nil, "b", "a c"},
		{"a whole group", export("Web/fast: a b"), nil, "c", "a b"},
		{"one that went to another group", export("Web/fast: a", "Payments/slow: c b"), nil, "", "a c b"},
		{"one that may not be seen any more", export("Web/fast: a", "Payments/slow: c"), []string{"b"}, "", "a c b"},
		{"a group that may not be seen any more", export("Web/fast: a b"), []string{"c"}, "", "a b c"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got, hidden, err := made(tc.export, before, asked(tc.hidden...), 10)
			if err != nil {
				t.Fatal(err)
			}
			wantRules(t, got, tc.has, tc.removed)
			if !slices.Equal(hidden, tc.hidden) {
				t.Errorf("hidden = %q, want %q", hidden, tc.hidden)
			}
			// The same export once more gives the same bytes.
			again, _, err := made(tc.export, got, asked(tc.hidden...), 10)
			if err != nil || string(again) != string(got) {
				t.Errorf("the next look gave %v and\n%s\nafter\n%s", err, again, got)
			}
		})
	}
}

func TestARemovalStaysInTheFileUntilTheRuleIsBack(t *testing.T) {
	gone, _, err := made(export("Web/fast: a"), file(t, "Web/fast: a b"), asked(), 10)
	if err != nil {
		t.Fatal(err)
	}
	later, _, err := made(export("Web/fast: a c"), gone, asked(), 10)
	if err != nil {
		t.Fatal(err)
	}
	wantRules(t, later, "a c", "b")
	back, _, err := made(export("Web/fast: a b c"), later, asked(), 10)
	if err != nil {
		t.Fatal(err)
	}
	wantRules(t, back, "a b c", "")
	// Somebody made the list shorter in Git.
	shorter := strings.Replace(string(later), `"deleteRules":[{"orgId":1,"uid":"b"}],`, "", 1)
	if shorter == string(later) {
		t.Fatalf("the file has no list to make shorter:\n%s", later)
	}
	kept, _, err := made(export("Web/fast: a c"), []byte(shorter), asked(), 10)
	if err != nil {
		t.Fatal(err)
	}
	wantRules(t, kept, "a c", "")
}

// An export in which much is missing is more likely one of an empty database than the work of a person.
func TestManyRemovalsAtOnceWriteNothing(t *testing.T) {
	before := file(t, "Web/fast: a b c", "Payments/slow: d")
	for _, tc := range []struct {
		what   string
		export string
		most   int
		many   bool
	}{
		{"as many as are allowed", export("Web/fast: a b"), 2, false},
		{"one more", export("Web/fast: a"), 2, true},
		{"all of them", `{"apiVersion":1}`, 10, true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got, _, err := made(tc.export, before, asked(), tc.most)
			if many := errors.As(err, new(*TooManyRemovals)); many != tc.many || !many && err != nil {
				t.Errorf("rules = %s, %v, want too many: %v", got, err, tc.many)
			}
		})
	}
}

func TestNothingIsWrittenFromAnAnswerThatIsNotUnderstood(t *testing.T) {
	before := file(t, "Web/fast: a")
	failed := errors.New("no answer")
	for _, tc := range []struct {
		what, export, before string
		ask                  func(string) (State, error)
	}{
		{"no JSON", "<html>", string(before), asked()},
		{"another version", `{"apiVersion":2,"groups":[]}`, string(before), asked()},
		{"an error with the code 200", `{"message":"starting"}`, string(before), asked()},
		{"a group without a folder", export("/fast: a"), string(before), asked()},
		{"a rule without a UID", `{"apiVersion":1,"groups":[{"orgId":1,"name":"g","folder":"f","rules":[{"title":"x"}]}]}`, string(before), asked()},
		{"a file that somebody broke", export("Web/fast: a"), "groups: [", asked()},
		{"a rule that cannot be asked for", export("Web/fast: b"), string(before), func(string) (State, error) { return 0, failed }},
		{"a rule that came between the two calls", export("Web/fast: b"), string(before), func(string) (State, error) { return Present, nil }},
	} {
		t.Run(tc.what, func(t *testing.T) {
			if got, _, err := made(tc.export, []byte(tc.before), tc.ask, 10); err == nil {
				t.Errorf("rules made\n%s", got)
			}
		})
	}
}

// wantRules looks at which rules the file has, and which it names as removed, each in their order.
func wantRules(t *testing.T, file []byte, has, removed string) {
	t.Helper()
	doc, err := parse(file)
	if err != nil {
		t.Fatalf("%v in\n%s", err, file)
	}
	var rules []string
	gone := make([]string, 0, len(doc.DeleteRules))
	for _, group := range doc.Groups {
		for _, rule := range group.Rules {
			rules = append(rules, rule.uid())
		}
	}
	for _, rule := range doc.DeleteRules {
		gone = append(gone, rule.UID)
	}
	want := strings.Fields(has)
	slices.Sort(want)
	slices.Sort(rules)
	if !slices.Equal(rules, want) || !slices.Equal(gone, strings.Fields(removed)) {
		t.Errorf("the file has the rules %q and removes %q, want %q and %q:\n%s", rules, gone, want, strings.Fields(removed), file)
	}
}

// Whoever reads the reason knows how to go on.
func TestTooManyRemovalsSayWhatToDo(t *testing.T) {
	for _, c := range []struct {
		left string
		most int
		want string
	}{
		{"Web/fast: a", 1, "2 of the 3 rules of the file are not in Grafana any more, and maxRemovals is 1: put the rules back, or raise it"},
		{"", 10, "none of the 3 rules of the file is in Grafana any more: put the rules back, or name them under deleteRules in the file and take its groups out"},
	} {
		var groups []string
		if c.left != "" {
			groups = append(groups, c.left)
		}
		before := file(t, "Web/fast: a b c")
		gone := func(string) (State, error) { return Removed, nil }
		if _, _, err := rules([]byte(export(groups...)), before, gone, c.most); err == nil || err.Error() != c.want {
			t.Errorf("with %q left the error is\n%v\nwant\n%s", c.left, err, c.want)
		}
	}
	// The way out that the reason names.
	byHand := []byte(`{"apiVersion":1,"deleteRules":[{"orgId":1,"uid":"a"},{"orgId":1,"uid":"b"},{"orgId":1,"uid":"c"}]}`)
	doc, _, err := rules([]byte(export()), byHand, nil, 0)
	if err != nil || len(doc.DeleteRules) != 3 || len(doc.Groups) != 0 {
		t.Errorf("after the change by hand the file is %+v, %v", doc, err)
	}
}

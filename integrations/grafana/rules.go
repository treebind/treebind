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

// Package grafana is the driver of the bridge for Grafana (docs/adr/0115). It gives the alert rules as one object, whose file another Grafana
// provisions itself from. Only Grafana changes them: the bridge writes over what somebody changes in the file.
package grafana

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"sigs.k8s.io/yaml"
)

// State is what Grafana says of a rule that is not in its export.
type State int

const (
	// Removed is for a rule that does not exist, and Hidden for one that the token may not see: the export leaves out the rules of a folder
	// that was restricted, and says nothing.
	Removed State = iota + 1
	Hidden
	// Present is for one that does exist.
	Present
)

// TooManyRemovals is the error for an export in which more rules are missing than may go at once, or all of them.
type TooManyRemovals struct{ Missing, Of, Most int }

func (e *TooManyRemovals) Error() string {
	if e.Missing == e.Of {
		return fmt.Sprintf("none of the %d rules of the file is in Grafana any more: put the rules back, "+
			"or name them under deleteRules in the file and take its groups out", e.Of)
	}
	return fmt.Sprintf("%d of the %d rules of the file are not in Grafana any more, and maxRemovals is %d: put the rules back, or raise it",
		e.Missing, e.Of, e.Most)
}

// document is a provisioning file of Grafana.
type document struct {
	// ID is the one that the bridge knows the file by. Grafana does not look at it.
	ID          string    `json:"id"`
	APIVersion  int       `json:"apiVersion"`
	DeleteRules []removal `json:"deleteRules,omitempty"`
	Groups      []group   `json:"groups,omitempty"`
}

type removal struct {
	OrgID int64  `json:"orgId"`
	UID   string `json:"uid"`
}

type group struct {
	OrgID    int64  `json:"orgId"`
	Name     string `json:"name"`
	Folder   string `json:"folder"`
	Interval string `json:"interval,omitempty"`
	Rules    []rule `json:"rules"`
}

// rule is one as Grafana gives it. What is in it is not looked at, but for its UID.
type rule map[string]any

func (r rule) uid() string {
	uid, _ := r["uid"].(string)
	return uid
}

// where tells a group from every other one.
type where struct {
	org          int64
	folder, name string
}

func (g group) where() where { return where{g.OrgID, g.Folder, g.Name} }

// rules makes the file of the alert rules from an export of Grafana and the file that was there, which is empty when there was none. hidden are the
// rules that it keeps as they were, because the token may not see them.
//
// A Grafana that reads the file keeps a rule that is no longer in it, so one that is gone is named in deleteRules, and stays there until it is back
// or a person takes it out. ask says what became of a rule that the export does not have: only one that Grafana says does not exist is gone.
// When more than most are gone, or all, nothing is written.
func rules(export, before []byte, ask func(uid string) (State, error), most int) (file document, hidden []string, err error) {
	now, err := parse(export)
	if err != nil {
		return document{}, nil, fmt.Errorf("the export of Grafana cannot be used: %w", err)
	}
	var was document
	if len(bytes.TrimSpace(before)) > 0 {
		if was, err = parse(before); err != nil {
			return document{}, nil, fmt.Errorf("the file %s, which names the rules that were removed, cannot be used, so take back what was changed in it in Git: %w", fileName, err)
		}
	}
	has := map[string]bool{}
	for _, g := range now.Groups {
		for _, r := range g.Rules {
			has[r.uid()] = true
		}
	}

	gone, had := []removal{}, 0
	for _, g := range was.Groups {
		for _, r := range g.Rules {
			had++
			if has[r.uid()] {
				continue
			}
			state, err := ask(r.uid())
			switch {
			case err != nil:
				return document{}, nil, fmt.Errorf("what became of the rule %s is not known: %w", r.uid(), err)
			case state == Removed:
				gone = append(gone, removal{g.OrgID, r.uid()})
			case state == Hidden:
				now.keep(g, r)
				hidden = append(hidden, r.uid())
			default:
				return document{}, nil, fmt.Errorf("the rule %s was made while Grafana was asked", r.uid())
			}
		}
	}
	if len(gone) > most || had > 0 && len(gone) == had {
		return document{}, nil, &TooManyRemovals{len(gone), had, most}
	}

	now.DeleteRules = slices.DeleteFunc(append(gone, was.DeleteRules...), func(r removal) bool { return has[r.UID] })
	slices.SortFunc(now.DeleteRules, func(a, b removal) int { return cmp.Or(cmp.Compare(a.OrgID, b.OrgID), cmp.Compare(a.UID, b.UID)) })
	now.DeleteRules = slices.Compact(now.DeleteRules)
	// The order of the rules in a group is the one in which they are evaluated, and stays.
	slices.SortStableFunc(now.Groups, func(a, b group) int {
		return cmp.Or(cmp.Compare(a.Folder, b.Folder), cmp.Compare(a.Name, b.Name), cmp.Compare(a.OrgID, b.OrgID))
	})
	now.ID = string(AlertRules)
	return now, hidden, nil
}

// keep puts a rule of the file that was there into its group.
func (d *document) keep(from group, r rule) {
	for i, g := range d.Groups {
		if g.where() == from.where() {
			d.Groups[i].Rules = append(g.Rules, r)
			return
		}
	}
	from.Rules = []rule{r}
	d.Groups = append(d.Groups, from)
}

// parse reads a provisioning file with alert rules, which is YAML or JSON. It refuses what the caller could not tell from a removal.
func parse(text []byte) (document, error) {
	var d document
	// What is JSON is read as JSON: YAML knows other escapes.
	if !json.Valid(text) {
		var err error
		if text, err = yaml.YAMLToJSON(text); err != nil {
			return d, err
		}
	}
	in := json.NewDecoder(bytes.NewReader(text))
	// A number stays as it is written.
	in.UseNumber()
	if err := in.Decode(&d); err != nil {
		return d, err
	}
	if d.APIVersion != 1 {
		return d, errors.New("it is no provisioning file of version 1")
	}
	for _, g := range d.Groups {
		if g.Folder == "" || g.Name == "" {
			return d, fmt.Errorf("a group has no name or no folder (%q, %q)", g.Folder, g.Name)
		}
		for _, r := range g.Rules {
			if r.uid() == "" {
				return d, fmt.Errorf("a rule of the group %q has no UID", g.Name)
			}
		}
	}
	return d, nil
}

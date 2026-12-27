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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// grafanaStand is a Grafana that has rules in one group, some of which the token may not see.
type grafanaStand struct {
	mu            sync.Mutex
	rules, hidden []string
}

func (g *grafanaStand) set(rules, hidden []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rules, g.hidden = rules, hidden
}

func (g *grafanaStand) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	uid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/provisioning/alert-rules/"), "/export")
	switch {
	case r.Header.Get("Authorization") != "Bearer "+secret:
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Unauthorized"}`))
	case r.URL.Path == "/api/v1/provisioning/alert-rules/export":
		rules := make([]map[string]string, 0, len(g.rules))
		for _, uid := range g.rules {
			rules = append(rules, map[string]string{"uid": uid})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": 1, "groups": []any{
			map[string]any{"orgId": 1, "name": "fast", "folder": "Web", "interval": "1m", "rules": rules}}})
	case slices.Contains(g.hidden, uid):
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"user is not authorized"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"could not find alert rule"}`))
	}
}

func TestTheRulesOfGrafanaGoToOneFile(t *testing.T) {
	stand := &grafanaStand{}
	server := httptest.NewServer(stand)
	defer server.Close()
	p := newPlace(t)
	content := fmt.Sprintf("app: grafana\nvolume: %s\nfiles: files\nstate: state\nmaxRemovals: 2\n"+
		"every: 1h\nport: %d\ntokenFile: %s\n", p.dir, p.port, p.token)
	if err := os.WriteFile(p.config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAFANA_URL", server.URL)
	t.Setenv("GRAFANA_TOKEN_FILE", p.token)
	path := filepath.Join(p.dir, "files", "alert-rules.json")
	const abcd = "a b c d"
	// has gives the rules of the file, and the ones that it says are gone.
	has := func() (rules, gone []string) {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Groups      []struct{ Rules []struct{ UID string } }
			DeleteRules []struct{ UID string }
		}
		if err := json.Unmarshal(text, &file); err != nil {
			t.Fatal(err)
		}
		for _, g := range file.Groups {
			for _, r := range g.Rules {
				rules = append(rules, r.UID)
			}
		}
		for _, r := range file.DeleteRules {
			gone = append(gone, r.UID)
		}
		return rules, gone
	}
	stand.set([]string{"a", "b", "c", "d", "e"}, nil)
	log, _ := p.started(t)
	for _, step := range []struct {
		what          string
		rules, hidden string
		git           string
		code          int
		want, gone    string
	}{
		{"the first look", "a b c d e", "", "", http.StatusNoContent, "a b c d e", ""},
		{"a rule was removed", abcd, "", "", http.StatusNoContent, abcd, "e"},
		{"a folder was restricted", "a b c", "d", "", http.StatusNoContent, abcd, "e"},
		{"three are gone, and two may be", "a", "", "", http.StatusConflict, abcd, "e"},
		{"they are back", abcd, "", "", http.StatusNoContent, abcd, "e"},
		{"somebody changed the file in Git", abcd, "", `"interval": "9m"`, http.StatusNoContent, abcd, "e"},
	} {
		stand.set(strings.Fields(step.rules), strings.Fields(step.hidden))
		if step.git != "" {
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(text), `"interval": "1m"`, step.git, 1)
			if changed == string(text) {
				t.Fatalf("the file has no interval to change:\n%s", text)
			}
			if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		code, said := p.sync(t)
		if step.git != "" {
			if text, err := os.ReadFile(path); err != nil || strings.Contains(string(text), step.git) {
				t.Errorf("%s, and the file has it still, %v:\n%s", step.what, err, text)
			}
		}
		rules, gone := has()
		want, wantGone := strings.Fields(step.want), strings.Fields(step.gone)
		if code != step.code || !slices.Equal(rules, want) || !slices.Equal(gone, wantGone) {
			t.Errorf("%s: the answer is %d (%s), and the file has %q and removes %q, want %d, %q and %q\n%s",
				step.what, code, said, rules, gone, step.code, want, wantGone, log)
		}
	}
	if strings.Contains(log.String(), secret) {
		t.Error("the token is in the log")
	}
}

// Nothing is written to Grafana, so there is nothing to try with a file.
func TestOnlyTheListOfGrafanaIsTried(t *testing.T) {
	config := filepath.Join(t.TempDir(), "bridge.yaml")
	if err := os.WriteFile(config, []byte("app: grafana\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, second := versions(t, form("a", "one"), form("a", "two"))
	code, _, errs := command(t, checking, configFlag, config, first, second)
	if code != exitConfig || !strings.Contains(errs, "nothing is written to it") {
		t.Errorf("it ends with %d and says %s", code, errs)
	}
}

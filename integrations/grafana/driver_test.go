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
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// grafanaWith is a Grafana that has these groups, and says that a rule which is not in them is gone.
func grafanaWith(t *testing.T, groups ...string) Settings {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/provisioning/alert-rules/export" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"could not find alert rule"}`))
			return
		}
		_, _ = w.Write([]byte(export(groups...)))
	}))
	t.Cleanup(server.Close)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return Settings{Client: Client{URL: server.URL, TokenFile: file}, Directory: t.TempDir(), MaxRemovals: 10}
}

// answer runs the driver for a verb.
func answer(t *testing.T, s Settings, verb, input string) string {
	t.Helper()
	var out bytes.Buffer
	if err := s.Run(t.Context(), verb, strings.NewReader(input), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

type listed struct {
	Objects []struct {
		ID, Revision string
		Body         json.RawMessage
	}
}

func list(t *testing.T, s Settings) listed {
	t.Helper()
	var got listed
	out := answer(t, s, "list", "")
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Objects) != 1 || got.Objects[0].ID != "alert-rules" || got.Objects[0].Revision == "" {
		t.Fatalf("list = %s, %v, want the object alert-rules with a revision", out, err)
	}
	return got
}

func TestListGivesTheRulesAndWhatTheFileSaysIsGone(t *testing.T) {
	s := grafanaWith(t, "Web/fast: a b")
	first := list(t, s)
	wantRules(t, first.Objects[0].Body, "a b", "")
	if again := list(t, s); again.Objects[0].Revision != first.Objects[0].Revision {
		t.Error("the revision is another one, and nothing changed")
	}
	if err := os.WriteFile(filepath.Join(s.Directory, fileName), file(t, "Web/fast: a b c"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := list(t, s)
	wantRules(t, later.Objects[0].Body, "a b", "c")
	if later.Objects[0].Revision == first.Objects[0].Revision {
		t.Error("the revision is the same, and a rule is gone")
	}
}

// What is in the directory comes from the repository, and a link there can lead to any file of the volume.
func TestALinkInThePlaceOfTheFileIsNotFollowed(t *testing.T) {
	s := grafanaWith(t, "Web/fast: a")
	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, file(t, "Web/fast: a b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(s.Directory, fileName)); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(t.Context(), "list", nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Error("the link was followed")
	}
}

// Grafana is the source. The bridge asks for a write only when the directory has a file that is not from there.
func TestNothingIsWrittenToGrafana(t *testing.T) {
	// There is no Grafana to ask, and none is needed.
	s := Settings{Directory: t.TempDir()}
	for _, verb := range []string{"put", "remove"} {
		out := answer(t, s, verb, `{"objects":[{"id":"mine","revision":"","body":{}},{"id":"yours"}]}`)
		var got struct{ Results []struct{ ID, Error string } }
		if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Results) != 2 {
			t.Fatalf("%s = %s, %v, want two results", verb, out, err)
		}
		for i, id := range []string{"mine", "yours"} {
			if r := got.Results[i]; r.ID != id || !strings.Contains(r.Error, "does not come from Grafana") {
				t.Errorf("%s gave %+v for %s, want that it does not come from Grafana", verb, r, id)
			}
		}
		if strings.Contains(out, `"now"`) {
			t.Errorf("%s says what Grafana has: %s", verb, out)
		}
	}
	if err := s.Run(t.Context(), "take", nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Error("a verb that is none has no error")
	}
}

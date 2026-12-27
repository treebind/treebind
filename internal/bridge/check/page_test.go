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

package check_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/treebind/treebind/internal/bridge/check"
	"github.com/treebind/treebind/internal/bridge/driver"
	"github.com/treebind/treebind/internal/bridge/settings"
)

// notes is the application that the driver of docs/writing-a-driver.md is for.
type notes struct {
	mu   sync.Mutex
	list []map[string]any
	// writes makes the versions, and careless is an application that looks at no version.
	writes   int
	careless bool
}

// inPage is how many notes a page has.
const inPage = 2

func (n *notes) at(id string) int {
	return slices.IndexFunc(n.list, func(note map[string]any) bool { return note["id"] == id })
}

func (n *notes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	id := strings.TrimPrefix(r.URL.Path, "/notes/")
	at := n.at(id)
	matches := at >= 0 && r.Header.Get("If-Match") == fmt.Sprint(n.list[at]["version"]) || at < 0 && r.Header.Get("If-None-Match") == "*"
	var answer any
	switch {
	case r.URL.Path == "/notes":
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from, to := min((page-1)*inPage, len(n.list)), min(page*inPage, len(n.list))
		next := any(nil)
		if to < len(n.list) {
			next = page + 1
		}
		answer = map[string]any{"notes": n.list[from:to], "next": next}
	case r.Method != http.MethodPut && at < 0:
		w.WriteHeader(http.StatusNotFound)
		return
	case r.Method == http.MethodGet:
		answer = n.list[at]
	case !matches && !n.careless:
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	case r.Method == http.MethodDelete:
		n.list = slices.Delete(n.list, at, at+1)
	default:
		note := map[string]any{"author": "somebody"}
		if err := json.NewDecoder(r.Body).Decode(&note); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n.writes++
		note["id"], note["version"] = id, n.writes
		if at < 0 {
			n.list = append(n.list, note)
		} else {
			n.list[at] = note
		}
		answer = note
	}
	_ = json.NewEncoder(w).Encode(answer)
}

// tested gives a block of the page.
func tested(t *testing.T, name string) string {
	t.Helper()
	page, err := os.ReadFile("../../../docs/writing-a-driver.md")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile("(?s)<!-- tested: " + name + " -->\n```[a-z]+\n(.*?)```").FindSubmatch(page)
	if block == nil {
		t.Fatalf("the page has no block %s", name)
	}
	return string(block[1])
}

func TestTheDriverOfThePageKeepsTheRules(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil && os.Getenv("CI") == "" {
		t.Skip("there is no python3")
	}
	dir := t.TempDir()
	script, config := filepath.Join(dir, "driver.py"), filepath.Join(dir, "bridge.yaml")
	for path, name := range map[string]string{script: "driver", config: "settings"} {
		if err := os.WriteFile(path, []byte(tested(t, name)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := settings.Load(config)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"python3", "/etc/bridge/driver.py"}; !slices.Equal(s.Driver, want) {
		t.Errorf("the settings run %q, want %q", s.Driver, want)
	}
	files := [][]byte{[]byte(`{"id":"new1","title":"A note","text":"one"}`), []byte(`{"id":"new1","title":"A note","text":"two"}`)}

	for _, careless := range []bool{false, true} {
		app := &notes{careless: careless}
		for _, id := range []string{"a", "b", "c"} {
			app.writes++
			app.list = append(app.list, map[string]any{"id": id, "title": id, "text": id, "version": app.writes})
		}
		server := httptest.NewServer(app)
		defer server.Close()
		t.Setenv("NOTES_URL", server.URL)
		d, err := driver.New([]string{python, script}, func(line string) { t.Log(line) })
		if err != nil {
			t.Fatal(err)
		}
		var broken []string
		tried := 0
		err = check.Driver(t.Context(), d, s.Object, files, func(r check.Result) {
			if tried++; r.Err != nil {
				broken = append(broken, r.Rule+": "+r.Err.Error())
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !careless && (len(broken) > 0 || tried != 12) {
			t.Errorf("%d rules were tried, and these are broken: %q", tried, broken)
		}
		if careless && !slices.Contains(broken, "an object that has changed since is not written: it was written over") {
			t.Errorf("with an application that looks at no version these are broken: %q", broken)
		}
		if len(app.list) != 3 {
			t.Errorf("the application has %v afterwards", app.list)
		}
	}
}

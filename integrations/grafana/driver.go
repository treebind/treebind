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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// fileName is the file of the alert rules in the directory that the Treebind syncs. The bridge calls it after the ID of the object.
const fileName = string(AlertRules) + ".json"

// maxFile is the longest file that is read.
const maxFile = maxAnswer

// Settings is what the driver works with.
type Settings struct {
	Client Client
	// Directory has the file that the bridge wrote before.
	Directory string
	// MaxRemovals is the most rules that may be gone at once.
	MaxRemovals int
}

// object, listing and results are what the bridge reads (docs/bridge.md).
type object struct {
	ID       string          `json:"id"`
	Revision string          `json:"revision"`
	Body     json.RawMessage `json:"body"`
}

type listing struct {
	Objects []object `json:"objects"`
}

type result struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

type results struct {
	Results []result `json:"results"`
}

// Run is one call of the bridge. Nothing is ever written to Grafana: the bridge asks for that only when the directory has a file that does not come from
// there, and is told so.
func (s Settings) Run(ctx context.Context, verb string, in io.Reader, out, log io.Writer) error {
	switch verb {
	case "list":
		has, err := s.rules(ctx, log)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(listing{Objects: []object{has}})
	case "put", "remove":
		var asked listing
		if err := json.NewDecoder(in).Decode(&asked); err != nil {
			return err
		}
		answer := results{Results: []result{}}
		for _, o := range asked.Objects {
			answer.Results = append(answer.Results, result{ID: o.ID, Error: "it does not come from Grafana, and nothing is written there: take the file out of the directory"})
		}
		return json.NewEncoder(out).Encode(answer)
	}
	return fmt.Errorf("%q is not a verb of a driver", verb)
}

// rules gives the alert rules as the object that the bridge keeps in a file.
func (s Settings) rules(ctx context.Context, log io.Writer) (object, error) {
	before, err := s.before()
	if err != nil {
		return object{}, err
	}
	export, err := s.Client.Export(ctx, AlertRules)
	if err != nil {
		return object{}, err
	}
	file, hidden, err := rules(export, before, func(uid string) (State, error) { return s.Client.Rule(ctx, uid) }, s.MaxRemovals)
	if err != nil {
		return object{}, err
	}
	if len(hidden) > 0 {
		_, _ = fmt.Fprintf(log, "the token may not see %d rules any more, which stay in the file as they were: %s\n", len(hidden), strings.Join(hidden, ", "))
	}
	body, err := json.Marshal(file)
	if err != nil {
		return object{}, err
	}
	sum := sha256.Sum256(body)
	return object{ID: file.ID, Revision: hex.EncodeToString(sum[:]), Body: body}, nil
}

// before reads the file that was written last. It is nothing when there is none.
func (s Settings) before() ([]byte, error) {
	dir, err := os.OpenRoot(s.Directory)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	seen, err := dir.Lstat(fileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !seen.Mode().IsRegular() || seen.Size() > maxFile {
		return nil, fmt.Errorf("%s is no file that the bridge wrote", fileName)
	}
	return dir.ReadFile(fileName)
}

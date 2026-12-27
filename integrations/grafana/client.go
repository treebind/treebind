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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/treebind/treebind/internal/bridge/service"
)

// Kind is one of the kinds of objects that Grafana exports, as its address has it.
type Kind string

// AlertRules are the rule groups of all folders.
const AlertRules Kind = "alert-rules"

const (
	// answerTime is how long an answer may take, and maxAnswer how long it may be.
	answerTime = 30 * time.Second
	maxAnswer  = 64 << 20
)

// Client asks a Grafana. It uses the endpoints of the file export alone, which are the ones of that API that are not deprecated.
type Client struct {
	// URL is the address of Grafana, with the path that it is served under.
	URL string
	// TokenFile has the token of a service account. It is read for each request, so that a Secret can be changed.
	TokenFile string
	// Timeout is for one request, 30 seconds when it is zero.
	Timeout time.Duration
}

// noRedirect keeps the token from the address that a redirect names. Grafana sends one to its login page, and never with an export.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Export gives what Grafana has of a kind, as a provisioning file in JSON.
func (c *Client) Export(ctx context.Context, kind Kind) ([]byte, error) {
	code, body, err := c.get(ctx, string(kind), "export")
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, c.refused(code, body)
	}
	return body, nil
}

// Rule says what became of a rule that the export does not have.
func (c *Client) Rule(ctx context.Context, uid string) (State, error) {
	code, body, err := c.get(ctx, string(AlertRules), uid, "export")
	if err != nil {
		return 0, err
	}
	switch said := message(body); {
	case code == http.StatusOK:
		return Present, nil
	case code == http.StatusNotFound && strings.Contains(said, "could not find alert rule"):
		// Only these words say it. A gateway that does not know the address has a message of its own.
		return Removed, nil
	case code == http.StatusForbidden && said != "":
		return Hidden, nil
	}
	return 0, c.refused(code, body)
}

func (c *Client) get(ctx context.Context, path ...string) (code int, body []byte, err error) {
	token, err := service.ReadToken(c.TokenFile)
	if err != nil {
		return 0, nil, fmt.Errorf("the token cannot be read: %w", err)
	}
	for i := range path {
		path[i] = url.PathEscape(path[i])
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(c.Timeout, answerTime))
	defer cancel()
	address := strings.TrimSuffix(c.URL, "/") + "/api/v1/provisioning/" + strings.Join(path, "/") + "?format=json"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Authorization", "Bearer "+string(token))
	request.Header.Set("Accept", "application/json")
	answer, err := noRedirect.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = answer.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(answer.Body, maxAnswer+1))
	if err == nil && len(body) > maxAnswer {
		err = errors.New("the answer is too long")
	}
	return answer.StatusCode, body, err
}

// refused is the error for an answer that is not the one that was asked for. A server can say the token back, which is not to be in a log.
func (c *Client) refused(code int, body []byte) error {
	said := message(body)
	if token, _ := service.ReadToken(c.TokenFile); len(token) > 0 {
		said = strings.ReplaceAll(said, string(token), "<token>")
	}
	if said == "" {
		said = "no message of Grafana"
	}
	return fmt.Errorf("the answer of Grafana is %d (%s)", code, said)
}

// message is what Grafana says with an error, and nothing for an answer that is not one of Grafana.
func message(body []byte) string {
	var said struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &said)
	return said.Message
}

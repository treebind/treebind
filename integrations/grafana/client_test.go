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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const token = "a token of the test"

// stand is a Grafana that has one answer for everything.
func stand(t *testing.T, code int, body string) (*Client, *http.Request) {
	t.Helper()
	asked := new(http.Request)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = *r.Clone(t.Context())
		if code >= 300 && code < 400 {
			w.Header().Set("Location", "/login")
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Client{URL: server.URL + "/grafana/", TokenFile: file, Timeout: time.Second}, asked
}

func TestTheClientAsksForTheExportWithItsToken(t *testing.T) {
	c, asked := stand(t, http.StatusOK, `{"apiVersion":1}`)
	got, err := c.Export(t.Context(), AlertRules)
	if err != nil || string(got) != `{"apiVersion":1}` {
		t.Fatalf("Export = %q, %v", got, err)
	}
	if want := "/grafana/api/v1/provisioning/alert-rules/export?format=json"; asked.URL.String() != want || asked.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("it asked for %s with %q, want %s and the token", asked.URL, asked.Header.Get("Authorization"), want)
	}
}

// Only the answer of Grafana itself says that a rule is gone. The 404 of a proxy would remove live rules in every Grafana that reads the file.
func TestOnlyGrafanaSaysThatARuleIsGone(t *testing.T) {
	for _, tc := range []struct {
		what string
		code int
		body string
		want State
	}{
		{"it is there", http.StatusOK, `{"apiVersion":1,"groups":[]}`, Present},
		{"it is gone", http.StatusNotFound, `{"message":"could not find alert rule"}`, Removed},
		{"it may not be seen", http.StatusForbidden, `{"statusCode":403,"messageId":"alerting.unauthorized","message":"user is not authorized"}`, Hidden},
		{"a proxy does not know the address", http.StatusNotFound, "<html>404 page not found</html>", 0},
		{"a gateway does not know the address, and says it as Grafana would", http.StatusNotFound, `{"message":"no Route matched with those values"}`, 0},
		{"another program does not know it", http.StatusNotFound, `{"error":"not found"}`, 0},
		{"a proxy does not let it through", http.StatusForbidden, "<html>forbidden</html>", 0},
		{"the token is not taken", http.StatusUnauthorized, `{"message":"Invalid API key"}`, 0},
		{"it is starting", http.StatusServiceUnavailable, `{"message":"starting"}`, 0},
		{"it wants a login", http.StatusFound, "", 0},
	} {
		t.Run(tc.what, func(t *testing.T) {
			c, asked := stand(t, tc.code, tc.body)
			got, err := c.Rule(t.Context(), "a/b c")
			if got != tc.want || (err == nil) != (tc.want != 0) {
				t.Errorf("Rule = %v, %v, want %v", got, err, tc.want)
			}
			if want := "/grafana/api/v1/provisioning/alert-rules/a%2Fb%20c/export?format=json"; asked.URL.String() != want {
				t.Errorf("it asked for %s, want %s", asked.URL, want)
			}
		})
	}
}

func TestAnErrorSaysWhatGrafanaAnsweredAndNotTheToken(t *testing.T) {
	c, _ := stand(t, http.StatusUnauthorized, `{"message":"Invalid API key `+token+`"}`)
	_, err := c.Export(t.Context(), AlertRules)
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Invalid API key") || strings.Contains(err.Error(), token) {
		t.Errorf("the error is %v", err)
	}
	c.TokenFile = filepath.Join(t.TempDir(), "none")
	if err := c.refused(http.StatusBadGateway, []byte(`{"message":"no answer"}`)); !strings.Contains(err.Error(), "502 (no answer)") {
		t.Errorf("without a token the error is %v", err)
	}
	if _, err := c.Export(t.Context(), AlertRules); err == nil {
		t.Error("it asked without a token")
	}
}

func TestAnAnswerThatNeverEndsIsGivenUp(t *testing.T) {
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{"))
		w.(http.Flusher).Flush()
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(stop)
	c, _ := stand(t, http.StatusOK, "")
	c.URL, c.Timeout = server.URL, 50*time.Millisecond
	if _, err := c.Export(t.Context(), AlertRules); err == nil {
		t.Error("half an answer was taken for a whole one")
	}
}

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

package service

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/treebind/treebind/internal/bridge/settings"
)

// page gives a section of the page of the bridge (docs/bridge.md), and the YAML in it.
func page(t *testing.T, section string) (string, []string) {
	t.Helper()
	data, err := os.ReadFile("../../../docs/bridge.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, found := strings.Cut(string(data), "\n## "+section+"\n")
	if !found {
		t.Fatalf("docs/bridge.md has no section called %s", section)
	}
	text, _, _ = strings.Cut(text, "\n## ")
	written := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(text, -1)
	blocks := make([]string, 0, len(written))
	for _, block := range written {
		blocks = append(blocks, block[1])
	}
	return text, blocks
}

// named gives what the first column of the tables of a text names.
func named(text string) []string {
	rows := regexp.MustCompile("(?m)^\\| `([^`]+)` \\|").FindAllStringSubmatch(text, -1)
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row[1])
	}
	slices.Sort(names)
	return names
}

func TestThePageHasTheSettingsAndTheContainerThatFitThem(t *testing.T) {
	_, blocks := page(t, "The settings")
	path := filepath.Join(t.TempDir(), "bridge.yaml")
	if err := os.WriteFile(path, []byte(blocks[len(blocks)-1]), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := settings.Load(path)
	if err != nil {
		t.Fatalf("the settings of the page cannot be read: %v", err)
	}

	_, blocks = page(t, "How it runs")
	var pod struct {
		Containers []struct {
			Ports        []struct{ ContainerPort int }
			VolumeMounts []struct{ Name, MountPath, SubPath string }
		}
	}
	var hook struct {
		Hooks struct {
			PostPull struct {
				Service struct{ Port int }
				Path    string
			}
		}
	}
	for i, into := range []any{&pod, &hook} {
		if err := yaml.Unmarshal([]byte(blocks[i]), into); err != nil {
			t.Fatal(err)
		}
	}
	if got := pod.Containers[0].Ports[0].ContainerPort; got != s.Port || hook.Hooks.PostPull.Service.Port != s.Port || hook.Hooks.PostPull.Path != agentPath {
		t.Errorf("the container has the port %d and the hook is %+v, want the port %d of the settings and %s", got, hook.Hooks.PostPull, s.Port, agentPath)
	}
	mounts := map[string]bool{}
	for _, m := range pod.Containers[0].VolumeMounts {
		mounts[m.MountPath] = true
	}
	for _, dir := range []string{s.Volume, filepath.Dir(s.TokenFile), "/etc/bridge"} {
		if !mounts[dir] {
			t.Errorf("the container has nothing at %s", dir)
		}
	}
}

func TestThePageHasTheMetricsAndTheReasons(t *testing.T) {
	_, registry, _ := reporting(t)
	want := append(slices.Collect(maps.Values(reasons)), failed)
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		want = append(want, family.GetName())
	}
	// It has no series before the first call.
	want = append(want, "treebind_bridge_driver_duration_seconds")
	slices.Sort(want)
	text, _ := page(t, "See how it is doing")
	if got := named(text); !slices.Equal(got, want) {
		t.Errorf("the page names\n%q\nwant\n%q", got, want)
	}
}

// The alerts of the page are for the metrics and the port that a bridge has.
func TestTheAlertsOfThePageFitTheBridge(t *testing.T) {
	_, blocks := page(t, "See how it is doing")
	var monitor struct {
		Kind string
		Spec struct{ PodMetricsEndpoints []struct{ Port, Path string } }
	}
	var rule struct {
		Kind string
		Spec struct {
			Groups []struct {
				Rules []struct {
					Alert, Expr, For string
					Annotations      map[string]string
				}
			}
		}
	}
	if len(blocks) != 1 {
		t.Fatalf("the section has %d blocks of YAML, want 1", len(blocks))
	}
	one, two, _ := strings.Cut(blocks[0], "\n---\n")
	for text, into := range map[string]any{one: &monitor, two: &rule} {
		if err := yaml.Unmarshal([]byte(text), into); err != nil {
			t.Fatal(err)
		}
	}
	_, how := page(t, "How it runs")
	if ends := monitor.Spec.PodMetricsEndpoints; monitor.Kind != "PodMonitor" || len(ends) != 1 || ends[0].Path != "" ||
		!strings.Contains(how[0], "{name: "+ends[0].Port+", containerPort:") {
		t.Errorf("Prometheus is told to read %s %+v", monitor.Kind, ends)
	}

	_, registry, _ := reporting(t)
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	// What Prometheus adds to each metric of a PodMonitor.
	has := map[string][]string{}
	for _, family := range families {
		has[family.GetName()] = []string{"namespace", "pod"}
		for _, label := range family.GetMetric()[0].GetLabel() {
			has[family.GetName()] = append(has[family.GetName()], label.GetName())
		}
	}
	if rule.Kind != "PrometheusRule" || len(rule.Spec.Groups) != 1 || len(rule.Spec.Groups[0].Rules) != 2 {
		t.Fatalf("the second object is %+v, want a PrometheusRule with two alerts", rule)
	}
	for _, r := range rule.Spec.Groups[0].Rules {
		labels, is := has[regexp.MustCompile(`treebind_bridge_[a-z_]+`).FindString(r.Expr)]
		if !is || r.For == "" {
			t.Errorf("%s waits %q for %s, which no bridge has", r.Alert, r.For, r.Expr)
		}
		for _, text := range r.Annotations {
			for _, read := range regexp.MustCompile(`\$labels\.([a-z]+)`).FindAllStringSubmatch(text, -1) {
				if !slices.Contains(labels, read[1]) {
					t.Errorf("%s reads the label %s, which its metric does not have", r.Alert, read[1])
				}
			}
		}
	}
}

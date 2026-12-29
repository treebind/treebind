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

package controller

import (
	"context"
	"reflect"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	treebindv1alpha1 "github.com/treebind/treebind/api/v1alpha1"
	treebindv1beta1 "github.com/treebind/treebind/api/v1beta1"
)

// v1alpha1 and v1beta1 have one schema, which is what makes the conversion None right: it changes apiVersion and nothing
// else. v1alpha1 is deprecated, and is the version that objects are stored in for one more release (docs/adr/0120).
func TestTheTwoVersionsOfTheCRDDifferOnlyInTheirNames(t *testing.T) {
	var crd struct {
		Spec struct {
			Conversion any              `json:"conversion"`
			Versions   []map[string]any `json:"versions"`
		} `json:"spec"`
	}
	file := readRepoFile(t, "config", "crd", "bases", "treebind.github.io_treebinds.yaml")
	if err := yaml.Unmarshal([]byte(file), &crd); err != nil {
		t.Fatal(err)
	}
	if crd.Spec.Conversion != nil {
		t.Errorf("conversion = %v, want none, which is the strategy None", crd.Spec.Conversion)
	}
	if len(crd.Spec.Versions) != 2 {
		t.Fatalf("versions = %d, want 2", len(crd.Spec.Versions))
	}
	alpha, beta := crd.Spec.Versions[0], crd.Spec.Versions[1]
	for _, version := range []struct {
		fields                      map[string]any
		name                        string
		served, storage, deprecated any
	}{
		{alpha, treebindv1alpha1.GroupVersion.Version, true, true, true},
		{beta, treebindv1beta1.GroupVersion.Version, true, false, nil},
	} {
		if version.fields["name"] != version.name || version.fields["served"] != version.served ||
			version.fields["storage"] != version.storage || version.fields["deprecated"] != version.deprecated {
			t.Errorf("version %v: served %v, storage %v, deprecated %v, want %+v", version.fields["name"], version.fields["served"],
				version.fields["storage"], version.fields["deprecated"], []any{version.name, version.served, version.storage, version.deprecated})
		}
	}
	for _, field := range []string{"schema", "subresources", "additionalPrinterColumns"} {
		if alpha[field] == nil || !reflect.DeepEqual(alpha[field], beta[field]) {
			t.Errorf("the versions differ in %s: give the Treebind of api/v1alpha1 the markers of the one of api/v1beta1", field)
		}
	}
}

// warnings keeps what the API server warned a client of.
type warnings []string

func (w *warnings) HandleWarningHeader(_ int, _ string, text string) { *w = append(*w, text) }

var _ = Describe("Treebind versions", func() {
	ctx := context.Background()

	It("reads a Treebind of v1alpha1 as the same object in v1beta1, takes a change in either, and warns of v1alpha1", func() {
		var warned warnings
		config := rest.CopyConfig(cfg)
		config.WarningHandler = &warned
		c, err := client.New(config, client.Options{Scheme: k8sClient.Scheme()})
		Expect(err).NotTo(HaveOccurred())

		in := func(version string) *unstructured.Unstructured {
			object := &unstructured.Unstructured{}
			object.SetAPIVersion(treebindv1beta1.GroupVersion.Group + "/" + version)
			object.SetKind("Treebind")
			return object
		}
		alpha, beta := treebindv1alpha1.GroupVersion.Version, treebindv1beta1.GroupVersion.Version

		tb := newTreebind("versions")
		tb.Spec.Agent = newAgentSpec()
		made := in(alpha)
		made.SetName(tb.Name)
		made.SetNamespace(tb.Namespace)
		spec, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&tb.Spec)
		Expect(err).NotTo(HaveOccurred())
		made.Object["spec"] = spec
		Expect(c.Create(ctx, made)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, tb)).To(Succeed()) })
		Expect(warned).To(ContainElement(ContainSubstring("use treebind.github.io/v1beta1")))

		warned = nil
		read := in(beta)
		Expect(c.Get(ctx, client.ObjectKeyFromObject(tb), read)).To(Succeed())
		Expect(read.GetUID()).To(Equal(made.GetUID()))
		Expect(read.Object["spec"]).To(Equal(made.Object["spec"]))

		// The operator writes the status in v1beta1, and somebody who still has v1alpha1 in a manifest reads it.
		typed := &treebindv1beta1.Treebind{}
		Expect(c.Get(ctx, client.ObjectKeyFromObject(tb), typed)).To(Succeed())
		typed.Status.LastSyncedCommit = "0123456789abcdef0123456789abcdef01234567"
		Expect(c.Status().Update(ctx, typed)).To(Succeed())
		Expect(warned).To(BeEmpty())
		Expect(c.Get(ctx, client.ObjectKeyFromObject(tb), made)).To(Succeed())
		commit, _, err := unstructured.NestedString(made.Object, "status", "lastSyncedCommit")
		Expect(err).NotTo(HaveOccurred())
		Expect(commit).To(Equal(typed.Status.LastSyncedCommit))
	})
})

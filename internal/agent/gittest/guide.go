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

package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/treebind/treebind/internal/agent/layout"
)

// cLocale is the locale that Git words its messages in, so that a test reads them as they are written.
const cLocale = "C"

// A page of docs/ that gives commands for a person to type marks each of them with a line
// `<!-- tested: name -->` before its fenced block, so that a test runs the block as it is written, on a real
// repository, and the test is what says whether the page is true (docs/deletion-guard.md is the first such page).

// Page returns the text of a page of docs/, for a test of a package under internal/agent, whose working directory is
// three levels below the root of the repository.
func Page(t *testing.T, page string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", page))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Block returns the shell block that follows the marker of the name in a page of docs/.
func Block(t *testing.T, page, name string) string {
	t.Helper()
	marker := "<!-- tested: " + name + " -->\n```sh\n"
	_, rest, found := strings.Cut(Page(t, page), marker)
	if !found {
		t.Fatalf("docs/%s has no block marked %q", page, name)
	}
	block, _, found := strings.Cut(rest, "\n```")
	if !found {
		t.Fatalf("the block %q of docs/%s is not closed", name, page)
	}
	return block + "\n"
}

// Output returns the block that follows the marker `<!-- output: name -->` in a page of docs/, which is what a command of the
// page writes, so that a test can hold it to what the code makes.
func Output(t *testing.T, page, name string) string {
	t.Helper()
	marker := "<!-- output: " + name + " -->\n```\n"
	_, rest, found := strings.Cut(Page(t, page), marker)
	if !found {
		t.Fatalf("docs/%s has no output marked %q", page, name)
	}
	block, _, found := strings.Cut(rest, "\n```")
	if !found {
		t.Fatalf("the output %q of docs/%s is not closed", name, page)
	}
	return block + "\n"
}

// MountPathVariable and SubPathVariable are the variables of the agent's container that the commands of the pages read, so that a
// person has nothing to fill in. They are those of package config, which holds them to these: tests of what it imports use this package.
const (
	MountPathVariable = "TREEBIND_MOUNT_PATH"
	SubPathVariable   = "TREEBIND_SUB_PATH"
)

// openVolume is the name of the block with which a page that gives commands for the volume says where Git finds it.
const openVolume = "open-the-volume"

// RunBlock runs the block of the page as a person does who opened a shell in the sync pod: after the block that says where the
// volume is, with the variables of the agent's container, and with Git as the only program, because the image of the agent has a
// shell and Git and no other tool. The variables in extra, each NAME=value, are set as well. It returns what the two blocks wrote
// to standard output and error, and fails the test when one of them fails. Without a shell or Git here it skips the test, as the
// tests of the Runner do.
func (f *Fixture) RunBlock(t *testing.T, l layout.Layout, page, name string, extra ...string) string {
	t.Helper()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not here, and the commands of the page need it")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not here, and the commands of the page need it")
	}
	bin, home := TempDir(t), TempDir(t)
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell, "-e", "-c", Block(t, page, openVolume)+Block(t, page, name))
	cmd.Dir = home
	// The commands of a page that are run here read and write refs and files, and make no commit, so they need no identity.
	// TMPDIR is where a block writes for itself: in the pod, whose root is read only, it is not set.
	cmd.Env = append([]string{
		"PATH=" + bin, "HOME=" + home, "TMPDIR=" + home, "LC_ALL=" + cLocale,
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
		MountPathVariable + "=" + l.Root, SubPathVariable + "=" + l.SubPath,
	}, extra...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the block %q failed: %v\n%s", name, err, out)
	}
	return string(out)
}

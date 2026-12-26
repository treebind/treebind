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
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/layout"
	"github.com/treebind/treebind/internal/agent/place"
)

// Held is a Git command that a test started and that waits inside a write, holding the lock files
// of it, until the test kills it: what a Git that is killed in the middle of a write leaves behind
// is a lock file that nothing removes (docs/adr/0028).
//
// Git is held with what a shell has built in, because the image of the agent has no sleep: a hook
// of reference-transaction, or a filter, that waits for a file that nobody opens. They are set on
// the command line of this one command, and are not what the Runner runs: it takes them out.
type Held struct {
	t    *testing.T
	cmd  *exec.Cmd
	done chan struct{}
	out  *strings.Builder
}

// HoldRef starts plain Git on the checkout of a layout, with the arguments, and returns once it
// waits with the locks of the refs that it updates held, at the transaction that updates ref.
func (f *Fixture) HoldRef(l layout.Layout, ref string, args ...string) *Held {
	f.T.Helper()
	dir := filepath.Join(f.root, "hold-hooks")
	f.script(filepath.Join(dir, "reference-transaction"), `if [ "$1" = prepared ]; then
  while read old new name; do
    if [ "$name" = "$HOLD_NAME" ]; then
      echo waiting > "$HOLD_FLAG"
      read nothing < "$HOLD_FIFO"
    fi
  done
fi
exit 0`)
	return f.hold(l, ref, []string{"-c", "core.hooksPath=" + dir}, args)
}

// HoldIndex starts plain Git to add the file to the index of the checkout of a layout, and returns
// once it waits with the lock of the index held, in the middle of reading the file. The file has to
// be one that has changed.
func (f *Fixture) HoldIndex(l layout.Layout, file string) *Held {
	f.T.Helper()
	clean := filepath.Join(f.root, "hold-clean")
	f.script(clean, `if [ "$1" = "$HOLD_NAME" ]; then
  echo waiting > "$HOLD_FLAG"
  read nothing < "$HOLD_FIFO"
fi
while IFS= read -r line; do printf '%s\n' "$line"; done`)
	attributes := filepath.Join(f.root, "hold-attributes")
	if err := os.WriteFile(attributes, []byte("* filter=hold\n"), 0o644); err != nil {
		f.T.Fatal(err)
	}
	settings := []string{"-c", "core.attributesFile=" + attributes, "-c", "filter.hold.clean=" + clean + " %f"}
	return f.hold(l, file, settings, []string{"add", "--", file})
}

func (f *Fixture) script(path, body string) {
	f.T.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.T.Fatal(err)
	}
	WriteProgram(f.T, path, "#!/bin/sh\n"+body+"\n")
}

// WriteProgram writes a program that a test runs. No command begins while the file is open: one that does, in a test beside this one, has
// the open file too until its own program runs, and the system does not run a file that is open for writing ("text file busy").
func WriteProgram(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f *Fixture) hold(l layout.Layout, name string, settings, args []string) *Held {
	f.T.Helper()
	fifo, flag := filepath.Join(f.root, "hold-fifo"), filepath.Join(f.root, "hold-flag")
	_ = os.Remove(fifo)
	_ = os.Remove(flag)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		f.T.Fatal(err)
	}
	cmd := exec.Command(f.git, append(settings, args...)...)
	cmd.Dir = l.WorkTree
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", defaultHash(),
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_DIR=" + l.GitDir, "GIT_WORK_TREE=" + l.WorkTree,
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		"HOLD_NAME=" + name, "HOLD_FLAG=" + flag, "HOLD_FIFO=" + fifo,
	}
	// A group of its own, so that the hook or the filter that Git started is killed with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	h := &Held{t: f.T, cmd: cmd, done: make(chan struct{}), out: &strings.Builder{}}
	cmd.Stdout, cmd.Stderr = h.out, h.out
	if err := cmd.Start(); err != nil {
		f.T.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		close(h.done)
	}()
	f.T.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(flag); err == nil {
			return h
		}
		select {
		case <-h.done:
			f.T.Fatalf("git %s ended before it waited: %s", strings.Join(args, " "), h.out)
		default:
		}
		if time.Now().After(deadline) {
			f.T.Fatalf("git %s did not wait: %s", strings.Join(args, " "), h.out)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Kill kills the command and everything it started with SIGKILL, so that it cannot remove the lock
// files it holds, and waits for it to end.
func (h *Held) Kill() {
	h.t.Helper()
	if err := syscall.Kill(-h.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		h.t.Fatal(err)
	}
	select {
	case <-h.done:
	case <-time.After(20 * time.Second):
		h.t.Fatal("the command did not end after SIGKILL")
	}
}

// HeldGit is a stand-in for the git binary that holds a command of an update, of a resolution or of a commit, and that a test
// kills there or lets go on. A Runner that is given Binary as its git runs it as it runs any other.
type HeldGit struct {
	t *testing.T
	// Binary is the path of the stand-in.
	Binary string
	flag   string
	pidOf  string
	fifo   string
}

func (f *Fixture) heldGit(dir string) *HeldGit {
	f.T.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.T.Fatal(err)
	}
	h := &HeldGit{t: f.T, Binary: filepath.Join(dir, "git"), flag: filepath.Join(dir, "flag"), pidOf: filepath.Join(dir, "pid"),
		fifo: filepath.Join(dir, "fifo")}
	for _, old := range []string{h.fifo, h.flag} {
		_ = os.Remove(old)
	}
	if err := syscall.Mkfifo(h.fifo, 0o600); err != nil {
		f.T.Fatal(err)
	}
	return h
}

// HoldFiles returns a stand-in that holds the n-th command that gives the agent the contents of files, before it gives any. The agent has
// removed the files that an update removes, has put the ones of the commands before in their place, which are place.GroupFiles
// each, and has looked at what is in the place of these and written none of them.
func (f *Fixture) HoldFiles(n int) *HeldGit {
	f.T.Helper()
	dir := filepath.Join(f.root, "hold-files")
	h := f.heldGit(dir)
	counter := filepath.Join(dir, "counter")
	_ = os.Remove(counter)
	f.script(h.Binary, `for arg in "$@"; do
  if [ "$arg" = --batch ]; then
    count=0
    if [ -f '`+counter+`' ]; then read count < '`+counter+`'; fi
    count=$((count + 1))
    echo "$count" > '`+counter+`'
    if [ "$count" = `+strconv.Itoa(n)+` ]; then
      echo $$ > '`+h.pidOf+`'
      echo waiting > '`+h.flag+`'
      read nothing < '`+h.fifo+`'
    fi
  fi
done
exec '`+f.git+`' "$@"`)
	return h
}

// SecondGroup returns the files of an update with as many new ones added before the file that it is the first that HoldFiles(2)
// holds: all that come before it, in the order of their paths, are put in place first. The name of the file ends in an extension.
func SecondGroup(files map[string]string, first string) map[string]string {
	all, before := maps.Clone(files), 0
	for name, content := range files {
		if name < first && content != "" {
			before++
		}
	}
	for i := range place.GroupFiles - before {
		// A digit comes before the letters that a file ends in.
		all[fmt.Sprintf("%s.%03d", strings.TrimSuffix(first, filepath.Ext(first)), i)] = "one of many\n"
	}
	return all
}

// HoldBranch returns a stand-in that holds the command that brings the branch to the commit of an update, after its files and the
// index, and that holds the locks of the ref.
func (f *Fixture) HoldBranch(branch string) *HeldGit {
	f.T.Helper()
	dir := filepath.Join(f.root, "hold-branch")
	f.script(filepath.Join(dir, "hooks", "reference-transaction"), `if [ "$1" = prepared ]; then
  while read old new name; do
    if [ "$name" = "$HOLD_NAME" ]; then
      echo waiting > "$HOLD_FLAG"
      read nothing < "$HOLD_FIFO"
    fi
  done
fi
exit 0`)
	return f.holdHook("update-ref", dir, "refs/heads/"+branch)
}

// HoldCommit returns a stand-in that holds every commit it runs at its commit-msg hook: Git has read the commit that the branch
// is at, which the new commit is made on, and has not moved the branch yet.
func (f *Fixture) HoldCommit() *HeldGit {
	f.T.Helper()
	dir := filepath.Join(f.root, "hold-commit")
	f.script(filepath.Join(dir, "hooks", "commit-msg"), `echo waiting > "$HOLD_FLAG"
read nothing < "$HOLD_FIFO"
exit 0`)
	return f.holdHook("commit", dir, "")
}

// holdHook makes the stand-in for a subcommand that is held by a hook in the directory, which is given the name. The setting of the
// Runner that takes hooks out is given the directory in its place, with what a shell has built in.
func (f *Fixture) holdHook(subcommand, dir, name string) *HeldGit {
	h := f.heldGit(dir)
	f.script(h.Binary, `held=
for arg in "$@"; do
  if [ "$arg" = `+subcommand+` ]; then held=yes; fi
done
if [ -z "$held" ]; then exec '`+f.git+`' "$@"; fi
echo $$ > '`+h.pidOf+`'
count=$#
seen=0
while [ "$seen" -lt "$count" ]; do
  arg=$1
  shift
  if [ "$arg" = core.hooksPath=/dev/null ]; then arg=core.hooksPath='`+filepath.Join(dir, "hooks")+`'; fi
  set -- "$@" "$arg"
  seen=$((seen + 1))
done
export HOLD_NAME='`+name+`' HOLD_FLAG='`+h.flag+`' HOLD_FIFO='`+h.fifo+`'
exec '`+f.git+`' "$@"`)
	return h
}

// WaitHeld waits until the command is held.
func (h *HeldGit) WaitHeld() {
	h.t.Helper()
	waitHeld(h.t, h.flag, "no command was held")
}

// Release lets the held command go on from where it waits, as if it had never been held.
func (h *HeldGit) Release() {
	h.t.Helper()
	release(h.t, h.fifo)
}

// HeldPush is a push that the repository holds in its pre-receive hook: it has the objects of the push and has told the
// pusher where its branches are, and it has not moved them yet. Every other push goes through.
type HeldPush struct {
	t          *testing.T
	flag, fifo string
}

// HoldPush makes the repository hold the push that sends the commit, until the test releases it. It is a hook of the
// repository, as a host runs one, which the settings of the pusher's Runner do not reach.
func (f *Fixture) HoldPush(commit string) *HeldPush {
	f.T.Helper()
	dir := filepath.Join(f.root, "hold-push")
	h := &HeldPush{t: f.T, flag: filepath.Join(dir, "flag"), fifo: filepath.Join(dir, "fifo")}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.T.Fatal(err)
	}
	_ = os.Remove(h.fifo)
	_ = os.Remove(h.flag)
	if err := syscall.Mkfifo(h.fifo, 0o600); err != nil {
		f.T.Fatal(err)
	}
	f.script(filepath.Join(f.Bare, "hooks", "pre-receive"), `while read old new ref; do
  if [ "$new" = '`+commit+`' ]; then
    echo waiting > '`+h.flag+`'
    read nothing < '`+h.fifo+`'
  fi
done
exit 0`)
	return h
}

// WaitHeld waits until the push is held.
func (h *HeldPush) WaitHeld() {
	h.t.Helper()
	waitHeld(h.t, h.flag, "no push was held")
}

// Release lets the repository go on with the push.
func (h *HeldPush) Release() {
	h.t.Helper()
	release(h.t, h.fifo)
}

// waitHeld waits until the flag of a held command is there.
func waitHeld(t *testing.T, flag, failure string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(flag); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(failure)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// release writes the line that a held command waits to read from the pipe. The pipe is opened without waiting, which fails
// while nothing has it open to read, so that a command that ended before it read is a failed test and not one that hangs.
func release(t *testing.T, fifo string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		pipe, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_, err = pipe.WriteString("go\n")
			if closed := pipe.Close(); err == nil {
				err = closed
			}
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		if !errors.Is(err, syscall.ENXIO) || time.Now().After(deadline) {
			t.Fatalf("the held command cannot be let go on: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Kill kills the held command and what it started with SIGKILL, as an out-of-memory kill does, so that it
// leaves what it had written and the locks that it held.
func (h *HeldGit) Kill() {
	h.t.Helper()
	data, err := os.ReadFile(h.pidOf)
	if err != nil {
		h.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		h.t.Fatal(err)
	}
	// The Runner gives the command a group of its own, whose number is the one of the command.
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		h.t.Fatal(err)
	}
}

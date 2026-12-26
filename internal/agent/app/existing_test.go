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

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/treebind/treebind/internal/agent/checkout"
	"github.com/treebind/treebind/internal/agent/commit"
	"github.com/treebind/treebind/internal/agent/config"
	"github.com/treebind/treebind/internal/agent/gittest"
	"github.com/treebind/treebind/internal/agent/pull"
	"github.com/treebind/treebind/internal/agent/push"
	"github.com/treebind/treebind/internal/agent/scan"
)

// The way of somebody who has an application with files and a repository with files: they set existingFiles to commit, and both sides have all of it, with
// the application's version where the two differ and nothing in the branch that is never committed (docs/adr/0112).
func TestTheFilesThatAreThereAndTheOnesOfTheBranchMeet(t *testing.T) {
	const below, secret = "sub/d.json", "id_ed25519"
	f := gittest.New(t)
	tip := f.Publish(testBranch, map[string]string{jsonA: "a\n", jsonB: "b\n", below: "d\n"})
	where := f.Layout(subDir)
	gittest.Write(t, where, jsonB, "b, of the application\n")
	gittest.Write(t, where, jsonC, "c, of the application\n")
	gittest.Write(t, where, secret, "not a key\n")
	r := start(t, func(o *Options) {
		o.Config.MountPath, o.Config.SubPath = f.Claim, subDir
		o.Config.RepoURL, o.Config.RepoBranch = f.URL, testBranch
		o.Config.SyncInterval, o.Config.SettleTime = time.Hour, settleFor
		o.Config.SyncDirection, o.Config.ExistingFiles = config.DirectionBidirectional, config.ExistingFilesCommit
		o.Config.CommitAuthorName, o.Config.CommitAuthorEmail, o.Config.CommitMessageTemplate = authorOfTheTests, emailOfTheTests, templateOfTests
		o.SyncClock, o.SyncRandom = newTickWall(), func() float64 { return 0.5 }
		o.ScanInterval, o.ScanGap = scanEvery, scanGap
		o.Checkout = func(ctx context.Context, options checkout.Options) (checkout.Result, error) {
			options.Git, options.FetchTimeout = f.GitOptions(), time.Minute
			return checkout.Open(ctx, options)
		}
		o.NewPuller = func(options pull.Options) (Puller, error) {
			options.Git = f.GitOptions()
			return pull.New(options)
		}
		o.NewScanner = func(options scan.Options) (Scanner, error) {
			options.Git = f.GitOptions()
			return scan.New(options)
		}
		o.NewCommitter = func(options commit.Options) (Committer, error) {
			options.Git = f.GitOptions()
			return commit.New(options)
		}
		o.NewPusher = func(options push.Options) (Pusher, error) {
			options.Git = f.GitOptions()
			return push.New(options)
		}
	})

	inBranch := func(args ...string) string { return strings.TrimSuffix(f.Plain(f.Bare, args...), "\n") }
	eventually(t, "the push of what the application had", func() bool { return inBranch("rev-parse", testBranch) != tip })

	r.waitForLog(t, "put the files of the branch main")
	for name, want := range map[string]string{jsonA: "a\n", jsonB: "b, of the application\n", jsonC: "c, of the application\n", below: "d\n"} {
		if got := gittest.Read(t, where, name); got != want {
			t.Errorf("%s has %q in the directory, want %q", name, got, want)
		}
		if got := f.Plain(f.Bare, "show", testBranch+":"+name); got != want {
			t.Errorf("%s has %q in the branch, want %q", name, got, want)
		}
	}
	if on := inBranch("rev-list", "--count", tip+".."+testBranch); on != "1" {
		t.Errorf("the branch has %s commits more, want one", on)
	}
	if files := inBranch("diff", "--name-status", tip, testBranch); files != "M\t"+jsonB+"\nA\t"+jsonC {
		t.Errorf("the commit has %q, want the two files of the application, and no secret", files)
	}
}

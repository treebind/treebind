# Tested Git hosts

Treebind talks plain Git, over ssh or https, so any host that speaks it should work. CI runs against a Git server of its own. This
page says which real hosts a release was run against, and what they did.

| Host | Way in | Treebind version | Date | Result | From the application to Git | From Git to the application |
| :-- | :-- | :-- | :-- | :-- | :-- | :-- |
| github.com | ssh, a key | v0.1.0-beta.4 | 2026-12-27 | Passed | 7 s | 7 s |
| github.com | https, a token | v0.1.0-beta.4 | 2026-12-27 | Passed | 6 s | 6 s |
| gitlab.com | | | | Not tested ([#412](https://github.com/treebind/treebind/issues/412)) | | |

*Passed* means that every step of [the run](#what-the-run-does) passed. The last two columns are how long one change took in that
run, with an `interval` of 15 seconds and a `settleTime` of 2 seconds. They are one measure each, not a promise.

The key was a deploy key of the repository. The token was one that a GitHub App made, given to the Treebind as any other token.

## What a host refuses

A host can refuse a push that is right for Git. The Treebind then says `Synced` is `False` with the reason `PushRejected`, the log of
the sync pod has the words of the host, and nothing is lost on either side
([what to do](recovering-from-a-conflict-or-a-rejected-push.md)).

| What | On GitHub |
| :-- | :-- |
| A file above the limit of the host | Tried with each run of the table. The agent does not commit a file above 100 MiB, and commits the others. With a higher [`largeFiles.maxMiB`](local-changes.md#it-leaves-out-a-file-that-is-larger-than-a-limit), GitHub refuses the push |
| A protected branch | Tried on 25 December 2026 with a GitHub App: the push is refused (`GH006`). With [pull requests](pull-requests.md) the change goes in through one |
| A secret that the host finds (push protection) | Not tried |
| Too many requests (rate limits) | Not tried |

[GitHub Apps](credentials.md#a-github-app) and [pull requests](pull-requests.md) say on their own pages what was tried of them.

## Run it on your host

You need Docker, [kind](https://kind.sigs.k8s.io), a repository for tests, and a credential that can write to it and to nothing else.
The run makes a branch with a random name that starts with `treebind-check-`, writes to no other, and removes it at the end. The
repository needs one commit before the first run.

With a deploy key and [the host keys that you checked](host-keys.md):

```sh
export GIT_HOST_URL=ssh://git@github.com/<owner>/<name>.git
export GIT_HOST_KEY=$HOME/check/id_ed25519 GIT_HOST_KNOWN_HOSTS=$HOME/check/known_hosts
make test-git-host RELEASED=1
```

With a token in a file:

```sh
export GIT_HOST_URL=https://github.com/<owner>/<name>.git
export GIT_HOST_TOKEN_FILE=$HOME/check/token
make test-git-host RELEASED=1
```

`RELEASED=1` takes the release that [the quickstart](quickstart.md) installs. Without it, the run builds the checkout. For a host with
another limit than GitHub's, set `GIT_HOST_REFUSES_MIB` to a size in MiB that it refuses, or to `0` to leave that step out. The first
lines of `hack/test-git-host.sh` list every setting.

It ends with a row for the table above. Open a pull request with it, or
[an issue](https://github.com/treebind/treebind/issues/new/choose) when a step fails.

## What the run does

1. The files of the repository reach the application.
2. The application writes a file, renames one and removes one: each is a commit on the branch, and an executable file stays one.
3. Somebody pushes a new file and removes one: the application sees both.
4. Both sides change the same file: the version of Git wins, and the Treebind says so.
5. The sync pod is killed while the application writes 60 files: each one is in the repository, added once.
6. The application writes a file that the host refuses: the agent leaves it out, and with a higher limit the host refuses the push.
7. The Treebind is deleted: the application keeps its files.

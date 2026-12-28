#!/usr/bin/env bash
# Runs a sync against a repository on a real Git host, as GitHub, and ends with a row for the table of docs/git-hosts.md. CI has no
# account on one, so a person runs it: once for each release (docs/releasing.md), and for a host that is not in the table yet.
#
# It installs the chart on a kind cluster, makes a branch with a name of its own in the repository, and syncs it with a claim: what an application writes,
# what somebody pushes, the same file changed on both sides, a sync pod that is killed, and a file that the host refuses. It writes to that branch
# only, and removes it at the end. Use a repository for tests all the same, and a credential that reaches nothing else.
#
# Usage: hack/test-git-host.sh      (make test-git-host makes the cluster, runs this and deletes it)
#
# Environment, beside the one of hack/pages.sh, where RELEASED=1 is for the published release in place of the checkout:
#   GIT_HOST_URL           ssh://git@github.com/<owner>/<name>.git, or https://github.com/<owner>/<name>.git
#   GIT_HOST_KEY           for ssh: the file of a private key without a passphrase that may write, as a deploy key
#   GIT_HOST_KNOWN_HOSTS   for ssh: the file with the host keys, which you got as docs/host-keys.md says
#   GIT_HOST_TOKEN_FILE    for https: the file of a token that may write
#   GIT_HOST_USERNAME      for https: the user name, when the host wants a certain one
#   GIT_HOST_REFUSES_MIB   the size of a file that the host refuses, 101 when unset, which is one more than GitHub takes. 0 leaves this step out
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

# shellcheck source=hack/pages.sh
source "$root/hack/pages.sh"

URL="${GIT_HOST_URL:-}"
REFUSES="${GIT_HOST_REFUSES_MIB:-101}"
# How long a change may take: an interval, a fifth of it, the settle time and what a host that is not quick adds. A file of 100 MiB takes longer.
BOUND=90
LARGE_BOUND=900

# needs_file NAME checks that the variable names a file, and gives its path from the root.
needs_file() {
  [ -s "${!1:-}" ] || fail "$1 is not a file with something in it: '${!1:-}'"
  realpath "${!1}"
}

case "$URL" in
  ssh://*)
    way="ssh, a key"
    key="$(needs_file GIT_HOST_KEY)"
    hosts="$(needs_file GIT_HOST_KNOWN_HOSTS)"
    GIT_SSH_COMMAND="$(printf 'ssh -i %q -o IdentitiesOnly=yes -o UserKnownHostsFile=%q -o GlobalKnownHostsFile=/dev/null -o StrictHostKeyChecking=yes -o BatchMode=yes' "$key" "$hosts")"
    export GIT_SSH_COMMAND
    secret=("--from-file=id=$key")
    auth="{sshKeySecretRef: {name: git-host, key: id}, knownHostsConfigMapRef: {name: git-host, key: known_hosts}}"
    ;;
  https://*)
    way="https, a token"
    token="$(needs_file GIT_HOST_TOKEN_FILE)"
    secret=("--from-file=token=$token")
    auth="{${GIT_HOST_USERNAME:+username: \"$GIT_HOST_USERNAME\", }tokenSecretRef: {name: git-host, key: token}}"
    ;;
  *) fail "GIT_HOST_URL is '$URL': set it to the ssh:// or https:// address of a repository for tests" ;;
esac
[[ "$REFUSES" =~ ^[0-9]+$ ]] || fail "GIT_HOST_REFUSES_MIB is '$REFUSES', which is no number of MiB"
host="$(sed -E 's#^[a-z]+://([^@/]*@)?([^:/]+).*#\2#' <<<"$URL")"

branch="treebind-check-$(od -An -N4 -tx4 /dev/urandom | tr -d ' ')"

# The person who works in the repository, with the credential of the sync and nothing of the Git configuration of this computer.
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0
export GIT_AUTHOR_NAME=person GIT_AUTHOR_EMAIL=person@example.com GIT_COMMITTER_NAME=person GIT_COMMITTER_EMAIL=person@example.com
person() { git -C "$scratch/person" "$@"; }

# push commits what is in the directory of the person and pushes it.
push() {
  person add -A
  person commit -qm "Work of a person"
  person push -q origin "HEAD:refs/heads/$branch"
}

# latest brings the directory of the person to the tip of the branch.
latest() {
  person fetch -q origin "+refs/heads/$branch:refs/remotes/origin/$branch"
  person checkout -qf --detach "refs/remotes/origin/$branch"
}

demo() { "$KUBECTL" -n demo "$@"; }
in_app() { demo exec app -- sh -c "$1"; }

# condition TYPE gives the status and the reason.
condition() { demo get treebind check -o jsonpath="{range .status.conditions[?(@.type==\"$1\")]}{.status} {.reason}{end}"; }

# until_it SECONDS WHAT COMMAND... runs the command until it passes, and leaves in took how long that was.
took=0
until_it() {
  local limit="$1" what="$2" from=$SECONDS
  shift 2
  until "$@" >/dev/null 2>&1; do
    [ $((SECONDS - from)) -lt "$limit" ] || fail "$what: not after ${limit}s"
    sleep 1
  done
  took=$((SECONDS - from))
  echo "ok: $what (${took}s)"
}

# What until_it waits for.
on_branch() { latest && [ "$(cat "$scratch/person/$1")" = "$2" ]; }
not_on_branch() { latest && [ ! -e "$scratch/person/$1" ]; }
in_the_application() { [ "$(in_app "cat '/data/$1'")" = "$2" ]; }
not_in_the_application() { in_app "test ! -e '/data/$1'"; }
says() { [ "$(condition "$1")" = "$2" ]; }
has_reason() { [[ "$(condition "$1")" == *" $2" ]]; }
at_the_tip() { latest && [ "$(demo get treebind check -o jsonpath='{.status.lastSyncedCommit}')" = "$(person rev-parse HEAD)" ]; }
whole_burst() { latest && [ "$(cat "$scratch"/person/burst/* | sort -n | tr '\n' ' ')" = "$(seq 1 60 | tr '\n' ' ')" ]; }

# The branch is removed when no agent is there any more that could make it again.
finish() {
  local status=$?
  set +e
  if [ "$status" -ne 0 ]; then
    diagnose
    diagnose() { :; }
  fi
  "$KUBECTL" -n demo delete treebind --all --timeout=120s >/dev/null 2>&1
  if [ -n "$(person ls-remote --heads origin "$branch" 2>/dev/null)" ]; then
    person push -q origin --delete "$branch" || echo "the branch $branch is still in the repository: remove it there" >&2
  fi
  (exit "$status")
  cleanup
}

fresh_cluster
trap finish EXIT
if [ -n "${token:-}" ]; then
  export GIT_HOST_USERNAME="${GIT_HOST_USERNAME:-}" GIT_HOST_TOKEN_FILE="$token" GIT_ASKPASS="$scratch/askpass"
  # shellcheck disable=SC2016 # The variables are for the program.
  printf '%s\n' '#!/bin/sh' 'case "$1" in Username*) echo "${GIT_HOST_USERNAME:-x}" ;; *) cat "$GIT_HOST_TOKEN_FILE" ;; esac' >"$GIT_ASKPASS"
  chmod +x "$GIT_ASKPASS"
fi

step "making the branch $branch"
git init -q "$scratch/person"
person remote add origin "$URL"
for name in first both renamed removed-in-git removed-in-app; do echo "$name" >"$scratch/person/$name.txt"; done
push

run "$QUICKSTART" install
check_images

step "syncing it with a claim"
"$KUBECTL" create namespace demo
demo create secret generic git-host "${secret[@]}"
[ -z "${hosts:-}" ] || demo create configmap git-host --from-file=known_hosts="$hosts"
demo apply -f - <<'EOF'
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data}
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests: {storage: 2Gi}
---
apiVersion: v1
kind: Pod
metadata: {name: app, labels: {app: app}}
spec:
  securityContext: {runAsUser: 65532, fsGroup: 65532, fsGroupChangePolicy: OnRootMismatch}
  containers:
  - name: app
    image: busybox:1.38
    command: [sh, -c, 'trap "exit 0" TERM; sleep infinity & wait']
    volumeMounts:
    - {name: data, mountPath: /data, subPath: files}
  volumes:
  - name: data
    persistentVolumeClaim: {claimName: data}
EOF
demo wait pod/app --for=condition=Ready --timeout=180s
demo apply -f - <<EOF
apiVersion: treebind.example.org/v1alpha1
kind: Treebind
metadata: {name: check}
spec:
  agent: {fsGroup: 65532}
  repository: {url: "$URL", branch: $branch, auth: $auth}
  target: {claimName: data, subPath: files}
  sync: {direction: bidirectional, interval: 15s, settleTime: 2s}
EOF
until_it 180 "the files of the repository are in the application" in_the_application first.txt first
until_it 180 "the Treebind is in sync" says Synced "True InSync"

step "what the application does"
in_app 'mkdir -p /data/scripts && echo written >/data/scripts/run.sh && chmod +x /data/scripts/run.sh'
until_it "$BOUND" "a file that it writes is a commit" on_branch scripts/run.sh written
write_took=$took
[ -x "$scratch/person/scripts/run.sh" ] || fail "the file is not executable in the repository"
in_app 'mv /data/renamed.txt /data/new-name.txt && rm /data/removed-in-app.txt'
until_it "$BOUND" "a file that it renames has its new name" on_branch new-name.txt renamed
[ ! -e "$scratch/person/renamed.txt" ] || fail "the old name is still in the repository"
until_it "$BOUND" "a file that it removes is gone" not_on_branch removed-in-app.txt

step "what somebody pushes"
latest
echo pushed >"$scratch/person/pushed.txt"
rm "$scratch/person/removed-in-git.txt"
push
until_it "$BOUND" "a file that is pushed is in the application" in_the_application pushed.txt pushed
push_took=$took
until_it "$BOUND" "a file that is removed is gone there" not_in_the_application removed-in-git.txt

step "the same file on both sides"
latest
echo "from Git" >"$scratch/person/both.txt"
in_app 'echo "from the application" >/data/both.txt'
push
until_it "$BOUND" "the Treebind says that it resolved a conflict" has_reason Conflict ConflictResolved
until_it "$BOUND" "the application has the version of Git" in_the_application both.txt "from Git"

step "a sync pod that is killed while the application writes"
in_app 'mkdir -p /data/burst; for i in $(seq 1 60); do echo "$i" >"/data/burst/$i"; sleep 0.2; done' &
writer=$!
sleep 5
demo delete pod check-sync-0 --grace-period=0 --force 2>/dev/null
wait "$writer"
until_it 180 "every file is in the repository" whole_burst
twice="$(person log --diff-filter=A --format= --name-only -- burst | sort | uniq -d)"
[ -z "$twice" ] || fail "these files were added more than once: $twice"
until_it 180 "the Treebind is in sync" says Synced "True InSync"
until_it "$BOUND" "it names the tip of the branch" at_the_tip

if [ "$REFUSES" -gt 0 ]; then
  step "a file of $REFUSES MiB"
  in_app "dd if=/dev/urandom of=/data/large.bin bs=1M count=$REFUSES 2>/dev/null && echo small >/data/small.txt"
  until_it "$BOUND" "the agent leaves it out" says FilesLeftOut "True FileTooLarge"
  until_it "$BOUND" "and commits the file beside it" on_branch small.txt small
  demo patch treebind check --type=merge -p "{\"spec\":{\"commit\":{\"largeFiles\":{\"maxMiB\":$((REFUSES + 1))}}}}"
  until_it "$LARGE_BOUND" "with a higher limit the host refuses it" says Synced "False PushRejected"
  demo logs check-sync-0 | grep -F 'reason=PushRejected' | tail -n 1
fi

step "the Treebind is deleted"
demo delete treebind check --timeout=120s
until_it 60 "the application keeps its files" in_the_application pushed.txt pushed

version="v$VERSION"
[ "$RELEASED" = 1 ] || version="$(git describe --always --dirty)"
step "passed. The row for docs/git-hosts.md, with an interval of 15 s"
echo "| $host | $way | $version | $(date -u +%F) | Passed | ${write_took} s | ${push_took} s |"

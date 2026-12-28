#!/usr/bin/env bash
# Runs docs/new-api-group.md on a kind cluster as a reader does: the last release with the API group treebind.example.org is
# installed with two Treebinds that sync, the commands of the page are run as they are written, and the checks in between hold that
# nothing is lost: the claims, the files on both sides, what the application wrote while no agent ran, and the history of
# the repository, to which the move adds no commit of its own. One of the Treebinds has everything that the new API refuses, and
# a mountPath of its own, whose checkout needs the command at the end of the page.
#
# The chart and the images of the release that the page upgrades to are those of the checkout (hack/pages.sh), unless RELEASED is 1.
#
# Usage: hack/test-migration.sh      (hack/test-upgrade.sh runs it when the newest release has the old group)
#
# The cluster has to be fresh. Environment, beside that of hack/pages.sh:
#   FROM_VERSION  the chart version to move from, without a leading v; 0.1.0-beta.5 when unset, the last one of the old group
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

# shellcheck source=hack/pages.sh
source "$root/hack/pages.sh"
# shellcheck source=hack/published-chart.sh
source "$root/hack/published-chart.sh"

PAGE=docs/new-api-group.md
FROM_VERSION="${FROM_VERSION:-0.1.0-beta.5}"
OLD_GROUP=treebind.example.org
NEW_GROUP=treebind.github.io
OLD="treebinds.$OLD_GROUP"
NEW="treebinds.$NEW_GROUP"

ok() { echo "ok: $*"; }
wait_for() {
  local limit="$1" what="$2" deadline
  shift 2
  deadline=$((SECONDS + limit))
  until "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$deadline" ] || fail "gave up after ${limit}s waiting for $what"
    sleep 2
  done
}
git_server() { "$KUBECTL" -n git-server exec deploy/git-server -- su git -c "git -C /srv/git/quickstart.git $*"; }
tip() { git_server "rev-parse main"; }
on_the_branch() { git_server "cat-file -e main:$1"; }
write() { "$KUBECTL" -n demo exec app -- sh -c "echo '$1' > /data/$1.txt"; }
# has_the_files POD DIR FILE...: every file is in the directory of the pod.
has_the_files() {
  local pod="$1" dir="$2" file
  shift 2
  # Through the shell, as the image of the agent has no program "test".
  for file in "$@"; do
    [ "$("$KUBECTL" -n demo exec "$pod" -- sh -c "[ -s '$dir/$file' ] && echo there || echo missing")" = there ] || fail "$pod does not have $dir/$file"
  done
}
pod_uid() { "$KUBECTL" -n demo get pod "$1" -o jsonpath='{.metadata.uid}'; }
claim_uids() { "$KUBECTL" -n demo get pvc -o jsonpath='{range .items[*]}{.metadata.name}={.metadata.uid} {end}'; }
condition() { "$KUBECTL" -n demo get "$1" "$2" -o jsonpath="{.status.conditions[?(@.type==\"$3\")].$4}"; }
at_the_tip() { [ "$("$KUBECTL" -n demo get "$1" "$2" -o jsonpath='{.status.lastSyncedCommit}')" = "$(tip)" ]; }

# The Treebind that has what the new API refuses. It is of the old group.
notes() {
  cat <<MANIFEST
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: notes-data, namespace: demo}
spec:
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 100Mi}}
---
apiVersion: $OLD_GROUP/v1alpha1
kind: Treebind
metadata: {name: notes, namespace: demo}
spec:
  repository:
    url: ssh://git@git-server.git-server.svc.cluster.local/srv/git/quickstart.git
    branch: main
    auth:
      sshKeySecretRef: {name: git-deploy-key, key: id_ed25519}
      knownHostsConfigMapRef: {name: git-known-hosts, key: known_hosts}
  target: {claimName: notes-data, subPath: files, mountPath: /data/notes}
  sync: {direction: pull, interval: 2s}
  commit: {maxPerHour: 10}
MANIFEST
}

fresh_cluster

step "installing the release $FROM_VERSION, which has the group $OLD_GROUP"
"$HELM" install treebind "$(published_chart "$FROM_VERSION")" --version "$FROM_VERSION" \
  --namespace "$NAMESPACE" --create-namespace --wait --timeout 240s
"$KUBECTL" get crd "$OLD" >/dev/null || fail "the release $FROM_VERSION has no CRD $OLD"

run "$QUICKSTART" make-the-key
run "$QUICKSTART" start-the-git-server
run "$QUICKSTART" read-the-host-key
run "$QUICKSTART" make-the-repository
run "$QUICKSTART" give-the-namespace-the-key

step "the Treebind of the quickstart, as it was for the release $FROM_VERSION, and one with what the new API refuses"
old_manifest="$(block "$QUICKSTART" apply-the-manifest | sed "s/$NEW_GROUP/$OLD_GROUP/g")"
[ -n "$old_manifest" ] || fail "$QUICKSTART has no block apply-the-manifest"
(cd "$work" && bash -euo pipefail -c "$old_manifest")
notes | "$KUBECTL" apply -f -
run "$QUICKSTART" wait-until-ready the-file-of-the-repository
write before
wait_for 90 "the file of the application on the branch" on_the_branch before.txt
wait_for 180 "the Treebind quickstart at the tip" at_the_tip "$OLD" quickstart
wait_for 180 "the Treebind notes at the tip" at_the_tip "$OLD" notes
claims="$(claim_uids)"
old_pod="$(pod_uid quickstart-sync-0)"

run "$PAGE" take-them-from-the-cluster
[ "$(grep -c . "$work/treebinds.json")" = 2 ] || fail "treebinds.json does not have the two Treebinds: $(cat "$work/treebinds.json")"

run "$PAGE" upgrade
check_images
"$KUBECTL" get crd "$OLD" "$NEW" >/dev/null || fail "the cluster does not have both definitions after the upgrade"

"$HELM" get notes treebind --namespace "$NAMESPACE" >"$scratch/notes"
grep -q "$PAGE" "$scratch/notes" || fail "the notes of the chart do not name $PAGE"

step "the old sync pods go on after the upgrade"
write between
wait_for 90 "what the application wrote after the upgrade on the branch" on_the_branch between.txt
[ "$(pod_uid quickstart-sync-0)" = "$old_pod" ] || fail "the upgrade replaced the sync pod of the old Treebind"
ok "the sync pod of before the upgrade synced a file"

step "the API server names what it refuses"
try_them="$(block "$PAGE" try-them)"
[ -n "$try_them" ] || fail "$PAGE has no block try-them"
for expected in mountPath 'interval must be at least 5s' 'commit is only for a bidirectional Treebind'; do
  if (cd "$work" && bash -euo pipefail -c "$try_them") >"$scratch/refused" 2>&1; then
    fail "the API server took a Treebind with what the page says it refuses ($expected)"
  fi
  grep -qF "$expected" "$scratch/refused" || fail "the API server does not name $expected: $(cat "$scratch/refused")"
  # One thing after the other, as a reader takes them out.
  case "$expected" in
    mountPath) change='del(.spec.target.mountPath)' ;;
    interval*) change='if .spec.sync.interval == "2s" then .spec.sync.interval = "5s" else . end' ;;
    commit*) change='if .spec.sync.direction == "pull" then del(.spec.commit) else . end' ;;
  esac
  jq -c "$change" "$work/treebinds.json" >"$scratch/changed"
  cp "$scratch/changed" "$work/treebinds.json"
done
ok "it names the mountPath, the interval and the commit block"
run "$PAGE" try-them

run "$PAGE" delete-the-old-ones
wait_for 120 "the old sync pods to be gone" bash -c "! '$KUBECTL' -n demo get pod quickstart-sync-0 && ! '$KUBECTL' -n demo get pod notes-sync-0"
has_the_files app /data README.md before.txt between.txt
[ "$(claim_uids)" = "$claims" ] || fail "the claims are not the ones of before"
write meanwhile
before_the_new="$(tip)"

run "$PAGE" create-the-new-ones
"$KUBECTL" -n demo wait "$NEW/quickstart" --for=condition=Synced --timeout=3m
wait_for 90 "what the application wrote while no agent ran on the branch" on_the_branch meanwhile.txt
[ "$(git_server "rev-list --count $before_the_new..main")" = 1 ] || fail "the move made another commit than the one of meanwhile.txt"
"$KUBECTL" -n demo logs quickstart-sync-0 >"$scratch/agent.log"
grep -q 'check=Checkout outcome=Passed.*reopened the checkout' "$scratch/agent.log" || fail "the agent did not reopen the checkout"
ok "the new sync pod reopened the checkout and committed what was written meanwhile"

step "the checkout of the Treebind that had a mountPath"
wait_for 120 "the Treebind notes to say GitDirUnsafe" bash -c "'$KUBECTL' -n demo get '$NEW' notes -o json | jq -e '[.status.conditions[] | select(.reason == \"GitDirUnsafe\")] | length > 0'"
run "$PAGE" write-the-new-path
"$KUBECTL" -n demo wait "$NEW/notes" --for=condition=Synced --timeout=5m
wait_for 120 "the Treebind notes at the tip" at_the_tip "$NEW" notes
has_the_files notes-sync-0 /work/files README.md before.txt between.txt meanwhile.txt
ok "it is reopened with its files, and has what was pushed since"

run "$PAGE" remove-the-old-definition
"$KUBECTL" -n demo get treebinds quickstart notes || fail "kubectl does not find the Treebinds by their short name"

step "both directions after the move"
write after
wait_for 90 "the file of the application on the branch" on_the_branch after.txt
run "$QUICKSTART" push-from-git
run_until "$CHANGE_BOUND" "$QUICKSTART" see-the-file-in-the-pod the-file-from-git
[ "$(claim_uids)" = "$claims" ] || fail "the claims are not the ones of before"

step "checking that every block of the page was run"
check_coverage "$PAGE"

step "passed: from $FROM_VERSION, the last release of the group $OLD_GROUP"

# Recipe: an application that you already run

Your application has its files on a claim, and you want them in Git. It takes four steps. No file is moved or copied, and the application restarts once at most.

A small application that keeps notes stands in for yours here: put your names in the place of `demo`, `notes` and `*.md`. To try the page as it is, start
where the [quickstart](../quickstart.md) has made its Git server: the operator installed, the server of its step 2 running, and the namespace `demo` with the
Secret `git-deploy-key` and the ConfigMap `git-known-hosts` of its step 4. Then start the application, which you leave out with one of your own:

<!-- tested: start-the-application -->
```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: notes, namespace: demo}
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests: {storage: 100Mi}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: notes, namespace: demo}
spec:
  strategy: {type: Recreate}
  selector:
    matchLabels: {app: notes}
  template:
    metadata:
      labels: {app: notes}
    spec:
      containers:
      - name: notes
        image: busybox:1.38
        command:
        - sh
        - -c
        - |
          cd /notes
          [ -e monday.md ] || { echo "water the plants" > monday.md; echo "call the bank" > tuesday.md; echo "not for Git" > search.cache; }
          trap "exit 0" TERM; sleep infinity & wait
        volumeMounts:
        - {name: data, mountPath: /notes}
      volumes:
      - name: data
        persistentVolumeClaim: {claimName: notes}
EOF
kubectl -n demo rollout status deployment/notes --timeout=3m
```

## 1. Look at the application

This shows what the Treebind has to know:

<!-- tested: look-at-the-application -->
```sh
kubectl -n demo get deployment notes -o jsonpath='claims: {.spec.template.spec.volumes[*].persistentVolumeClaim.claimName}
mounts: {.spec.template.spec.containers[*].volumeMounts}
labels: {.spec.template.metadata.labels}
fsGroup: {.spec.template.spec.securityContext.fsGroup}
'
```

<!-- output: the-application -->
```
claims: notes
mounts: [{"mountPath":"/notes","name":"data"}]
labels: {"app":"notes"}
fsGroup:
```

Then see that Treebind has something to sync. Change something in the application, as its users do, and list the files that changed in the last minutes:

<!-- tested: see-that-files-change -->
```sh
kubectl -n demo exec deploy/notes -- find /notes -type f -mmin -5
```

When nothing is listed, the application keeps what you changed in a database, and [Treebind does not help](../when-to-use.md#where-treebind-fits).

## 2. Make an empty repository, and a credential for it

On GitHub, make a private repository without a README, and a fine-grained token for that one repository with *Contents: Read and write*
([where to click, and what to take on other hosts](../credentials.md)). Put the token in a Secret:

<!-- not tested: needs an account on a Git host -->
```sh
read -rs TOKEN    # paste the token, then Enter
printf '%s' "$TOKEN" | kubectl -n demo create secret generic git-token --from-file=token=/dev/stdin
```

On this page the server of the quickstart is the Git host, and its key is there already:

<!-- tested: make-the-repository -->
```sh
kubectl -n git-server exec deploy/git-server -- su git -c 'git init -q --bare /srv/git/notes.git'
```

## 3. Let both write to the claim

The agent is not root. It needs a group that may write to the files, which is what `fsGroup` gives to both pods.

- **Step 1 printed a number for `fsGroup`**: there is nothing to do here. Give that number in step 4.
- **It printed none**: set it to 65532, the group of the agent. The pod is replaced once, and Kubernetes gives the files that are there to the group:

<!-- tested: share-the-claim -->
```sh
kubectl -n demo patch deployment notes --type merge \
  -p '{"spec":{"template":{"spec":{"securityContext":{"fsGroup":65532,"fsGroupChangePolicy":"OnRootMismatch"}}}}}'
kubectl -n demo rollout status deployment/notes --timeout=3m
```

When Helm, Flux or Argo CD applies the Deployment, make the change there. A volume that takes no `fsGroup`, such as NFS, needs
[the owner and the mode set by hand](../pod-security.md#what-the-volume-needs).

## 4. Name the files, and apply the Treebind

<!-- tested: apply-the-treebind -->
```sh
kubectl apply -f - <<'EOF'
apiVersion: treebind.example.org/v1alpha1
kind: Treebind
metadata: {name: notes, namespace: demo}
spec:
  repository:
    url: ssh://git@git-server.git-server.svc.cluster.local/srv/git/notes.git
    auth:
      sshKeySecretRef: {name: git-deploy-key, key: id_ed25519}
      knownHostsConfigMapRef: {name: git-known-hosts, key: known_hosts}
  target:
    claimName: notes
  paths:
    include: ["*.md"]
  sync:
    direction: bidirectional
  agent:
    fsGroup: 65532
  placement:
    appSelector:
      matchLabels: {app: notes}
EOF
kubectl -n demo wait treebind/notes --for=condition=Synced --timeout=5m
```

- **`repository`**, with the token of step 2, is `url: https://github.com/<owner>/<repository>.git` and `auth: {tokenSecretRef: {name: git-token, key: token}}`.
- **`target`** has the claim. When step 1 showed a `subPath` in the mount, or the files are in a directory below it, give that directory of the claim as
  `subPath`.
- **`paths.include`** names the files that belong in Git. Without it every file of the directory is committed. Look for passwords in the files that you name,
  because what was pushed once stays in the history.
- **`placement`** puts the sync pod on the node of the application, by its labels. A `ReadWriteOnce` claim needs that when there are several nodes.

The files that the application had are in the repository now, and the one that `include` does not name is not:

<!-- tested: see-the-files -->
```sh
kubectl -n git-server exec deploy/git-server -- su git -c 'git -C /srv/git/notes.git ls-tree -r --name-only main'
```

<!-- output: the-files -->
```
monday.md
tuesday.md
```

## Change a file in Git

<!-- tested: push-a-change -->
```sh
kubectl -n git-server exec -i deploy/git-server -- su git -c sh <<'EOF'
git clone -q /srv/git/notes.git ~/notes && cd ~/notes
echo "water the plants, not the cactus" > monday.md
git commit -q -am "Spare the cactus"
git push -q
EOF
```

It is in the application within the interval, 30 seconds by default. Run this again if it is not there yet:

<!-- tested: read-the-file -->
```sh
kubectl -n demo exec deploy/notes -- cat /notes/monday.md
```

<!-- output: the-change -->
```
water the plants, not the cactus
```

## What to know before you use it

- **An application has to notice a file that changed.** Many read theirs at the start only. Treebind can [make a call to it](../reload-hook.md) after a pull,
  and does not restart it.
- **When both change one file, one whole version wins** and the other is kept. The default is the one from Git; `conflictPolicy: followLocal` lets the
  application win ([conflicts](../conflicts.md)).
- **A directory that the application makes later is often its own alone.** What it writes there still reaches Git, but a change from Git to a file in it
  waits, and `Synced` says so, until the group may write to the directory: `chmod g+w`, or a umask of 0002 for the application.
- **A repository that has files already** is taken only when the claim has exactly the same files, or none. Otherwise the agent changes nothing on either side, and
  `Synced` says `DirectoryNotEmpty`, until you say [that both are to be kept](../checkout.md#files-on-both-sides).
- **To stop, delete the Treebind.** The files stay where they are, on the claim and in the repository ([deleting a Treebind](../deleting-a-treebind.md)).
- **To hear of a sync that stopped**, turn on [the alerts](../metrics-and-events.md#alerts).

## Clean up

<!-- tested: clean-up -->
```sh
kubectl -n demo delete treebind/notes deployment/notes pvc/notes
kubectl -n git-server exec deploy/git-server -- su git -c 'rm -rf /srv/git/notes.git ~/notes'
```

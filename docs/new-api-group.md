# Move to the API group treebind.github.io

`v0.1.0-beta.6` changes the API group of a Treebind from the placeholder `treebind.example.org` to `treebind.github.io`
([ADR 0118](adr/0118-the-api-group-is-treebind-github-io.md)). To Kubernetes that is another kind of object, so you create each of your Treebinds once more. **Your files, your
claims and your repository stay as they are**, and the sync goes on from the commit where it stopped. No other change of the group is planned.

You need this page once, when you upgrade from `v0.1.0-beta.5` or an earlier release. It takes a few minutes, and
the sync stands still only between step 4 and step 5. What your application writes in that time is committed afterwards.

## 1. Get your manifests ready

Change the group in the manifests that you keep, and do not apply them yet. This also finds the label
`treebind.example.org/treebind`, which the pods of an application have when they use [the sidecar](sidecar.md):

<!-- not tested: the directory is yours -->
```sh
grep -rl 'treebind\.example\.org' <directory> | xargs sed -i.bak 's/treebind\.example\.org/treebind.github.io/g'
```

If you have no manifests, take them from the cluster. This leaves out labels and annotations of your own:

<!-- tested: take-them-from-the-cluster -->
```sh
kubectl get treebinds.treebind.example.org -A -o jsonpath='{range .items[*]}{"{\"apiVersion\":\"treebind.github.io/v1beta1\",\"kind\":\"Treebind\",\"metadata\":{\"name\":\""}{.metadata.name}{"\",\"namespace\":\""}{.metadata.namespace}{"\"},\"spec\":"}{.spec}{"}\n"}{end}' > treebinds.json
```

The new API refuses four things that the old one took:

| In your manifest | What to do |
| :-- | :-- |
| `spec.target.mountPath` | Take it out. The agent has the claim at `/work` now. When yours was another path, there is [one more command](#when-you-had-set-mountpath) |
| `spec.sync.interval` below `5s` | Write `5s` or more |
| `spec.commit` with `direction: pull` | Take it out. It never did anything there |
| `spec.agent.resources.claims` | Take it out. It never did anything |

## 2. Upgrade

Your Treebinds go on syncing with the sync pods that they have. Their status stands still from here on.

<!-- tested: upgrade -->
```sh
helm upgrade treebind oci://ghcr.io/treebind/charts/treebind --version 0.1.0-beta.7 \
  --namespace treebind-system --reset-then-reuse-values --wait
```

With `install.yaml`, apply the one of the new release. If you had set `crd.keep: false`, this step deletes the old Treebinds
itself, so have step 1 done.

## 3. Try the manifests

The API server says what it would refuse, and changes nothing:

<!-- tested: try-them -->
```sh
kubectl apply --dry-run=server -f treebinds.json
```

## 4. Delete the old Treebinds

Their sync pods stop. Your files stay, and so does the checkout on the claim, with what was not pushed yet. As long as the cluster has both groups, `kubectl` needs
the full name:

<!-- tested: delete-the-old-ones -->
```sh
kubectl delete treebinds.treebind.example.org -A --all
```

## 5. Create the new ones

<!-- tested: create-the-new-ones -->
```sh
kubectl apply -f treebinds.json
kubectl get treebinds.treebind.github.io -A
```

Each one opens the checkout that is on its claim. `Synced` is `True` after its first pull, a few seconds after the sync pod has started.

**With the sidecar**, apply your application as well, with the new label. Its pods are replaced, and the new ones have the
new agent. Until then the old agent in them goes on, and `Ready` says `NoAgentPod`.

## 6. Remove the old definition

When every Treebind says `Synced`, delete what is left of the old group:

<!-- tested: remove-the-old-definition -->
```sh
kubectl delete crd treebinds.treebind.example.org
kubectl api-resources --api-group treebind.github.io
```

The second command lets `kubectl` read again which groups there are. Without it, `kubectl get treebinds` can go on asking for the old group for some hours,
and says that the server could not find the requested resource.

## When you had set mountPath

The checkout remembers the path at which the claim was mounted, and the agent opens it only at that path. So a Treebind that had
another `mountPath` than `/work` says `GitDirUnsafe` after step 5. Write the new path into the checkout, here for the
Treebind `notes` in the namespace `demo` with the `subPath` `files`:

<!-- tested: write-the-new-path -->
```sh
kubectl -n demo exec notes-sync-0 -- git config --file /work/.treebind/git/config core.worktree /work/files
```

Without a `subPath` the path is `/work`. The agent tries again by itself, and nothing else on the claim changes.

<div align="center">

# Treebind

**Keep a Git repository and a Kubernetes volume in sync, in both directions.**

Declare a `Treebind`. It pulls changes from Git, commits what your application writes, and pushes it back.

Beta, for Kubernetes 1.35 or later: read [status and limitations](#status-and-limitations) first.

[![CI](https://github.com/treebind/treebind/actions/workflows/ci.yml/badge.svg)](https://github.com/treebind/treebind/actions/workflows/ci.yml)
[![CodeQL](https://github.com/treebind/treebind/actions/workflows/codeql.yml/badge.svg)](https://github.com/treebind/treebind/actions/workflows/codeql.yml)
[![Release](https://img.shields.io/github/v/release/treebind/treebind?include_prereleases&label=release)](https://github.com/treebind/treebind/releases)
[![License](https://img.shields.io/github/license/treebind/treebind)](LICENSE)
[![Artifact Hub](https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/treebind)](https://artifacthub.io/packages/helm/treebind/treebind)

[Quickstart](docs/quickstart.md) · [Docs site](https://treebind.github.io/treebind/) · [Examples](#examples) · [Documentation](#documentation) · [Discussions](https://github.com/treebind/treebind/discussions)

⭐ **If Treebind is useful to you, [star it on GitHub](https://github.com/treebind/treebind).** It helps other people find it.

</div>

<p align="center">
  <img src="docs/images/demo.gif" alt="Treebind demo: a file written in a pod becomes a commit in Git, and a commit pushed to Git appears in the pod" width="860">
</p>
<p align="center">
  <sub>Recorded on a local kind cluster with an earlier release, <code>interval: 2s</code> and <code>settleTime: 1s</code>. The defaults are 30s and 5s, and the shortest interval is 5s. Re-record it with <code>hack/demo.sh</code>.</sub>
</p>

## Why Treebind

Many applications keep their state as plain files: automations, workflow definitions, site content, settings. People change them in the application, so the changes have no history, no review and no rollback. GitOps tools deploy your manifests, but they do not follow the files an application writes while it runs.

Treebind puts such a directory under Git, **in both directions**:

- A user saves an automation in the application, and Treebind commits and pushes it.
- Someone merges a change in Git, and Treebind writes it into the application's directory. If the application does not notice new files by itself, Treebind can [tell it to reload](docs/reload-hook.md).

**An application fits when saving in it changes a file**, as Home Assistant and Node-RED do. For one that saves to a database there is [the bridge](docs/bridge.md), which turns what is in there into files: the workflows of n8n in both directions, and the alert rules of Grafana one way, to Git. For another application with an API, [write a driver](docs/writing-a-driver.md). [Is it right for me?](docs/when-to-use.md)

## How it works

<p align="center">
  <img src="docs/images/how-it-works.svg" alt="How Treebind works: a Git repository and your application share a PVC through a sync agent. The agent pulls changes into the volume, and commits and pushes the application's edits. The operator creates the sync pod and writes Ready, Synced and Conflict on the Treebind resource." width="860">
</p>

For each `Treebind` the operator runs one small pod, the *sync pod*, which mounts the claim that your application uses. Your application gets no extra container.

| When... | Treebind... |
| :-- | :-- |
| the application writes a file | waits until the file has been quiet for `settleTime` (5s by default), commits it as `treebind-bot` or the author that you name, and pushes it, never with force |
| someone pushes to the branch | pulls at every `interval` (30s by default) and writes the change into the directory, never over an edit that is not committed yet |
| both sides changed the same file | applies your `conflictPolicy`: `followRemote`, the default (Git wins, and the application's version is kept on the volume), or `followLocal` (the application wins, and Git's version stays in the history). [Getting back the version that lost](docs/conflicts.md#getting-back-a-version-that-lost) takes one command |
| it cannot decide safely | stops, says why in `kubectl describe` (`Synced`, `Conflict`), and waits for you |

## Features

- **Two-way, or pull-only.** `bidirectional` commits and pushes the application's edits. `pull` is a read-only mirror of the repository.
- **Safe by default.** It never force-pushes the branch that it follows and never writes over an uncommitted local edit. It refuses an update that would remove more than 100 files at once ([deletion guard](docs/deletion-guard.md)), it never commits files named like secrets, such as `.env` and private keys, and it leaves out of its commits a file that holds what looks like a new token or private key ([secret scan](docs/local-changes.md#it-leaves-out-a-file-that-holds-a-new-secret)). It refuses storage that cannot hold a checkout, such as an object store mounted as a file system ([storage that is refused](docs/storage-support.md#storage-that-is-refused)).
- **Breaks echo loops.** `commit.maxPerHour` (60 by default) stops an application and a repository that answer each other from committing for ever ([echo loops](docs/echo-loops.md)).
- **Syncs exactly what you mean.** `repository.path` syncs one directory of a monorepo, and `paths.include` / `paths.exclude` take `.gitignore` patterns.
- **Observable.** `kubectl get treebind` shows `Ready`, `Synced` and `Conflict`, and says in a line what is wrong. What changes is also an event and a Prometheus metric, and the chart brings [alerts and a dashboard](docs/metrics-and-events.md).
- **Tested on your storage.** The [conformance suite](docs/conformance.md) runs the sync guarantees against a storage class in your cluster, and the [storage matrix](docs/storage-support.md) lists what passed.
- **Locked down.** Pods run under the `restricted` Pod Security level. The operator never reads a Secret and can be limited to the namespaces you name ([RBAC](docs/rbac.md)). The chart and the images, for amd64 and arm64, are signed.

## See it work

A Treebind is one small manifest. This one keeps a claim the same as a public repository, and has every field that you must give:

```yaml
apiVersion: treebind.github.io/v1alpha1
kind: Treebind
metadata: {name: site, namespace: web}
spec:
  repository:
    url: https://github.com/acme/site.git   # change: the address of your repository
  target:
    claimName: site-content                 # change: an existing PersistentVolumeClaim
  sync:
    direction: pull
```

To bring the application's edits back to Git, it syncs in both directions and needs a credential that may push:

```yaml
apiVersion: treebind.github.io/v1alpha1
kind: Treebind
metadata: {name: automations, namespace: home}
spec:
  repository:
    url: https://github.com/acme/automations.git        # change: the address of your repository
    auth:
      tokenSecretRef: {name: git-token, key: token}     # change: your Secret with a token that may push
  target:
    claimName: app-data                                 # change: an existing PersistentVolumeClaim
    subPath: config                                     # change: the directory of the claim that is synced
  paths:
    include: [automations.yaml, scripts.yaml]           # change: the files that belong in Git, and nothing else is committed
  sync:
    direction: bidirectional
    conflictPolicy: followLocal                         # the application wins when both sides changed a file
  agent:
    fsGroup: 65532                                      # change: the fsGroup of your application's pod, so that both can write
```

**Without `paths.include` every file of the directory is committed**, except a few that are [left out for safety](docs/local-changes.md#what-it-does). A deploy key over ssh and a GitHub App work as well as a token: [which one to take](docs/credentials.md).

- **Try it:** the [quickstart](docs/quickstart.md) runs the whole loop on a local kind cluster, with a Git server inside the cluster, in about ten minutes. CI runs every command on that page.
- **Use it:** [add it to an application that you already run](docs/recipes/existing-application.md), whose files are on a claim, in four steps.

## Install

You need Kubernetes 1.35 or later and [Helm](https://helm.sh).

```sh
helm install treebind oci://ghcr.io/treebind/charts/treebind --version 0.1.0-beta.5 \
  --namespace treebind-system --create-namespace --wait
```

To upgrade, read the [notes of the releases](https://github.com/treebind/treebind/releases) between yours and the new one, and give the new version. The flag keeps the values that you set, and takes every other from the new chart:

```sh
helm upgrade treebind oci://ghcr.io/treebind/charts/treebind --version <version> \
  --namespace treebind-system --reset-then-reuse-values --wait
```

[Removing it](docs/deleting-a-treebind.md#removing-treebind-from-a-cluster) leaves your files and your repository as they are. Each release also publishes an `install.yaml` for `kubectl apply`, and signs the chart and the images ([how to verify a release](docs/releasing.md#verify-a-release)). The [chart README](charts/treebind/README.md) lists what it installs and its values.

## Examples

Each example is a complete, tested walk-through that starts where the quickstart ends.

| Use case | What it shows |
| :-- | :-- |
| [Dashboards edited in the application](docs/examples/dashboards-edited-in-the-application.md) | Both directions, the author and message of the commits, and a dashboard changed in the application and in Git at the same time |
| [A static site that Git deploys and nginx serves](docs/examples/a-static-site-served-by-nginx.md) | `direction: pull`, a read-only mount, and a push that is live within the interval |
| [One directory of a monorepo](docs/examples/one-directory-of-a-monorepo.md) | `repository.path`, commits that change only that directory, and `paths.exclude` |

Each recipe sets up an application that you may run, and is tested the same way.

| Recipe | What it shows |
| :-- | :-- |
| [An application that you already run](docs/recipes/existing-application.md) | From a claim with files to a repository that has them, in four steps |
| [Prometheus rules from Git](docs/recipes/prometheus-rules.md) | [The call after a pull](docs/reload-hook.md): a pushed rule is live with no restart, and a broken one is reported while the old rules run on |
| [Node-RED flows](docs/recipes/node-red.md) | Both directions: a deploy in the editor is a commit, a push changes the running flow, and the credentials stay on the volume |
| [n8n workflows](docs/recipes/n8n.md) | An application that keeps its data in a database, with [the bridge](docs/bridge.md), a container beside it that turns workflows into files: a workflow that is published is a commit, and a push is live with no restart |
| [Alert rules of Grafana](docs/recipes/grafana.md) | One way, from the user interface of one Grafana to others: a rule that is made, changed or removed is a commit, and the others have it with no restart |
| [Home Assistant automations](docs/recipes/home-assistant.md) | The files that the application made fill an empty repository, an automation made in the UI is a commit, and a push is live with no restart |
| [The files of two clusters](docs/recipes/two-clusters.md) | A Treebind in each cluster and one branch: a file that is written in one is in the other, and both agree after a conflict |

## Status and limitations

Treebind is beta, and its releases are pre-releases. Keep your own backups of what is on a claim, and read this before you use it with anything that matters.

- **The API will change once more.** It is `v1alpha1`, and the group `treebind.github.io` is a placeholder ([#15](https://github.com/treebind/treebind/issues/15)). When the group changes you will create every Treebind again; the claims keep their data. Until then a release upgrades in place and keeps your Treebinds ([API versioning](docs/api-versioning.md)).
- **Tested mostly on kind.** Every change of the code runs on kind clusters of one and of three nodes, and against NFS. Four setups are listed as [supported storage](docs/storage-support.md): `local-path` and NFS on kind, EBS and EFS on Amazon EKS. Of the [Git hosts](docs/git-hosts.md), only GitHub was tried, over ssh, with a token and with a GitHub App.
- **A `ReadWriteOnce` claim on several nodes needs one more field**, [`spec.placement.appSelector`](docs/storage-support.md#access-modes-and-where-the-sync-pod-runs), so that the sync pod runs on the node of your application.
- **The [sidecar](docs/sidecar.md) is opt-in, and new.** It puts the agent into the pods of the application, for a claim of `ReadWriteOncePod` or for a Job, and has not been tried on a cloud.
- **One sync pod, and a lost node needs a person.** A drain moves the sync pod, but Kubernetes does not replace the pod of a node that is gone until someone confirms it ([a drained or lost node](docs/node-loss-and-drain.md)).
- **A push arrives within the interval**, 30 seconds by default, or within seconds with [the webhook](docs/webhook.md), which has not been tried with a real Git host.
- **`spec.agent.resources.claims` is accepted and ignored**, and the condition `SpecSupported` says so.

## Documentation

The same pages are a [site with a menu and search](https://treebind.github.io/treebind/). It follows the `main` branch, so it can describe what is not released yet.

| Topic | Page |
| :-- | :-- |
| Get started | [Quickstart](docs/quickstart.md) · [Add it to an application that you already run](docs/recipes/existing-application.md) · [Credentials](docs/credentials.md) · [Reaching a Git host: your own authority, a proxy, port 443](docs/restricted-networks.md) · [Examples](#examples) |
| Writing a Treebind | [API reference](docs/api-reference.md): every field, with its type, default and validation · [API versioning and deprecation](docs/api-versioning.md): what may change, and how you are told |
| How the sync behaves | [Pulling](docs/pull.md) · [Pulling at once: the webhook of the Git host](docs/webhook.md) · [Local changes and commits](docs/local-changes.md) · [The agent in your pods](docs/sidecar.md) · [Pull requests](docs/pull-requests.md) · [Conflicts](docs/conflicts.md) · [Deletion guard](docs/deletion-guard.md) · [Echo loops](docs/echo-loops.md) |
| Applications with a database | [The bridge](docs/bridge.md) · [Write a driver for an application](docs/writing-a-driver.md) |
| When something is wrong | [Recovering from a conflict or a rejected push](docs/recovering-from-a-conflict-or-a-rejected-push.md) · [Reading the agent's status](docs/agent-status.md) · [Pausing the sync to work on the volume](docs/suspend.md) · [A drained or lost node](docs/node-loss-and-drain.md) · [Host keys and their rotation](docs/host-keys.md) · [Network policies and service meshes](docs/network-policies.md) |
| Running it | [Operator replicas](docs/operator-replicas.md) · [RBAC](docs/rbac.md) · [Pod Security and file ownership](docs/pod-security.md) · [Metrics and events](docs/metrics-and-events.md) · [Deleting a Treebind](docs/deleting-a-treebind.md) · [Kubernetes versions](docs/kubernetes-support.md) · [Storage support](docs/storage-support.md) · [Git hosts](docs/git-hosts.md) · [Footprint](docs/footprint.md) · [Threat model](docs/threat-model.md) · [Trying it on EKS, AKS or GKE](docs/cloud-smoke-test.md) |
| Design decisions | [Architecture decision records](docs/adr/README.md) |

## Contributing

Contributions are welcome, and you do not need to know Kubernetes internals to start. Issues labelled [`good first issue`](https://github.com/treebind/treebind/labels/good%20first%20issue) are self-contained, with named files and an acceptance test. A maintainer gives a first response within three working days.

- Start with [CONTRIBUTING.md](CONTRIBUTING.md). Commits are signed off (`git commit -s`), and [docs/development.md](docs/development.md) gets you a working setup.
- Ask questions and share ideas in [Discussions](https://github.com/treebind/treebind/discussions).
- **Storage reports wanted.** The [storage support matrix](docs/storage-support.md) fills in from what people report: [run the conformance suite on your cluster](docs/conformance.md#on-your-own-cluster). The maintainers have run it on EKS once, and not on AKS or GKE: [the cloud guides](docs/cloud-smoke-test.md) say what to try and how to report it.
- **Reports of other Git hosts wanted.** [One command](docs/git-hosts.md#run-it-on-your-host) runs a sync against a repository for tests on your GitLab, Gitea or other host, and prints a row for the table.
- Decisions are made as described in [GOVERNANCE.md](GOVERNANCE.md). Report security problems privately, as [SECURITY.md](SECURITY.md) describes.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

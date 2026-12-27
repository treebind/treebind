# Sync an application that keeps its data in a database

Treebind syncs files. Some applications keep what people make in them in a database: the workflows of n8n, the alert rules of Grafana. The
**bridge** is a small program that runs beside such an application. It writes each object to a file of the synced directory, and brings a file
that came from Git into the application. The Treebind does the rest, as for any other directory.

This page says what the bridge does, what its settings are, and what a driver for an application has to do. [The recipe for n8n](recipes/n8n.md) sets
all of it up. [The alert rules of Grafana](#the-alert-rules-of-grafana) go one way only, from Grafana to Git, and have [a recipe](recipes/grafana.md) too.

> **New in `v0.1.0-beta.3`.** The bridge has an image of its own, `ghcr.io/treebind/treebind-bridge`.

## What it does

The bridge compares three things: the object in the application, its file, and a list of what both had when they were last the same.

| What happened | What the bridge does |
| :-- | :-- |
| Somebody made or changed an object in the application | It writes the file, and the agent commits it |
| A pull brought a new or a changed file | It puts the object into the application |
| An object was removed in the application | It removes the file |
| A file was removed in Git | It keeps the object and reports it. With `removeObjects: true` it removes the object |
| Both sides changed the same object | It changes neither and reports a conflict, unless `onConflict` names a side that wins |
| Everything is gone on one side, or more than `maxRemovals` | It removes nothing on the other side, and reports it |

It writes a file for each object, `<id>.json`, always in the same form, so that a commit shows only what somebody changed. Files with
another name are left alone.

It never reads the repository and has no credential for the Git host.

## How it runs

The bridge is a container of its own in the pod of the application. It needs these:

- **A Treebind with `sync.direction: bidirectional`.** The bridge writes files, and with `pull` each one that it wrote would hold back the next update of it.
- **The claim of the Treebind.** Mount the directory above the synced one, and not the whole claim, whose `.treebind` belongs to the agent. The bridge and the
  agent both write there, so give their pods a group in common ([what the volume needs](pod-security.md#what-the-volume-needs)).
- **The settings,** as a ConfigMap, with the driver when it is one of your own, and **a token** of your choice in a Secret.
- **A Service** for its port, and `spec.hooks.postPull` of the Treebind that calls it, with the same token.

When the driver needs a command of the application, the container has the image of the application, and an init container copies the bridge
there:

```yaml
initContainers:
- name: install-the-bridge
  image: ghcr.io/treebind/treebind-bridge:<version>
  args: [install, /bridge]
  volumeMounts:
  - {name: program, mountPath: /bridge}
containers:
- name: bridge
  image: <the image of the application>
  command: [/bridge/treebind-bridge, run]
  ports:
  - {name: bridge, containerPort: 8377}
  livenessProbe:
    httpGet: {path: /healthz, port: bridge}
  volumeMounts:
  - {name: program, mountPath: /bridge}
  - {name: settings, mountPath: /etc/bridge}
  - {name: token, mountPath: /etc/bridge-token}
  - {name: claim, mountPath: /data, subPath: my-app}
volumes:
- {name: program, emptyDir: {}}
- {name: settings, configMap: {name: my-app-bridge}}
- {name: token, secret: {secretName: my-app-bridge}}
- {name: claim, persistentVolumeClaim: {claimName: my-app}}
```

The Treebind of this example has `spec.target.subPath: my-app/objects`, and this hook:

```yaml
hooks:
  postPull:
    service: {name: my-app-bridge, port: 8377}
    path: /sync
    timeout: 50s
    auth:
      bearerTokenSecretRef: {name: my-app-bridge, key: token}
```

One bridge works on a directory. Give the Deployment `strategy: {type: Recreate}`, so that the old pod is gone before the new one starts. The bridge ends
after the pass that is under way, so give the pod a `terminationGracePeriodSeconds` that an import fits into.

## The settings

The file is `/etc/bridge/bridge.yaml`. The bridge reads it when it starts, so restart the pod after a change.

For an application that the bridge knows, one line is enough. So far those are [n8n](recipes/n8n.md) and
[`grafana`](#the-alert-rules-of-grafana):

```yaml
app: n8n
```

For any other it has to say what the bridge cannot know, which is the driver and what an object is:

```yaml
driver: [node, /etc/bridge/driver.mjs]
object:
  id: id
  keep: [name, nodes, settings]
```

Everything else has a value when you leave it out. It is the careful one where it decides about your data: nothing is written over, and nothing is removed in
the application. A field that is not known is an error.

| Field | Left out | What it is |
| :-- | :-- | :-- |
| `app` | | An application that the bridge knows, `n8n` or `grafana`. It stands for `object`, and for the driver that comes with the program |
| `driver` | | [The command](#write-a-driver) that reads and writes the application. With `app` it takes the place of the one that comes along |
| `object.id` | | The field of an object that has its ID |
| `object.keep` | | The fields that go into the file, besides the ID. Name what people make, and leave out times, counters and names of people. What is left out stays as it is in the application |
| `onConflict` | `report` | `report`, `git` or `app`. `report` changes neither side. With one of the others that side wins, and the change of the other one is written over |
| `removeObjects` | `false` | Whether an object is removed in the application when its file was removed in Git |
| `maxRemovals` | `10` | How many objects one pass may remove on a side. When there are more, none is removed |
| `every` | `30s` | How long the bridge waits before it looks by itself, `5s` or more. After a pull the agent asks at once |
| `volume` | `/data` | Where the claim is mounted. The next two are directories in it |
| `files` | `objects` | The directory that the Treebind syncs |
| `state` | `bridge` | A directory of the bridge's own, outside the synced one. The bridge makes it |
| `port` | `8377` | The port of [the endpoint](#see-how-it-is-doing) |
| `tokenFile` | `/etc/bridge-token/token` | The file with the token. It is read at each request, so a Secret can be changed without a restart |

## The alert rules of Grafana

Git Sync of Grafana has the dashboards and folders, and no alert rules. The bridge writes the rules to the file `alert-rules.json`, which has the form that
Grafana provisions itself from. So people change a rule in one Grafana, Git has its history, and another Grafana can read it.
[The recipe](recipes/grafana.md) sets up both.

> **New in `v0.1.0-beta.4`.** An earlier release does not know `app: grafana`.

```yaml
app: grafana
files: alerting
```

The bridge runs in a pod of its own and needs no other image and no script. Its container has two things more than
[the one above](#how-it-runs):

- the variable `GRAFANA_URL`, such as `http://grafana.monitoring:3000`,
- the token of a service account with the role **Viewer**, in the file `/etc/grafana-token/token`. `GRAFANA_TOKEN_FILE` names another file.

**A rule is changed in Grafana, and only there.** When somebody changes one in the file, or in Git, the next pass writes over it. The bridge writes
nothing to Grafana, so `removeObjects: true` and `onConflict: git` are errors.

**A rule that you remove is named in the file.** The Grafana that reads the file would keep it otherwise. It stays under `deleteRules`, until the rule is back
or somebody takes the entry out.

**The file is what the bridge remembers.** It has no other list of the rules that were there before. So an entry that you add under `deleteRules` stays too. When the
file is removed in Git, the bridge writes a new one, which names no removed rule and has none that the token may not see. When the bridge cannot read the file, as
one with the marks of a merge, it writes nothing and says so: take back in Git what was changed in it.

**A rule that is only missing is not removed.** The bridge asks Grafana for each one. A rule in a folder that the token may not see stays in the file as it was,
and the log of the bridge names it. When more rules than `maxRemovals` are gone, or all of them, the bridge writes nothing and says so: that may be an
empty database.

**The Grafana that reads the file has to have what the rules name:** the data sources, by their UID, and the contact points. When one is not there it takes none of the
rules, and when it starts like that it exits. So give it the data sources from its own provisioning directory, and put the contact points into the repository
yourself, as `contact-points.yaml` beside `alert-rules.json`. The bridge leaves that file alone, and Grafana reads it before the rules. Grafana puts variables of its
container into it, so that a secret can stay out of Git: `url: $ON_CALL_URL` ([an example](recipes/grafana.md#what-the-second-grafana-has-to-have)).

The bridge does not write contact points, mute timings, templates and notification policies. Grafana does not leave the address of a contact point out of its export, and
that can be a secret.

The file can have up to 5 MiB, which is room for more than a thousand rules. Above that the bridge writes nothing, and its log says so.

## End a conflict

In the container of the bridge, `sync` has it look now, and says what is not in step:

```sh
kubectl exec deploy/my-app -c bridge -- /bridge/treebind-bridge sync
```

```
a81Fk2: conflict (changed on both sides)
not in step: 1
```

There are two ways out. Make both sides the same by hand, or take one side:

```sh
kubectl exec deploy/my-app -c bridge -- /bridge/treebind-bridge take git a81Fk2
```

`take git` puts the version of Git into the application, and `take app` writes the one of the application to the file. The other version is
written over: that of Git is still in its history, and that of the application only where the application keeps old versions itself. It counts once,
for the objects that you name.

`take` also ends a removal that was held back. The side that you take is right about whether the object is there: the other side gets it again, or loses
it. In the application an object is removed only when `removeObjects` is `true`.

Both commands take a few seconds, end with 0 when everything is in step and with 1 when something is not.

## See how it is doing

- **The log** has a line when an object is written, when one is no longer in step, and when it is again. It has IDs and reasons, and never the content.
- **The condition `HookFailed` of the Treebind** is `True` while the application does not have what is in Git. The log of the agent has the list.
- **`GET /healthz`** answers with 503 when a pass has been under way for more than 10 minutes.
- **`GET /metrics`** is for Prometheus and needs no token:

| Metric | Type | Label | What it says |
| :-- | :-- | :-- | :-- |
| `treebind_bridge_objects_out_of_step` | gauge | `reason` | The objects that are not the same on both sides after the last pass |
| `treebind_bridge_last_pass_timestamp_seconds` | gauge | | When the last pass that looked at both sides ended |
| `treebind_bridge_passes_total` | counter | `result` | The passes: `ok`, `failed`, or `not_started` before the first call of the agent |
| `treebind_bridge_writes_total` | counter | `action` | What was written: `export`, `import`, `remove_file`, `remove_object` |
| `treebind_bridge_driver_duration_seconds` | histogram | `verb` | How long the driver took |

An import that fails turns `HookFailed` of the Treebind `True`. An export that fails is only in the log and in these metrics, so give it an alert. With the
Prometheus Operator:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: my-app-bridge}
spec:
  selector:
    matchLabels: {app: my-app}
  podMetricsEndpoints:
  - port: bridge
---
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: {name: my-app-bridge}
spec:
  groups:
  - name: treebind-bridge
    rules:
    - alert: TreebindBridgeOutOfStep
      expr: sum by (namespace, pod, reason) (treebind_bridge_objects_out_of_step) > 0
      for: 15m
      labels: {severity: warning}
      annotations:
        summary: Objects of {{ $labels.namespace }}/{{ $labels.pod }} are not the same in the application and in Git ({{ $labels.reason }})
    - alert: TreebindBridgeDoesNotLook
      expr: time() - treebind_bridge_last_pass_timestamp_seconds > 600
      for: 5m
      labels: {severity: warning}
      annotations:
        summary: The bridge {{ $labels.namespace }}/{{ $labels.pod }} has not looked at both sides for 10 minutes
```

The second one fires when the application does not answer or the driver fails, and for a bridge that the agent has never called. With an `every` above a few minutes, raise
its `600`. A bridge that does not run has no metrics: your alert for pods that do not run is for that. Prometheus has to be allowed to select both objects, by the
labels that yours looks for.

The reasons of an object that is not in step:

| Reason | What it means | What ends it |
| :-- | :-- | :-- |
| `changed_on_both_sides` | Both sides changed it | `take`, or the same content on both sides |
| `removed_in_application` | It was removed in the application and changed in Git | `take` |
| `removed_in_git` | It was removed in Git and changed in the application | `take` |
| `unpublished_edit` | Git changed it, and the application holds an edit that nobody published | Drop the edit in the application, or `take`: with `app` the edit stays. To keep the edit, publish it and then `take app` |
| `call_cut_off` | The bridge was stopped during an import, and the application has neither the old version nor the new one | `take` |
| `failed` | It could not be written, or its file holds no object. The log says why. The bridge tries again | What the reason says. For a broken file also `take app` |
| `kept_in_application` | It was removed in Git, and `removeObjects` is `false` | Remove it in the application, or `take app`, which writes the file again |
| `removal_waits_for_agent` | It is removed at the next call of the agent | Nothing to do |
| `too_many_removals` | It was removed together with more than `maxRemovals` | `take`, or put the objects back |
| `application_lost_all` | The application has none of the objects that it had | `take`, or put the objects back |
| `directory_lost_all` | The directory has none of the files that it had | `take`, or put the files back |
| `not_listed` | The application does not list an object that was imported | Look for it in the application |

## Write a driver

A driver is a command in any language. The bridge runs it once for each call, with a verb as the last argument. It reads JSON from its input and
writes JSON to its output:

| Verb | It reads | It writes |
| :-- | :-- | :-- |
| `list` | Nothing | `{"objects": [{"id", "revision", "edited", "body"}]}` |
| `put` | `{"objects": [{"id", "revision", "body"}]}` | `{"results": [{"id", "now": {"revision", "edited", "body"}, "error"}]}` |
| `remove` | `{"objects": [{"id", "revision"}]}` | `{"results": [{"id", "now", "error"}]}` |

- `id` starts with a letter or a digit and has only letters, digits, `.`, `_` and `-`, at most 128 of them.
- `body` is the object, as the application gives it. The bridge picks the fields itself.
- `revision` is any text that is another one after every write. It is empty in `put` for an object that is to be made.
- `edited` is `true` when the application holds an edit that is not published. It can be left out.
- `now` is the object as the call left it, also when somebody changed it right after that: what they did is in the next list. Leave it out when nothing was
  written. What you leave out of its `body` goes to the file with the next pass, unless the file has changed by then: that is for a field that the application
  keeps although the file no longer has it.
- `error` says why the application does not have the change.

**What it has to keep to.** The bridge cannot see that one of these is broken, and changes get lost then. [`check`](#try-a-driver) tries most of them:

1. `list` gives every object, or fails. What is missing counts as removed. Read all pages of an API that gives pages.
2. Every write in the application gives the object another revision, also one that brings the old content back, and one that saves an edit without
   publishing it.
3. What a call wrote is in every list after it.
4. `put` and `remove` do not touch an object that is no longer at the revision they were given. They give an `error` for it.
5. An object that is written keeps its ID, and is never gone for a moment: change it, and do not remove it and make it again. One that takes several calls
   to make is not in the list before the last one, where that is possible. When the driver is stopped in between, the bridge then makes it anew.
6. An object that is written keeps the fields that are not in `body`.
7. Each object that it was given has a result. One at which the driver did not even begin, because the application went away, has an `error` and no `now`.
   When the driver cannot tell what became of one, it leaves the result out, and the bridge looks again. Once a result is written, nothing more is done with
   its object.
8. The driver ends by itself. Give each of its requests a time limit, because the bridge does not end a driver that takes long.
9. It leaves no process behind.

**Write each result as soon as you are done with its object,** and not all of them at the end. The bridge puts it into its ledger a moment later, and then it counts,
also when the driver fails or the pod stops. What became of the other objects the bridge has to find out by itself, and where it cannot it asks a person.

**When it fails,** it ends with a code that is not 0. Nothing of a list is used then. What it writes to its error output is in the log of the bridge, and
the last line is the reason that people see. Write no secret there.

It has the environment of the container and no input besides the one above. The decisions behind this are in
[ADR 0097](adr/0097-the-bridge-compares-an-application-and-a-directory-with-what-both-last-agreed-on.md),
[ADR 0100](adr/0100-a-driver-is-a-command-that-the-bridge-runs-for-each-call.md),
[ADR 0101](adr/0101-the-bridge-is-a-program-beside-the-application-with-one-endpoint.md) and
[ADR 0117](adr/0117-the-protocol-of-the-drivers-is-the-contract-of-an-adapter.md).

**A driver goes on working with later versions of the bridge.** Ignore a field of the input that you do not know, because more of them can come. Any other change that a
driver has to follow is named in the release notes as a breaking one.

### Try a driver

> **Not in a release yet.** `check` comes with the release after `v0.1.0-beta.4`.

`check` uses the driver of the settings as the bridge does, and says which rule it breaks. Run it in the container of the bridge, with an application for tests
in which nobody works at that moment:

```sh
treebind-bridge check
treebind-bridge check one.json two.json
```

Without files it only reads. The two files are two versions of one object that the application does not have. The command makes that object, changes it, tries to
write and to remove it at an old revision, and removes it at the end. Take a file that the bridge wrote, give it another ID, and change something in the second one.

```
ok      a list can be used (objects: 12)
ok      the next list is the same
ok      an object is made, and is in the next list
...
FAILED  an object that has changed since is not written: it was written over
```

It ends with 0 when no rule is broken, and with 1 when one is, so it can be a test of your driver.

It cannot see whether `list` leaves something out every time (1), whether an object is gone for a moment (5), and whether the driver ends when the application
hangs (8). A bridge that runs for the same application takes the object for one that a person made, and commits it and its removal.

## What it does not do

- **It does not merge.** When both sides changed an object, one whole version is kept.
- **It does not sync secrets.** Leave the fields that hold one out of `object.keep`.
- **It does not know that you restored a backup.** The old versions of the database look like changes, and go to Git. When you restore one, or start with an
  empty database that Git is to fill, stop the bridge and remove the file `ledger.json` of the `state` directory. What differs is then reported as a conflict,
  and what the application does not have is imported.
- **It knows one application.** For two, run two bridges with two Treebinds.

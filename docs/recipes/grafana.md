# Recipe: alert rules of Grafana, made in one and running in another

People make their alert rules in the user interface of one [Grafana](https://grafana.com/oss/grafana/). Each change is a commit, and a second Grafana has the
rules from the branch, with no restart and no export by hand. The same branch can feed as many as you have.

> **Not in a release yet.** The bridge that knows Grafana comes with the release after `v0.1.0-beta.3`. The commands below name that release.

**For dashboards and folders use
[Git Sync](https://grafana.com/docs/grafana/latest/as-code/observability-as-code/git-sync/),** which is part of Grafana. It leaves alert rules out. This recipe is for them.

Grafana keeps its rules in a database, so the [bridge](../bridge.md#the-alert-rules-of-grafana) runs beside it. It writes them to the file `alert-rules.json`, in the
form in which Grafana reads them from a directory. **It goes one way:** a rule is changed in the first Grafana, and what somebody changes in the
file is written over.

It starts where the [quickstart](../quickstart.md) has made its Git server: the operator installed, the server of its step 2 running, and
the namespace `demo` with the Secret `git-deploy-key` and the ConfigMap `git-known-hosts` of its step 4.

## The repository

<!-- tested: make-the-repository -->
```sh
kubectl -n git-server exec -i deploy/git-server -- su git -c sh <<'EOF'
git init -q --bare /srv/git/alerting.git
git init -q ~/alerting && cd ~/alerting
git remote add origin /srv/git/alerting.git
echo "The alert rules of our Grafana. Change them there, and not here." > README.md
git add README.md
git commit -q -m "Say where the rules are changed"
git push -q -u origin main
EOF
```

## The Grafana in which people work

If you have one, leave this out and use its address below. The Secret has the password of the administrator:

<!-- tested: start-grafana -->
```sh
kubectl -n demo create secret generic grafana-admin \
  --from-literal=username=admin --from-literal=password="$(openssl rand -hex 16)"
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: grafana, namespace: demo}
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests: {storage: 1Gi}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: grafana, namespace: demo}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels: {app: grafana}
  template:
    metadata:
      labels: {app: grafana}
    spec:
      securityContext: {runAsUser: 472, runAsGroup: 472, fsGroup: 472, fsGroupChangePolicy: OnRootMismatch}
      containers:
      - name: grafana
        image: grafana/grafana:13.4.1@sha256:5733544633c2af3000acf7cb689848aaa9a87f8562d15e3f27b3f0f1341263a7
        env:
        - {name: GF_ANALYTICS_REPORTING_ENABLED, value: "false"}
        - {name: GF_PLUGINS_PREINSTALL_DISABLED, value: "true"}
        - name: GF_SECURITY_ADMIN_PASSWORD
          valueFrom: {secretKeyRef: {name: grafana-admin, key: password}}
        ports:
        - {name: http, containerPort: 3000}
        readinessProbe:
          httpGet: {path: /api/health, port: http}
        volumeMounts:
        - {name: data, mountPath: /var/lib/grafana}
      volumes:
      - {name: data, persistentVolumeClaim: {claimName: grafana}}
---
apiVersion: v1
kind: Service
metadata: {name: grafana, namespace: demo}
spec:
  selector: {app: grafana}
  ports:
  - {name: http, port: 3000, targetPort: http}
EOF
kubectl -n demo rollout status deployment/grafana --timeout=10m
```

Two rules, so that there is something to see. They need no data source: the first one always fires, and the second one never does. This makes them as the user
interface does, so that people can go on with them there:

<!-- tested: make-two-rules -->
```sh
kubectl -n demo exec -i deploy/grafana -- sh <<'EOF'
ask() {
  path="$1"; shift
  curl -fsS -o /dev/null -u "admin:$GF_SECURITY_ADMIN_PASSWORD" -H 'Content-Type: application/json' -H 'X-Disable-Provenance: true' \
    "http://localhost:3000$path" "$@"
}
rule() {
  ask /api/v1/provisioning/alert-rules --data-binary @- <<RULE
{
  "uid": "$1", "title": "$2", "folderUID": "shop", "ruleGroup": "every minute", "orgID": 1, "for": "0s",
  "noDataState": "OK", "execErrState": "Error", "annotations": {"summary": "$2"}, "condition": "A",
  "data": [{
    "refId": "A", "datasourceUid": "__expr__", "relativeTimeRange": {"from": 0, "to": 0},
    "model": {"refId": "A", "type": "math", "expression": "$3"}
  }]
}
RULE
}
ask /api/folders -d '{"uid": "shop", "title": "Shop"}'
rule always "Always on" "1 > 0"
rule never "Never on" "0 > 1"
EOF
```

## The bridge

It needs a token of Grafana. A service account with the role **Viewer** is enough, and can change nothing. In the user interface it is under *Administration*,
*Users and access*, *Service accounts*. This makes one, and the Secret with it. The second token is one of your choice, with which the agent calls the bridge:

<!-- tested: make-the-tokens -->
```sh
kubectl -n demo exec -i deploy/grafana -- sh > grafana-token <<'EOF'
ask() {
  path="$1"; shift
  curl -fsS -u "admin:$GF_SECURITY_ADMIN_PASSWORD" -H 'Content-Type: application/json' "http://localhost:3000$path" "$@"
}
id="$(ask /api/serviceaccounts -d '{"name": "bridge", "role": "Viewer"}' | sed 's/.*"id":\([0-9]*\).*/\1/')"
ask "/api/serviceaccounts/$id/tokens" -d '{"name": "bridge"}' | sed 's/.*"key":"\([^"]*\)".*/\1/'
EOF
kubectl -n demo create secret generic grafana-bridge \
  --from-file=grafana-token --from-literal=token="$(openssl rand -hex 32)"
rm grafana-token
```

The bridge, its claim, and the Treebind:

<!-- tested: start-the-bridge -->
```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata: {name: grafana-bridge, namespace: demo}
data:
  bridge.yaml: |
    app: grafana
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: grafana-bridge, namespace: demo}
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests: {storage: 100Mi}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: grafana-bridge, namespace: demo}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels: {app: grafana-bridge}
  template:
    metadata:
      labels: {app: grafana-bridge}
    spec:
      securityContext: {runAsUser: 65532, runAsGroup: 65532, fsGroup: 65532, fsGroupChangePolicy: OnRootMismatch}
      containers:
      - name: bridge
        image: ghcr.io/treebind/treebind-bridge:v0.1.0-beta.4
        args: [run]
        env:
        - {name: GRAFANA_URL, value: "http://grafana:3000"}
        ports:
        - {name: bridge, containerPort: 8377}
        livenessProbe:
          httpGet: {path: /healthz, port: bridge}
        volumeMounts:
        - {name: settings, mountPath: /etc/bridge}
        - {name: token, mountPath: /etc/bridge-token}
        - {name: grafana-token, mountPath: /etc/grafana-token}
        - {name: data, mountPath: /data, subPath: bridge}
      volumes:
      - {name: settings, configMap: {name: grafana-bridge}}
      - {name: token, secret: {secretName: grafana-bridge, items: [{key: token, path: token}]}}
      - {name: grafana-token, secret: {secretName: grafana-bridge, items: [{key: grafana-token, path: token}]}}
      - {name: data, persistentVolumeClaim: {claimName: grafana-bridge}}
---
apiVersion: v1
kind: Service
metadata: {name: grafana-bridge, namespace: demo}
spec:
  selector: {app: grafana-bridge}
  ports:
  - {name: bridge, port: 8377, targetPort: bridge}
---
apiVersion: treebind.example.org/v1alpha1
kind: Treebind
metadata: {name: grafana-bridge, namespace: demo}
spec:
  agent: {fsGroup: 65532}
  repository:
    url: ssh://git@git-server.git-server.svc.cluster.local/srv/git/alerting.git
    branch: main
    auth:
      sshKeySecretRef: {name: git-deploy-key, key: id_ed25519}
      knownHostsConfigMapRef: {name: git-known-hosts, key: known_hosts}
  target:
    claimName: grafana-bridge
    subPath: bridge/objects
  sync:
    direction: bidirectional
    interval: 10s
    settleTime: 2s
  commit:
    authorName: grafana
    authorEmail: grafana@example.org
    messageTemplate: "alert rules: changed in Grafana"
  hooks:
    postPull:
      service: {name: grafana-bridge, port: 8377}
      path: /sync
      timeout: 50s
      auth:
        bearerTokenSecretRef: {name: grafana-bridge, key: token}
EOF
kubectl -n demo wait treebind/grafana-bridge --for=condition=Ready --timeout=5m
```

Within a minute the rules are on the branch. Run this again if the commit is not there yet:

<!-- tested: see-the-commit -->
```sh
kubectl -n git-server exec deploy/git-server -- su git -c '
  git -C /srv/git/alerting.git log --format="%h %an: %s" main
  git -C /srv/git/alerting.git show main:alert-rules.json | grep "\"title\""'
```

<!-- output: the-commit -->
```
b41c9d2 grafana: alert rules: changed in Grafana
7f3a1e8 Developer: Say where the rules are changed
          "title": "Always on",
          "title": "Never on",
```

## The Grafana that has the rules from Git

It reads the directory with the file when it starts, and once more when it is asked. The Treebind of this one only pulls, and
[asks after each pull](../reload-hook.md):

<!-- tested: start-the-second-grafana -->
```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: grafana-copy, namespace: demo}
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests: {storage: 100Mi}
---
apiVersion: treebind.example.org/v1alpha1
kind: Treebind
metadata: {name: grafana-copy, namespace: demo}
spec:
  agent: {fsGroup: 472}
  repository:
    url: ssh://git@git-server.git-server.svc.cluster.local/srv/git/alerting.git
    branch: main
    auth:
      sshKeySecretRef: {name: git-deploy-key, key: id_ed25519}
      knownHostsConfigMapRef: {name: git-known-hosts, key: known_hosts}
  target:
    claimName: grafana-copy
    subPath: alerting
  sync:
    direction: pull
    interval: 10s
  hooks:
    postPull:
      service: {name: grafana-copy, port: 3000}
      path: /api/admin/provisioning/alerting/reload
      paths: ["*.json", "*.yaml"]
      auth:
        basicSecretRef: {name: grafana-admin}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: grafana-copy, namespace: demo}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels: {app: grafana-copy}
  template:
    metadata:
      labels: {app: grafana-copy}
    spec:
      securityContext: {runAsUser: 472, runAsGroup: 472, fsGroup: 472, fsGroupChangePolicy: OnRootMismatch}
      containers:
      - name: grafana
        image: grafana/grafana:13.4.1@sha256:5733544633c2af3000acf7cb689848aaa9a87f8562d15e3f27b3f0f1341263a7
        env:
        - {name: GF_ANALYTICS_REPORTING_ENABLED, value: "false"}
        - {name: GF_PLUGINS_PREINSTALL_DISABLED, value: "true"}
        - name: GF_SECURITY_ADMIN_PASSWORD
          valueFrom: {secretKeyRef: {name: grafana-admin, key: password}}
        ports:
        - {name: http, containerPort: 3000}
        readinessProbe:
          httpGet: {path: /api/health, port: http}
        volumeMounts:
        - {name: rules, mountPath: /etc/grafana/provisioning/alerting, subPath: alerting, readOnly: true}
        - {name: data, mountPath: /var/lib/grafana}
      volumes:
      - {name: rules, persistentVolumeClaim: {claimName: grafana-copy}}
      - {name: data, emptyDir: {}}
---
apiVersion: v1
kind: Service
metadata: {name: grafana-copy, namespace: demo}
spec:
  selector: {app: grafana-copy}
  ports:
  - {name: http, port: 3000, targetPort: http}
EOF
kubectl -n demo rollout status deployment/grafana-copy --timeout=10m
kubectl -n demo wait treebind/grafana-copy --for=condition=Ready --timeout=5m
kubectl -n demo wait treebind/grafana-copy --for=condition=HookFailed=false --timeout=5m
```

Ask it for its rules. The first one fires within two minutes:

<!-- tested: ask-the-second-grafana -->
```sh
kubectl -n demo exec -i deploy/grafana-copy -- sh <<'EOF'
curl -fsS -u "admin:$GF_SECURITY_ADMIN_PASSWORD" http://localhost:3000/api/prometheus/grafana/api/v1/rules |
  grep -o '"state":"[a-z]*","name":"[^"]*"'
EOF
```

<!-- output: both-rules -->
```
"state":"firing","name":"Always on"
"state":"inactive","name":"Never on"
```

## Remove a rule

In the user interface, or with this:

<!-- tested: remove-a-rule -->
```sh
kubectl -n demo exec -i deploy/grafana -- sh <<'EOF'
curl -fsS -u "admin:$GF_SECURITY_ADMIN_PASSWORD" -H 'X-Disable-Provenance: true' \
  -X DELETE http://localhost:3000/api/v1/provisioning/alert-rules/never
EOF
```

Within two minutes it is gone in the second Grafana too, with the command of before:

<!-- output: one-rule -->
```
"state":"firing","name":"Always on"
```

A Grafana that reads a file keeps a rule that is no longer in it. So the bridge names the removed ones in the file, under `deleteRules`, and there they stay. That
Grafana does not mind an entry for a rule that it does not have, and you can take old ones out of the file in Git. Do not remove the whole file there: the bridge has
[no other list](../bridge.md#the-alert-rules-of-grafana) of what was removed.

## What the second Grafana has to have

A rule names its data sources by their UID, and can name a contact point. **When one of them is missing in the second Grafana, that one takes none of the rules.** While it
runs it keeps the ones that it has, and the Treebind has `HookFailed`. When it starts like that, it exits, and its pod restarts until the missing one is there. The
log of that Grafana says which one it is: the answer to the reload is only `Internal Server Error`.

So give it both as files, which it reads before the rules:

- **The data sources** in `/etc/grafana/provisioning/datasources`, from a ConfigMap, with the UIDs of the first Grafana.
- **The contact points** in the repository, as `contact-points.yaml` beside `alert-rules.json`. You write this one yourself, and the bridge leaves it alone. A secret
  stays out of it, because Grafana puts the variables of its container in:

```yaml
apiVersion: 1
contactPoints:
- orgId: 1
  name: on-call
  receivers:
  - uid: on-call
    type: webhook
    settings: {url: $ON_CALL_URL}
```

## Beside Git Sync

Dashboards by Git Sync and alert rules by this can be in one repository. Give each a directory of its own:

- **Git Sync:** the *Path* of its connection, such as `dashboards`.
- **Both Treebinds:** `spec.repository.path: alerting`. [That directory](../repository-path.md) has to be in the branch first, with a README for example.

In one directory for both, the dashboards still arrive, and Git Sync has the warning `file does not contain a valid resource` for `alert-rules.json` at every sync.
That was tried with Grafana 13.4.1 and a repository of the type *Pure Git*.

## What to know before you use it

- **The bridge writes no contact points, mute timings, templates and notification policies.** Who is told about an alert is set up in each Grafana.
- **The rules cannot be edited in the second Grafana.** It marks them as provisioned.
- **Its administrator's password.** Grafana lets only a server administrator ask for the reload, and no token of a service account. The agent reads the
  Secret at the call. The password crosses the network of the cluster in the clear.
- **A rule that the bridge may not see stays as it is.** That is one in a folder which the role Viewer cannot read. The log of the bridge names it. Give the service
  account the permission on that folder.
- **Many rules that are gone at once** look like an empty database. When it is more than ten, or all of them, the bridge writes nothing, and the Treebind has
  `HookFailed`. The setting [`maxRemovals`](../bridge.md#the-settings) is that number.
- **Two Grafanas that evaluate the same rules send every alert twice,** when both have a contact point that reaches people.
- **With more than one node** of the cluster, the sync pod has to run where the pod that shares its `ReadWriteOnce` claim does. Add
  `placement: {appSelector: {matchLabels: {app: grafana-bridge}}}` to the `spec` of the one Treebind, and `app: grafana-copy` to the other
  ([storage](../storage-support.md)).

This page is run with Grafana 13.4.1. That the rules go from one Grafana to another as they are was tried with 12.4.18 too. It uses the export of provisioning
files, which is not one of the parts of that API that Grafana will take away.

## Clean up

<!-- tested: clean-up -->
```sh
kubectl -n demo delete treebind/grafana-copy treebind/grafana-bridge
kubectl -n demo delete service/grafana-copy service/grafana-bridge service/grafana deployment/grafana-copy deployment/grafana-bridge deployment/grafana
kubectl -n demo delete configmap/grafana-bridge pvc/grafana-copy pvc/grafana-bridge pvc/grafana secret/grafana-bridge secret/grafana-admin
```

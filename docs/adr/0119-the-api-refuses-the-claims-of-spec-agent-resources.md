# 0119. The API refuses the claims of spec.agent.resources

- Status: accepted
- Date: 2026-12-29
- Issue: #569
- Supersedes in part: [0044](0044-the-operator-applies-spec-agent-to-the-sync-pod-except-fsgroup.md), which accepts `resources.claims`, ignores it and
  reports it

## Context

`spec.agent.resources` is the type that Kubernetes has for the resources of a container, so it has the field `claims` too. That field names devices that a container
uses, such as a GPU, by the names in `spec.resourceClaims` of its pod. The operator applied everything of `spec.agent` but this field: a Treebind that set it was
accepted, the field did nothing, and `SpecSupported` was `False`.

From `v1beta1` on a stricter rule is not a compatible change ([API versioning](../api-versioning.md#compatible-changes)), so what the API accepts and never does
has to go before it. The sync agent runs Git and copies files. It uses no device.

## Decision

**The API refuses a Treebind with an entry in `spec.agent.resources.claims`**, and says why. To support it would take a new field for the claims of the pod, for
something that the agent cannot use. If an agent ever needs a device, taking the rule away is a compatible change.

## Consequences

- Every field that the API accepts does something, except the ones that a [sidecar](../sidecar.md) has no use for.
- A Treebind that is stored with the field goes on as before: Kubernetes takes an update that leaves the value as it was
  ([validation ratcheting](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/#validation-ratcheting)), the field does
  nothing, and `SpecSupported` still names it. Whoever changes `spec.agent.resources` of such a Treebind has to take the claims out.
- The API reference still lists the field, since the type is the one of Kubernetes, and says that it is refused.

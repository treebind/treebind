# 0118. The API group is treebind.github.io

- Status: accepted
- Date: 2026-12-28
- Issue: #15, #295, #299, #305
- Supersedes: [0001](0001-api-group-and-name-checks.md), the placeholder
- Extends: [0041](0041-what-the-breaking-release-before-beta-changes-in-the-api.md), which says what else goes into this release
- Extended by: [0120](0120-v1beta1-is-served-beside-v1alpha1-which-stays-stored-for-one-more-minor-release.md), which adds `v1beta1`

## Context

The group was the placeholder `treebind.example.org`. It is in the `apiVersion` of every Treebind, so each release under it adds people who have to create
their Treebinds again. The group has to be a name that the project controls, for as long as there is a project.

Two names were left: a domain to register, `treebind.dev`, and `treebind.github.io`, which GitHub gives to the organization `treebind` and where the documentation
already is. Nothing has to be reachable under the name of a group: it only has to be nobody else's.

## Decision

**The group is `treebind.github.io`.** It costs nothing, needs no renewal that can be missed, and belongs to whoever has the organization, as the repository and the
images do.

Everything that had the placeholder in its name moves with it: the CRD `treebinds.treebind.github.io`, the label `treebind.github.io/treebind` that asks for the sidecar, the
annotations of the operator, the audience of the status token and the lease of the operator.

**The version stays `v1alpha1`.** `v1beta1` comes later, beside it and with the same schema, and nobody creates a Treebind again for that (ADR 0041, ADR 0068).

**The operator does not know the old group.** It could read the old objects and make the new ones. That would be a second CRD, more rights and a conversion, for a move that
is made once with a handful of commands. [The page of the move](../new-api-group.md) has them, and a test runs it from the last release of the old group.

**What was kept for old objects goes:** the check of the operator for an `http://` address with its reason `UnsupportedRepositoryScheme` (ADR 0039, ADR 0069). No Treebind of
the new group is older than the rules that refuse such an address.

**No condition type and no other reason is renamed.** ADR 0041 asks for one reading of the whole list. There are no two names for one thing in it, and no name that says something
else than its description. Names can still change until `v1beta1` (ADR 0068).

## Consequences

- Whoever upgrades creates every Treebind again. The claims, the files and the checkouts stay, and what the application writes meanwhile is committed afterwards.
- An upgrade without reading the notes breaks nothing at once: the chart keeps the old CRD, and the old sync pods go on syncing with their old agent. Their status stands
  still, and the notes that Helm prints say what to do.
- If the project leaves GitHub or the organization is renamed, the group keeps its name, which is then somebody else's to register. The organization has to be kept for that reason.
- A person with both groups in the cluster has to write `treebinds.treebind.github.io` for `kubectl`, until the old definition is deleted.

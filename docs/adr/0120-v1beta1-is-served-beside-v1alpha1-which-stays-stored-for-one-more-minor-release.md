# 0120. v1beta1 is served beside v1alpha1, which stays stored for one more minor release

- Status: accepted
- Date: 2026-12-29
- Issue: #570
- Supersedes in part: [0041](0041-what-the-breaking-release-before-beta-changes-in-the-api.md), which stores `v1beta1` as soon as it is served
- Extends: [0068](0068-api-compatibility-is-promised-from-v1beta1-and-removal-takes-a-new-version.md) and [0118](0118-the-api-group-is-treebind-github-io.md)

## Context

Compatibility is promised from `v1beta1` on, and a release that is not a pre-release should not have an API that may break at any time. ADR 0041 decided that `v1beta1` has
the schema of `v1alpha1`, is served beside it with the conversion `None`, and is the version that objects are stored in from its first release on.

Kubernetes keeps the names of the versions that objects were ever stored in, in `status.storedVersions` of the CRD, and refuses a CRD without one of them. Tried against
the API server: once the CRD stores `v1beta1`, the CRD of `v0.1.0-beta.6` is refused with "missing from spec.versions", with no object written yet. While `v1alpha1` stays
the stored version, that CRD is taken back. Going back to an older release is not supported, but tools do it on their own when an upgrade fails, such as
`helm upgrade --rollback-on-failure` and Flux, and they would stop halfway.

## Decision

- **The CRD serves `v1beta1` and `v1alpha1`, with one schema.** The Go types are in `api/v1beta1`. The Treebind of `api/v1alpha1` has the spec and the status of `v1beta1`, so
  the two cannot drift apart, and a test compares them in the CRD.
- **`v1alpha1` is deprecated**, so `kubectl` warns whoever uses it. It goes by the [policy](../api-versioning.md#deprecation-and-removal): not before `v0.3.0`, and not before
  six months have passed.
- **`v1alpha1` stays the stored version until `v0.2.0`**, which stores `v1beta1`. Nobody sees which one is stored: both versions show every object.
- **The operator uses `v1beta1` only**, for what it reads and writes and in the owner references of the sync objects.
- **Nothing else changes in the API first.** All fields were read once more. One thing is not as the rest: the values of `spec.hooks.postPull.payload` start with a capital, and
  the other words that Treebind has made up do not. That is not worth breaking a manifest.

## Consequences

- Whoever has a Treebind changes one line of its manifest, when it suits them, and nothing is created again.
- From the release with `v1beta1` on, only [compatible changes](../api-versioning.md#compatible-changes) are possible.
- The CRD is twice as long: 138 kB as JSON, of the 256 kB that `kubectl apply` can take. It is half of that again when `v1alpha1` goes.
- Before `v1alpha1` can go, no object may be stored in it any more. From `v0.2.0` on every write stores an object in `v1beta1`, and the operator writes the status of a Treebind
  that syncs. One that is suspended is not written, so the release that removes `v1alpha1` has to see to those.

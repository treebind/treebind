# 0117. The protocol of the drivers is the contract of an adapter, and a command tries a driver

- Status: accepted
- Date: 2026-12-27
- Issue: #70, #75, #93
- Builds on: [0100](0100-a-driver-is-a-command-that-the-bridge-runs-for-each-call.md), the protocol, and
  [0097](0097-the-bridge-compares-an-application-and-a-directory-with-what-both-last-agreed-on.md), the rules of an application

## Context

An adapter is what stands between Treebind and an application that keeps its data in a database. The plan for it was a contract over HTTP, with calls to
describe, export, validate, plan and import, and a field of the Treebind that names the adapters to run.

Since then the bridge has a protocol for its drivers, and n8n and Grafana work with it. It has all that the plan wanted: what an object is stands in the settings, `list`
is the export, `put` and `remove` are the import with an error for each object, and what is to be done is worked out by the bridge, the same for every application.

What it does not have is a way to see that a driver keeps the rules. There are nine of them, the bridge cannot see that one is broken, and then somebody's change is lost.

## Decision

**The protocol of ADR 0100 is the contract.** There is no second one over HTTP, and no field of the Treebind for adapters. Whoever writes a driver writes a command with
three verbs.

**A driver goes on working with a later bridge.** The bridge may give it more fields in its input, which it ignores when it does not know them. Any other change
that a driver has to follow is a breaking one, and the release notes say so.

**`treebind-bridge check` tries a driver** with the settings and the application that it is for. It uses the driver as the bridge does. Without files it only
reads. With two versions of an object that the application does not have, it makes that object, changes it, writes and removes it at an old revision, brings the old
content back, and removes it. It names each rule, and what was seen where one is broken.

**It says what it cannot try:** whether a list leaves out something every time, whether an object is gone for a moment during a write, and whether the driver ends when
the application hangs.

**Every driver in this repository is tried with it,** against the real application, in the job of the recipes.

## Consequences

- A driver can be a script of a hundred lines in a ConfigMap, and its author sees within a minute whether it loses changes.
- The person who sets up a bridge writes a Deployment, a Service and a Secret for it, as before. The operator does not run images of others, and has no
  word in where an adapter gets its password from.
- The check writes to an application, so it wants one for tests. A bridge that runs beside it takes the object for one of a person, and it becomes a commit.
- What the application has put into an object besides the file is compared by the names of the fields only: a time or a counter changes with each write.

## Alternatives considered

- **A contract over HTTP, described with OpenAPI.** It would say the same as the protocol, and an author would have to run a server, with a port, a token and an image, for what
  a script does now.
- **`spec.adapters` in the Treebind.** It would save the Deployment. The operator would have to run any image that a Treebind names and to give it Secrets, which is a
  large right for a small gain. It can still come when people ask for it, and would run the same drivers.
- **A library with the tests, for each language.** It would be one more thing to keep up for every language, and a command can be run by all of them.
- **A version number in the protocol.** The bridge and a driver are installed together, by the same person. A number would have to be written by everyone, and
  helps only on the day of a breaking change.

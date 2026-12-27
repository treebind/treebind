# 0115. The alert rules of Grafana go one way, to one file

- Status: accepted
- Date: 2026-12-27
- Issue: #70
- Builds on: [0097](0097-the-bridge-compares-an-application-and-a-directory-with-what-both-last-agreed-on.md), how the bridge compares the two sides, and
  [0103](0103-the-driver-of-n8n-comes-with-the-bridge.md), an application that the bridge knows

## Context

Git Sync of Grafana has the dashboards and folders of an instance in Git, and says that alert rules are not supported. People who make their rules in the
user interface have no history of them, and no way to a second instance.

Grafana gives the rules in the form of its provisioning files, and reads such files from a directory. That was tried with Grafana 13.4.1:

- The export needs a token with the role Viewer, and two exports without a change in between are the same to the byte. It writes `$` in the way that the reader
  expects, so that queries, labels and annotations arrive as they were.
- A rule that is no longer in a file stays in the Grafana that reads it. Only `deleteRules` takes it away. A UID there that does not exist does no harm.
- The export leaves out the rules of a folder that the token may not see, and says nothing. Asked for one such rule, Grafana answers that it may not be seen, and for
  one that was removed, that it does not exist.
- One file that cannot be used has the reader take none of them. The same goes for a rule that names a data source or a contact point which the reader does not
  have. A Grafana that starts with such a file exits.
- A rule that was provisioned from a file cannot be edited in the user interface.

## Decision

**Grafana is the source, and nothing is written to it.** The way back would be the provisioning API, which marks every rule that it writes as one that people
cannot edit, or lets the mark go and then has two places for a change. So the settings say of an application that it is the source, and the bridge then writes over
a change of a file. It says so in its log. Nobody has to end a conflict, and there is no side of Git to take.

**All rules are one object, and one file.** The bridge would otherwise need a file for each group, and a rule that moves from one to the other would be in two files or in
none for a moment. With one file the reader has either the old rules or the new ones.

**What is gone is named in the file, once Grafana says that it does not exist.** The driver looks at the file from before, asks for each rule that the export does not
have, and puts it under `deleteRules`. A rule that the token may not see stays as it was. Only the words of Grafana for a rule that does not exist count: a gateway
in between can answer 404 for its own reasons. Without a clear answer nothing is written. When more are gone than `maxRemovals`, or all, nothing is written either.

**The file is the only memory.** A list of its own in the state directory would be lost with the claim, and a new bridge would then forget what was removed. The price
is that the driver believes what people write into the file: an entry that they add under `deleteRules` stays, and a file that cannot be read stops the bridge until
somebody takes the change back.

**The driver is the program itself.** It needs an address and a token, and no Node.js, so the bridge runs in its own image beside no other container.

## Consequences

- The role Viewer is enough, and a leaked token of the bridge changes nothing.
- The list of removed rules grows until somebody shortens it by hand. It has an entry of two short fields for each.
- A rule that somebody changes in Git is lost from the file, and is in the history of Git only.
- All rules together have the size limit of one object, 5 MiB. Whoever has thousands of rules needs that raised.
- The reader has to have the data sources and the contact points that the rules name.
- Contact points, mute timings, templates and policies are left for later. Grafana leaves passwords out of an export of contact points, but not the address of a
  webhook, which is a secret with many services.

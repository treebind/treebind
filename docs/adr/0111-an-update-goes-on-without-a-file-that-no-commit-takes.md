# 0111. An update goes on without a file that no commit takes

- Status: accepted
- Date: 2026-12-26
- Issue: #33, #39
- Supersedes in part: [ADR 0020](0020-the-agent-pulls-by-fast-forward-and-never-writes-over-a-local-edit.md), where an update waits for every
  file that the application has changed, and [ADR 0052](0052-the-agent-commits-only-what-had-settled-and-leaves-out-a-sqlite-database-in-use.md),
  where a pull does not look at whether a database is in use
- Extends: [ADR 0105](0105-each-file-of-an-update-is-put-in-place-whole.md): a file can be left as the application has it while the others
  of an update are put in place

## Context

An update that changes a file with a local edit is refused, and nothing of it is written. That is for a moment: the next scan commits the
edit, and the pull after it resolves the two versions with the policy. Some files are never committed, so the moment does not end:

- **A file that the application writes more often than the settle time**, such as a log or a state that is saved every few seconds. It never
  settles.
- **A file that is left out**: by `spec.paths`, because it holds what looks like a secret, or because it is too large or cannot be read.
- **A SQLite database that an application has open.** With a write-ahead log it is in use for as long as the application runs.

When Git changed or removed such a file, every pull was `Blocked` from then on. No other file came from Git, and nothing could be pushed
either, because the branch had moved. A load test had both sides write for minutes: one shared file that was written every half second
stopped the whole sync, in both directions, with either policy. A likely way to get there is to take a log out of Git, and to name it in
`.gitignore`, while the application writes it. The pages said that the next scan puts it right.

With a database it could end worse. What an application has written can be in the log beside the database for hours, while the database
itself is as Git has it. Then nothing was in the way of an update, and it put another database under the log of the old one. In a test in
which an application wrote rows while Git brought other copies of its database, that database was corrupt after the first of them.

## Decision

For a Treebind that syncs in both directions, **an update goes on without a file that no commit takes, and leaves it on the volume as it
is.** The `Pull` check and the log name it, and so does the `Conflict` check after a resolution. There are three kinds:

1. **A file that the application does not stop writing.** The scans have seen it written again and again for two sync intervals and the
   settle time, with no pause in which it settled. This is known of the file, whatever the updates did in that time, so the next update does
   not wait for it. An edit that is over is no such file, also when a scan found it only after many updates were refused for it. It is
   committed, and the policy decides.
2. **A file that is left out** of the commits. There is nothing to wait for.
3. **A SQLite database that is open, and the files beside it.** An update puts all of them in place or none, in either direction of the
   sync, whether or not they are as Git has them. A database is open when a `-wal` or `-shm` of any size, also an empty one, or the journal
   of a transaction is beside it. That is more than "in use" in ADR 0052, which asks whether the database can be committed: SQLite makes both
   files when it opens a database with a write-ahead log, and removes them when the last application closes it. A file beside the database
   that is as Git has it says nothing: somebody committed it, and no application wrote it. The update goes on without the database at the
   third check in a row that finds it open. A transaction is over by then.

   When Git brings another version of the database itself, the update goes on only while the database is in use, too. One that is open but
   has nothing in its log is waited for: the next commit would take it, and undo what somebody pushed.

**A resolution takes the files of one database from one side.** When one side changed `app.db` and the other `app.db-wal`, no file was
changed by both, and the merge by path of [ADR 0034](0034-the-agent-resolves-a-conflict-by-the-policy-of-the-treebind-one-file-at-a-time-in-the-update-of-a-pull.md) would put the
database of one side beside the log of the other. The side that wins gives all of them, and the others count as overridden.

**What is left** is an edit of what the update brought. The branch and the index of the checkout have the version of Git, and the volume has
that of the application, as if it had written the file once more right after the update. When the file can be committed, it is. Git's version
stays in the history of the branch.

**The update is still refused** for a file that others depend on, and for one that Git does not know yet and that is hidden from it:

- A file in the place of a directory that the update needs, that of a submodule too, and a file in a directory whose place a file takes.
- A file that Git adds, while the volume has one of that name which a `.gitignore` or `spec.paths` keeps out of Git, or which is a database
  in use. After the update it would be a file of the branch, and what was not to leave the volume would be committed sooner or later.

## Consequences

- A busy file holds up the others for a bit over two intervals after a start of the agent, and not at all after that.
- For such a file the application wins, also with `followRemote`. Whoever wants to bring a database from Git to the volume stops the
  application first.
- A file that Git removed comes back into Git when it can be committed, unless a `.gitignore` names it, which the same commit can do. That is
  not enough for a log that pauses now and then, because it can be committed right before. The pages say to name a log in
  `spec.paths.exclude` first and to remove it from Git after that.
- What the agent knows of the files is in memory, and begins anew when it starts.
- A `pull` Treebind commits nothing, so nothing says that the application is not done with a file. It stays `Blocked`, and `Ready` says so.
  That is so for an open database, too, which such a Treebind replaced before.
- An application that was killed leaves `-wal` and `-shm` behind, and its database counts as open until somebody opens and closes it once.
  The message says so. An application that has a database open without a write-ahead log, and is in no transaction, leaves no trace: its
  database is replaced, as before.
- When Git has a `-wal` that somebody committed, and the application empties its own, a commit can take the database alone and leave the old
  log in Git. The pages say to keep the files beside a database out of Git.
- An update tells a database by the first bytes of a file, which it reads anyway to compare it. Only a file that begins as one, or that has
  the name of one beside it, costs more.

## Options not taken

- **Committing the file as it is** when it does not settle. It can be half written, and what is left out must not be committed.
- **Putting Git's version in its place** with `followRemote`. The application's last writes would be gone without a trace, and a log or a
  database that is open would be torn from under it.
- **Putting Git's version beside it**, under another name. The application may read it, and the next scan commits it.
- **Counting from the first update that was refused.** An edit that a scan found late, or that came right after a commit of the same file, was
  then taken for a file that is never done, and won over Git with every policy. Each update waited anew, too.
- **A setting for the time.** It follows from the interval and the settle time.

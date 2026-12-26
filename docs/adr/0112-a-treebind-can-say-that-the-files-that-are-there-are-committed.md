# 0112. A Treebind can say that the files that are there are committed

- Status: accepted
- Date: 2026-12-26
- Issue: #32
- Extends: [0017](0017-the-first-checkout-never-writes-over-data-it-did-not-put-there.md), what the first checkout does with a directory that has files
- Builds on: [0105](0105-each-file-of-an-update-is-put-in-place-whole.md), which puts the files of a checkout in place one by one

## Context

The first checkout goes on when the directory is empty, or when it has exactly the files of the branch. An application that somebody has used for a while with a
repository that has files is neither. The agent then says `DirectoryNotEmpty` and changes nothing.

That is right for a claim that was named by mistake. For whoever means it there was no good way on. They had to compare both sides by hand and make one like the
other while the application runs, or start with an empty repository and lose the history of the one that they have.

## Decision

`spec.sync.existingFiles` says what the first checkout does with a directory that has other files:

- **`refuse`** is the default, and what was there before. Nothing changes on either side.
- **`commit`** keeps the files of both sides. The files of the branch that the directory does not have are written, each of them whole. A file that is there stays
  as it is, also when the branch has another version of it. The checkout is at the tip of the branch then, so what differs is a change like any other: the
  next commit has it, with `paths`, the ignore rules, the secret scan and the limits that count for every commit.

**The version of the directory is the one that is committed.** It is nowhere else, while the version of the branch stays in its history. The other way
round, a file that the application wrote would be gone.

**It needs `direction: bidirectional`.** A Treebind that only pulls commits nothing, and what differs would block its pulls for good.

**Everything is looked at before anything is written.** What cannot be kept is refused with `DirectoryNotEmpty`, and a person has to say what becomes of it:

- A file in the place of a directory, or the other way round, and anything that is neither a file nor a link, such as a pipe.
- A file that a `.gitignore` of the directory hides, and that the branch has with other content. Git commits a file that it has whatever the rules say, so a
  password that the application keeps in the place of a template would be pushed.
- Two `.gitignore` files at one place that differ. The one of the directory stays, so what only the other one hides would be pushed. Rules that only the branch
  has are no reason to refuse: they are written with the other files, before anything is committed.

**A checkout that was cut off goes on at the commit that it began with.** The files that it had written by then are those of that commit. At a newer one they would
be taken for the older versions of the application, and committed over the newer ones. Whoever sets `refuse` again meanwhile is asked again about the files that the
directory has of its own.

**The setting counts once for a claim.** Before the first file is written the agent notes in `.treebind/synced` that the directory has the files of a branch. With
that note `commit` is as `refuse`, and the message names the note, which whoever means it removes. Without it, a Treebind whose branch was put right after a
first try, or that was pointed at another branch, would commit the files of the one over newer ones of the other.

The refusal names the setting where it can be used, because that is what somebody with files on both sides reads first.

## Consequences

- The operator passes the setting to the agent only when it is `commit`, so no pod is replaced by an update of the operator.
- Everything in the directory that nothing leaves out is pushed. This is why it is not the default: the wrong claim would send the files of another application to
  a repository, and they would stay in its history.
- With `sync.pullRequest` what the directory has comes as a pull request, and somebody can look at it first.
- It has an effect again when the claim is replaced by one with files and without `.treebind`, such as one from an old backup. The page about the checkout says to
  take it out.
- "No file that is there is written over" is about the first checkout. After it `conflictPolicy` decides as always: with `followRemote`, a commit to a file that both sides
  have, and that comes before the agent has pushed the version of the directory, wins over that one. With `sync.pullRequest` that time lasts until the merge.
- The marker of an unfinished checkout has another form when the directory had files. The releases before put the files of the branch over what is there when they
  find their own form, and take this one for none: after a rollback they refuse the directory.

## Alternatives considered

- **To do it always.** It is the simplest for whoever means it, and what the next mistake with the name of a claim costs cannot be taken back.
- **To take the version of the branch where both have a file.** The version of the application would only be kept beside the branch, as after a conflict. For
  one file that is well. For the files of years somebody would have to look at each of them.
- **A merge of the two.** There is no version that both began with, so every difference would be a conflict.
- **An annotation, or a command.** The setting is part of what the Treebind is to do, and somebody who reads the manifest sees it there.

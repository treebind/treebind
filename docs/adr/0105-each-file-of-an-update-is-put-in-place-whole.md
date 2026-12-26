# 0105. Each file of an update is put in place whole, after a last look at what is there

- Status: accepted
- Date: 2026-12-24
- Issue: #32, #33, #39
- Supersedes: the files that `git checkout` writes in [ADR 0017](0017-the-first-checkout-never-writes-over-data-it-did-not-put-there.md),
  the apply with `merge --ff-only` in [ADR 0020](0020-the-agent-pulls-by-fast-forward-and-never-writes-over-a-local-edit.md), and
  in [ADR 0028](0028-the-agent-stops-git-gently-and-removes-the-lock-files-that-a-stopped-git-leaves.md) the table that tells the
  files of a cut-off update from those of the application
- Extends: [ADR 0013](0013-git-runs-only-through-a-runner-with-a-fixed-configuration.md): a second command reads its standard input,
  and what a command writes can be read as it comes for as long as that takes: its time limit begins anew with each part
- Extends: [ADR 0030](0030-the-agent-is-ready-after-its-first-pull-and-stays-ready-while-it-runs.md): a step that has steps in it keeps its
  promise to the liveness probe
- Extends: [ADR 0051](0051-the-agent-asks-for-room-on-the-volume-before-it-writes-and-keeps-the-lock-on-a-full-one.md): a file that is
  replaced needs its room twice for a moment

## Context

Until now Git wrote the files of a first checkout and of an update into the synced directory. Git looks at every file first and then
writes them, and it writes a file by taking the old one away and filling a new one under its name. The application reads and writes in
that directory all the time, so three things went wrong when the agent was tested under load:

- **What the application wrote while an update was written was lost.** Git had looked at the file before. In an update of 3,000 small
  files, with an application that saved some of the same files meanwhile, 161 of 190 saves were gone, with no conflict and nothing in the
  log. The first checkout did the same to the files that an application made while it ran.
- **The application read a part of a file, or found none,** while Git filled the new one.
- **A kill left a part of a file.** The next start had to tell from its content whose it was, and an application that had changed the
  file since, or a file whose start was taken away, was told wrong.

They have one cause: a file is not whole at each moment, and nobody looks at it right before it is written.

## Decision

The agent writes the files itself, in `internal/agent/place`. Git still says what differs between two commits and gives the contents, and
keeps the index and the branch.

1. **A file is written beside the one that it replaces**, in the same directory, under the name `.treebind-<16 hexadecimal digits>.tmp`.
   A name that ends in `.tmp` never leaves the volume. What was written is compared with the id that the commit has for it.
2. **It is brought to the disk, and then it gets its name with a rename.** 256 files, or 64 MiB of them, are brought to the disk at once,
   so that many small files cost one wait and not one each. A node that is lost leaves the old file or the new one.
3. **The place is looked at twice: before the file is written, by its content, and right before the rename**, by its inode, size, mode
   and times. When these changed and the content did not, as when a program saves a file as it is, that is no edit. A file that is not as
   the commit before has it is the application's, and is not written over. Its directory has to be the one with its name still, so that
   nothing goes into one that the application has moved away. A file that is new is
   renamed so that it replaces nothing, in one step, on a volume that can (`RENAME_NOREPLACE`).
4. **What is in the way is named before the first file is written.** The pull says `Blocked`, and the first checkout `DirectoryNotEmpty`.
   When the application changes a file later, while the files are put in place, the update is undone and says the same.
5. **The files that go are taken away first, then the others come, then the index and the branch follow.** So a branch that is at a commit
   has its files.
6. **An update that was cut off is undone by the ids of the files alone.** A file is whole, so it is as the one commit has it, or as the
   other, or it is the application's. One that the agent may not read or write is left as well, so that it does not keep the others
   from being put back. The journal stays, and says by the order of its fields that this agent wrote it: one of a release
   before this change says the version first, and the start of a file still counts as a part of the update for it. A release before
   this change reads the journal of this one and puts back what the update wrote, so a downgrade is safe. What the update removed stays
   removed, which the next pull does again anyway.
7. **The first checkout does the same**, and its marker says in the same way who wrote the files. A marker of a commit that is not there, of
   another directory of the repository or of a branch that shares no history is worth nothing, and the directory is judged afresh.
8. **No link is followed**, a directory of the path included, and Git is asked first whether the names of a commit may be written at all
   (`.git`, `..`).

### Other ways

- **Swap a link to a new directory for each commit, as git-sync does.** The directory is one that the application writes to. What it
  writes to the old one would be lost, and a claim is mounted as a directory, which cannot be swapped under it.
- **Let Git write and look again after it.** It finds a lost edit too late, and a reader still sees a part of a file.
- **`git checkout-index --temp`** writes whole files beside, but all in the top directory, under names that Git chooses. What a kill leaves
  could not be told from the files of the application, and a rename from there gives a file the group of another directory.

## Consequences

- An application reads the old file or the new one and never a part of it, and finds one at each moment. What it writes is not written over.
- **One moment is left:** a file that is replaced can be changed between the last look and the rename, which is the time of a few system
  calls. So can the directory that it is in be moved away.
  On a network file system it is longer for a change that another node makes, because a client answers a look from what it has kept.
  A write that keeps the size of the file and comes in the same tick of the file system's clock as the write before it, some
  milliseconds, is not seen either.
- An application that has a file open at the rename goes on with the old one until it opens the file again, and what it writes there is
  gone. That is so for a save that began before the rename and ends after it, too.
  That was so when Git wrote the files. A program that watches the directory sees a rename (`IN_MOVED_TO`) and no longer a write.
- A file that is replaced needs its room twice for a moment: at most 64 MiB of files, or one that is larger. The agent asks for it.
- An update that is `Blocked` keeps a recovery ref only when a file got in its way while the files were put in place. Otherwise it says so
  before it begins.
- **What the application did itself, and the update does too, is a part of the update.** It does not block it, but it is undone with an
  update that is cut off, because the two cannot be told apart. The next pull brings it again.
- **It costs time when many files change at once.** What an update replaces or removes is read twice, once before anything is
  written and once right before its turn, where Git looked at the size and the times alone. An update of 20,000 small files in one
  commit took about 16 seconds in place of 6 in the default memory, in which they do not stay in the cache, and a first checkout of as
  many took 9 in place of 6. A few files make no difference.
- **The limit of half an hour is for each file, and no longer for all of them together.** A new file needs about twice as many calls to
  a network file system as it needed from Git. A large first checkout could have come to the limit there, and would have been undone
  and begun again for ever.
- A `.treebind-*.tmp` file can stay after a kill when the application moves its directory, or the journal is lost as well. It never leaves
  the volume, and the next update of the same file removes it.
- The agent has the code for what Git did. It is tested against Git: the same commits give the same directory, and the tests kill it, fill
  the volume and write to the directory at each step.

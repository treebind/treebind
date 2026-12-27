# 0116. A file that the agent writes counts as read, so that the kernel can let go of it

- Status: accepted
- Date: 2026-12-27
- Issue: #50
- Extends: [ADR 0105](0105-each-file-of-an-update-is-put-in-place-whole.md), with which the agent writes the files and not Git, and
  [ADR 0106](0106-the-agent-keeps-pages-that-the-kernel-may-take-beside-a-git-that-looks-at-many-files.md), whose pages do not help here

## Context

Since ADR 0105 the first checkout of a large directory was killed for memory now and then: 50,000 files in 64 MiB, half of the default limit, in
5 of 25 runs of the end-to-end spec, and in none of the 11 before. Each time it was at `git update-index --refresh`, the step after the files.

The agent writes the files, so Git knows nothing of them, and that step reads every one. By default (`relatime`) the first read of a file after
a change notes the time of the read in its inode. The inode has changed then, and the kernel keeps a changed inode in memory until it is on the
disk. So Git leaves about 1 KiB for each file that no request for memory can take back, whatever pages are there. The kernel's report says so: 47 of
the 64 MiB were of that kind, and the request that failed was an ordinary one, of the pages of ADR 0106.

## Decision

**The agent sets the time of the last read of a file or link to one minute after it was written, before the file gets its name.** The read of Git is not after
that time, so nothing is noted and no inode changes.

- One minute, because the rename changes the inode too, after the disk has the group of 256 files that the file is in. When that takes longer, it is as
  before for that file.
- It is set under the temporary name. No program sees a file change that has its name already.
- The time of the last change of the content is not touched. The first read of the application is not noted either, unless it is a day later.
- A volume that does not take it is as well without, so an error is no reason to stop.

Measured with the code of the agent on ext4 (Linux 5.15), 50,000 files put in place and the index made, again and again. At 48 MiB the kill
is there each time, which tells the two apart in a few rounds:

| | Rounds | Killed |
| :-- | --: | --: |
| Before | 12 | 12 |
| With the time of the last read set | 9 | 0 |

Not chosen:

- **To write the index without Git.** Nothing would be read twice, which saves seconds for 50,000 files. It is a format of Git that the agent
  would have to keep up with.
- **To bring what changed to the disk all the time while Git reads.** The disk has the work of 50,000 changes that nobody needs, and the wait for it can be
  longer than Git takes to fill the memory.
- **A higher default limit.** Every Treebind would pay for it, and it moves the size at which it happens.

## Consequences

- The time of the last read of a file that came from Git can be up to a minute ahead for a moment. The rules that look at it, such as those of
  a job that removes what nobody has read for weeks, take it as read now.
- The files of the application are not touched. When it writes tens of thousands at once, the commit reads each of them for the first time, and they are held
  in the same way until they are on the disk. [The sizes that were measured](../checkout.md#many-files-at-once) were measured with that.
- The end-to-end spec of the large directory holds this.

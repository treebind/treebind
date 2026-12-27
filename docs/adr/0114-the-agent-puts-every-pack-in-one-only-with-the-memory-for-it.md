# 0114. The agent puts every pack in one only with the memory for it

- Status: accepted
- Date: 2026-12-26
- Issue: #289
- Extends: [ADR 0043](0043-the-agent-packs-the-objects-of-its-git-directory-with-a-repack-under-the-writer-lock.md), which did not measure
  what the repack of a large repository needs of memory

## Context

The agent packs about 6,700 loose objects into a new pack, and puts every pack in one when there are 50. At a commit a minute that is after
about 25 days. ADR 0043 bounded the memory of the search for deltas. The repack also walks the whole history, and holds something of each
object until it is done. Measured with the Git of the agent's image, 2.98, and the settings of the Runner:

| The Git directory | Objects in the packs | The repack of every pack | In a container of 128 MiB |
| :-- | --: | --: | :-- |
| After 25 days of a commit a minute | 348,000 | 100 MiB, beside 17 of the agent | goes through |
| A history of 919,000 objects, some of them in two packs | 1,250,000 | 396 MiB | is killed after 10 seconds |

A kill loses nothing. But on most clusters the kernel kills the whole container, so the agent goes with its Git: the sync pod restarts with
`SyncPodOOMKilled`. ADR 0043 then holds the packing for a day, and after that day it is the same again. The repack of the loose objects
needed 51 MiB in the second repository, and was held back with the other.

## Decision

**The agent does not put every pack in one when that needs more memory than its container may use.** It needs about 340 bytes for each object,
and 24 MiB for the agent and the rest. The number of objects comes from the sizes of the indexes, which the agent reads anyway, and the limit
from the cgroup. Without a limit nothing is held back.

The loose objects are packed as before. The `Pull` check and the log say what the repack needs, what the limit is, and that
`spec.agent.resources` raises it. The agent looks again after an hour, as when the volume lacks the room.

## Consequences

- The default limit of 128 MiB is enough for about 320,000 objects. Beyond that the packs add up, one for about 6,700 objects. Nothing is lost,
  and Git takes longer to find an object.
- The number of bytes is an estimate. The repository of the first line is held back now, although it went through with 11 MiB to spare. A
  repository that needs more than the estimate is killed and held for a day, as before.

## Options not taken

- **`git repack --geometric=2`**, which leaves a large pack alone. It needed 181 MiB in the second repository.
- **`git multi-pack-index`**, which joins small packs without a walk of the history. It is one more file that Git trusts in the Git directory, and
  three more commands for the Runner. It is the way to go if many repositories get this large.
- **A higher default limit.** Most Treebinds never use it.

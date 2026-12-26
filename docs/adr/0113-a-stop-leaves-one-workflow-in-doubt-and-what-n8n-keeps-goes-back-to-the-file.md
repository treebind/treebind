# 0113. A stop leaves one workflow in doubt, and what n8n keeps goes back to the file

- Status: accepted
- Date: 2026-12-26
- Issue: #70
- Builds on: [0097](0097-the-bridge-compares-an-application-and-a-directory-with-what-both-last-agreed-on.md), what the bridge does with a call that was cut
  off
- Supersedes in part: [0100](0100-a-driver-is-a-command-that-the-bridge-runs-for-each-call.md), with which nothing counted that a driver had written before
  it failed or was cut off

## Context

**A new workflow takes several steps.** The API of n8n cannot make one with the ID of its file, so a command of n8n makes all the new ones of a pass at once.
They are there and off then, and the driver saves and publishes one after the other. In a stress test this went wrong in three ways:

- When the pod stopped in between, every workflow whose turn had not come was in n8n and off. That is neither what n8n had before nor what the file says, and
  it can be the work of a person, so the bridge reported each as cut off and waited for somebody to take a side. After a restart during the first import that
  was every workflow of the repository.
- The workflows that were done by then were reported as cut off too, also those that had been there before. The driver said what became of all of them at its
  end. Without that the bridge knows a workflow that is done only by its content, and n8n adds the fields that a person left out of the file.
- An edit that somebody saved in n8n before the driver got to that workflow was written over, and nobody was told.
- An edit that somebody saved right after the driver was done with a workflow made the whole write count as cut off. The driver said only that somebody had
  been there. Whoever put a new workflow into the archive in that moment got it back, with the version of Git.

**n8n does not let go of most settings.** Its API adds the settings of a save to the ones that the workflow has. Whoever saves the dialog of the settings once
gets some that they never chose, such as `callerPolicy`, and they go to the file. When a commit with them was taken back in Git, n8n kept them, and the bridge
reported an error until somebody wrote values into the file that they did not know.

## Decision

**A new workflow is made in the archive.** The driver takes it out when its turn has come, and saves and publishes it then. The list of the driver does not have
what is archived, so when the pod stops, n8n does not have the other workflows as far as the bridge can see, and the next pass gives them again. A workflow in
the archive cannot be edited. When somebody took one out before its turn and worked on it, the driver leaves it alone, and the bridge reports a conflict.

**A driver says what became of an object as soon as it is done with it,** and the bridge writes that into its ledger while the call goes on. It counts also
when the driver fails later, or when the bridge is stopped. A driver that fails after its last result leaves no object in doubt, and then the pass has the
error. The form of the output is as it was, so a driver that says everything at its end still works.
When somebody was at the workflow right after the driver, the driver says what it left there. The next list shows what they did, as any other edit.
When n8n goes away in the middle of a call, the driver says of the workflows that it had not begun with that nothing was written, and asks n8n for no other one:
with an n8n that hangs, each would have taken half a minute.
A list still counts as a whole or not at all. The ledger is one file, and with many objects it takes longer to write than an object does, so it is written
less often then, and a call takes a tenth longer at most.

**A setting that Git took out and n8n keeps goes back to the file.** The driver leaves it out of what it says of its write, and the bridge finds it in the next
list as a change of n8n. The log names the setting. The ledger keeps the revision at which the driver left the workflow: while n8n still has that one,
nobody worked on the workflow there, and what Git changed meanwhile is no conflict with the setting.

n8n lets go of three settings when they get a certain value: the time zone, the error workflow and the time limit. For the time limit that is the value that this
n8n has by itself, which is -1. Where `EXECUTIONS_TIMEOUT` is set it is another one, and -1 says that the workflow has no limit at all, which nobody asked for.
The driver sees that in the answer, gives the workflow back the limit that it had, and the setting goes back to the file like the others.

## Consequences

- After a stop the one workflow whose turn it was can be reported as cut off, when the stop came between its first step and its last. With thousands of
  workflows, or on a slow volume, there can be some more, which were done a moment before.
- A new workflow costs two more requests, some hundredths of a second. The key of the API needs `workflow:delete` for it, which n8n asks for to take a workflow
  out of the archive.
- A file that is removed in Git before its workflow had its turn leaves a workflow in the archive of n8n.
- Taking a commit back in Git can be followed by a commit of the agent that has the settings that n8n kept. A change of their value in Git works as before.

## Alternatives considered

- **To call the driver once for each object.** Each call starts a process, and for a new workflow the command of n8n, which takes seconds and 330 MB.
- **To take a workflow that is off and otherwise like its file for one that was cut off.** The bridge would have to know what "off" is in n8n, and a person can
  have switched it off.
- **To save and publish in one request.** It makes the time shorter in which a workflow can be cut off, and does nothing for the ones whose turn has not come.
- **To write the value that a setting has when it is not there.** The defaults are not in the API, and change with the version and the settings of n8n.
- **To leave the setting in n8n and only say so in the log.** Git would then say something else than what n8n does, for example who may call the workflow.

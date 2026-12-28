# Write a driver for an application

The [bridge](bridge.md) keeps an application that has its data in a database in step with the files of a Treebind. It knows n8n and Grafana. For any other application it needs a
**driver**, a command that lists the objects of the application, writes them and removes them. What is to be written, and what is a conflict, the bridge works out itself.

This page has a whole driver to start from, what a driver has to keep to, and the command that tries it.

## Is the application one for it?

- **It has objects with an ID that stays,** and that a new object can be given. When the application makes up every ID itself, a file that is new in Git cannot come into it: the
  driver answers with an `error` for an object without a revision, and the rest works.
- **It can list all of them,** over an API or with a command.
- **It says when an object was written,** with a version, a time to the millisecond or an ETag. Without one the driver cannot see that somebody saved a change a
  moment ago, and writes over it.
- **It does not have this already.** Dashboards of Grafana go to Git with its Git Sync, and an application that reads files needs no bridge at all, but
  [a call after a pull](reload-hook.md) at most.

Leave out what another tool manages, such as Terraform or a file that the application reads at its start: not in the list, and with an `error` in `put`. With two tools that write the
same object each undoes what the other one did.

## A driver to start from

This one is for an application that keeps notes and has an API. `GET /notes` gives them in pages, `PUT` and `DELETE` of one take the version of the note in the header `If-Match`, and
refuse when that is not the one that it has.

<!-- tested: driver -->
```python
"""The driver of an application that keeps notes, for the bridge of Treebind."""
import json
import os
import sys
import urllib.error
import urllib.request

URL = os.environ["NOTES_URL"]


def call(method, path, body=None, revision=None):
    """One request. Without a revision, a PUT makes a note that is not there, and refuses one that is."""
    headers = {"Content-Type": "application/json"}
    if method != "GET":
        headers.update({"If-Match": revision} if revision else {"If-None-Match": "*"})
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(URL + path, data, headers, method=method)
    with urllib.request.urlopen(request, timeout=30) as answer:
        return json.loads(answer.read() or "null")


def seen(note):
    return {"id": note["id"], "revision": str(note["version"]), "body": note}


def objects():
    found, page = [], 1
    while page:
        answer = call("GET", f"/notes?page={page}")
        found += [seen(note) for note in answer["notes"]]
        page = answer["next"]
    return found


def put(o):
    # The fields that are not in the file stay as they are.
    before = call("GET", "/notes/" + o["id"]) if o["revision"] else {}
    return {"now": seen(call("PUT", "/notes/" + o["id"], {**before, **o["body"]}, o["revision"]))}


def remove(o):
    call("DELETE", "/notes/" + o["id"], revision=o["revision"])
    return {}


def each(change):
    """Says what became of each object before it goes on with the next."""
    first = True
    print('{"results": [', end="")
    for o in json.load(sys.stdin)["objects"]:
        try:
            result = change(o)
        except urllib.error.HTTPError as error:
            if error.code >= 500:
                # Whether it was written is not known. Without a result, the bridge looks again.
                print(f"{o['id']}: the application says {error.code}", file=sys.stderr)
                continue
            result = {"error": f"the application says {error.code}"}
        print("" if first else ", ", json.dumps({"id": o["id"], **result}), sep="", end="", flush=True)
        first = False
    print("]}")


verb = sys.argv[-1]
if verb == "list":
    json.dump({"objects": objects()}, sys.stdout)
else:
    each({"put": put, "remove": remove}[verb])
```

The settings of the bridge name it, and say what an object is:

<!-- tested: settings -->
```yaml
driver: [python3, /etc/bridge/driver.py]
object:
  id: id
  keep: [title, text]
```

Both files go into the ConfigMap that is mounted at `/etc/bridge`. The container of the bridge needs what runs the driver, here an image with Python, and the bridge gets
there [with an init container](bridge.md#how-it-runs). Address, password and all else that the driver needs it takes from the environment and from the files of the container.

`keep` decides what is in Git. Name what people write, and leave out times, counters, names of people and everything secret.

## What goes in and out

A driver is a command in any language. The bridge runs it once for each call, with a verb as the last argument. It reads JSON from its input and
writes JSON to its output:

| Verb | It reads | It writes |
| :-- | :-- | :-- |
| `list` | Nothing | `{"objects": [{"id", "revision", "edited", "body"}]}` |
| `put` | `{"objects": [{"id", "revision", "body"}]}` | `{"results": [{"id", "now": {"revision", "edited", "body"}, "error"}]}` |
| `remove` | `{"objects": [{"id", "revision"}]}` | `{"results": [{"id", "now", "error"}]}` |

- `id` starts with a letter or a digit and has only letters, digits, `.`, `_` and `-`, at most 128 of them.
- `body` is the object, as the application gives it. The bridge picks the fields itself.
- `revision` is any text that is another one after every write. It is empty in `put` for an object that is to be made.
- `edited` is `true` when the application holds an edit that is not published. It can be left out.
- `now` is the object as the call left it, also when somebody changed it right after that: what they did is in the next list. Leave it out when nothing was
  written. What you leave out of its `body` goes to the file with the next pass, unless the file has changed by then: that is for a field that the application
  keeps although the file no longer has it.
- `error` says why the application does not have the change.

**Write each result as soon as you are done with its object,** and not all of them at the end. The bridge puts it into its ledger a moment later, and then it counts,
also when the driver fails or the pod stops. What became of the other objects the bridge has to find out by itself, and where it cannot it asks a person.

**When it fails,** it ends with a code that is not 0. Nothing of a list is used then. What it writes to its error output is in the log of the bridge, and
the last line is the reason that people see. Write no secret there.

## The rules

The bridge cannot see that one of these is broken, and changes get lost then. [`check`](#try-it) tries most of them:

1. `list` gives every object, or fails. What is missing counts as removed. Read all pages of an API that gives pages.
2. Every write in the application gives the object another revision, also one that brings the old content back, and one that saves an edit without
   publishing it.
3. What a call wrote is in every list after it.
4. `put` and `remove` do not touch an object that is no longer at the revision they were given. They give an `error` for it.
5. An object that is written keeps its ID, and is never gone for a moment: change it, and do not remove it and make it again. One that takes several calls
   to make is not in the list before the last one, where that is possible. When the driver is stopped in between, the bridge then makes it anew.
6. An object that is written keeps the fields that are not in `body`.
7. Each object that it was given has a result. One at which the driver did not even begin, because the application went away, has an `error` and no `now`.
   When the driver cannot tell what became of one, it leaves the result out, and the bridge looks again. Once a result is written, nothing more is done with
   its object.
8. The driver ends by itself. Give each of its requests a time limit, because the bridge does not end a driver that takes long.
9. It leaves no process behind.

## Try it

> **New in `v0.1.0-beta.5`.** The bridge of an earlier release does not have `check`.

`check` uses the driver of the settings as the bridge does, and says which rule it breaks. Run it in the container of the bridge, with an application for tests
in which nobody works at that moment:

```sh
treebind-bridge check
treebind-bridge check one.json two.json
```

Without files it only reads. The two files are two versions of one object that the application does not have. The command makes that object, changes it, tries to
write and to remove it at an old revision, and removes it at the end. Take a file that the bridge wrote, give it another ID, and change something in the second one.

```
ok      a list can be used (objects: 12)
ok      the next list is the same
ok      an object is made, and is in the next list
...
FAILED  an object that has changed since is not written: it was written over
```

It ends with 0 when no rule is broken, and with 1 when one is, so it can be a test of your driver.

It cannot see whether `list` leaves something out every time (1), whether an object is gone for a moment (5), and whether the driver ends when the application
hangs (8). A bridge that runs for the same application takes the object for one that a person made, and commits it and its removal.

## What you can rely on

**A driver goes on working with later versions of the bridge.** Ignore a field of the input that you do not know, because more of them can come. Any other change that a
driver has to follow is named in the release notes as a breaking one.

It has the environment of the container and no input besides the one above. The decisions behind this are in
[ADR 0097](adr/0097-the-bridge-compares-an-application-and-a-directory-with-what-both-last-agreed-on.md),
[ADR 0100](adr/0100-a-driver-is-a-command-that-the-bridge-runs-for-each-call.md),
[ADR 0101](adr/0101-the-bridge-is-a-program-beside-the-application-with-one-endpoint.md) and
[ADR 0117](adr/0117-the-protocol-of-the-drivers-is-the-contract-of-an-adapter.md).


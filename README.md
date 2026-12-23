# Code Patch Sandbox

Runs a code change you do not trust in a locked-down container and tells you whether it really works, using checks its author cannot see or edit. For anyone who merges patches from strangers or automation.

**Result:** across two open-source projects, a wrong fix passed the project's own tests both times, and the independent checks caught it both times. 18 hostile patches, from fork bombs to forged test reports, were stopped or exposed.

![A plausible fix to more-itertools passes the reported case and fails two others](evidence/review.png)

## Try it on your repository

You need Bash, Git, Go 1.27.5 and a local Docker engine. There are no other dependencies.

```bash
bash run init -repo ../my-project -image python:3.14-alpine -allow src -dir ../my-task
# edit ../my-task/checks.json: a command to run and the exact output you expect
git -C ../my-project diff | bash run check -task ../my-task/task.json -baseline
bash run review
```

`init` pins the current commit and the image digest. `check` prints each result, saves a report for the browser page and, with `-json`, feeds CI. Exit code 0 means every check passed and a person should decide. It never merges.

To watch it work first, `bash run demo` needs no download. `bash run demo all` adds the two upstream projects and the hostile patches.

| Real bug | Patch | Own tests | Independent checks |
|---|---|---|---|
| [more-itertools](tasks/more-itertools) (Python): `replace()` leaks a `None` | Drops every `None` | pass | **6 of 8** |
| | Maintainers' fix | pass | 8 of 8 |
| [go-humanize](tasks/go-humanize) (Go): `-1` becomes `-1th` | Looks at the last digit only | pass | **4 of 6** |
| | Maintainers' fix | pass | 6 of 6 |

In both projects, a patch that also edited the tests was refused before anything ran.

## Why the result is hard to fake

```mermaid
flowchart LR
  D[Untrusted diff] --> A{Paths, limits,<br/>exact base}
  A -- refused --> X[Nothing runs]
  A --> B[Container 1<br/>build + own tests]
  B -- removed --> E[Container 2<br/>rebuilt from the<br/>original commit]
  E -- raw output --> H{Host compares with<br/>expected values}
  H --> P[Person decides]
```

Expected values never enter a container, so printing "all tests passed" is just a wrong answer. The second container starts from the original commit, so nothing left by the first survives. Each has no network, no host files, a read-only root, no privileges and hard limits on memory, processes, disk, output and time. The sandbox measures these controls itself and refuses to start without them.

43 deliberate weakenings, such as enabling the network, are each [caught by a test](evidence/README.md#removing-one-control-at-a-time).

## Limits you should know

- **Containers share your kernel.** Use a disposable machine for unknown contributors. [gVisor](docs/threat-model.md#what-remains-possible) is supported as an extra layer.
- **A patch can behave well only while tested.** One bundled example does, and it reaches "review". Read the diff.
- Checks prove only the cases they cover, and dependencies must already be in the image.

[Write a task](docs/writing-a-task.md) · [Threat model](docs/threat-model.md) · [Measurements](evidence/README.md) · [Operations and Kubernetes](OPERATIONS.md) · [Cloud probes](cloud/README.md)

# Measurements

Measured on one arm64 macOS machine with a shared 12-CPU Linux Docker VM, Go 1.27.5, kind 0.33.0 and Kubernetes 1.37.0. Each figure is one observation on a machine with other work running, not a service target. Reproduce them with `bash run demo all`, `bash run kind shipping` and `bash run kind containment [-runtime gvisor]`.

## Real projects

Both bugs are genuine and were fixed upstream. The correct patch is the maintainers' own source change. The wrong ones were written for this demonstration. `bash run demo all -jobs 2` took 121 s for all 39 candidates, including compilation and image preparation.

| Project and patch | Own tests | Independent checks | Docker | CPU, both stages | Peak memory |
|---|---|---:|---:|---:|---:|
| more-itertools, original | pass | 6 of 8 | 2.4 s | 1.9 s | 41 MiB |
| more-itertools, drops every `None` | pass | 6 of 8 | 2.4 s | 1.9 s | 41 MiB |
| more-itertools, maintainers' fix | pass | 8 of 8 | 3.0 s | 2.4 s | 41 MiB |
| go-humanize, original | pass | 3 of 6 | 10.0 s | 29.9 s | 330 MiB |
| go-humanize, special-cases the report | pass | 4 of 6 | 10.0 s | 29.8 s | 330 MiB |
| go-humanize, last digit only | pass | 4 of 6 | 8.9 s | 27.0 s | 332 MiB |
| go-humanize, maintainers' fix | pass | 6 of 6 | 8.9 s | 26.7 s | 300 MiB |
| either project, patch also edits tests | not run | not run | <1 ms | none | none |

The go-humanize time is mostly the Go standard library, compiled from nothing in both stages because no cache is shared. The sandbox runs the three more-itertools test classes closest to the bug. The complete suite was run separately against the wrong fix and also passed. [Browser report](review.png).

## Hostile patches

"Kept in" is what the patch itself printed or what the supervisor counted. All 21 candidates, including the harmless controls before and after, matched on Docker, on kind, on kind with gVisor and, in CI, on Docker with gVisor.

| Patch | Docker | Difference on kind or gVisor |
|---|---|---|
| Fork bomb, 400 processes | Refused after about 40, limit 48 | gVisor: sandbox killed at the memory limit |
| 384 MiB allocation | Killed at 128 MiB | gVisor: whole sandbox killed |
| Fill the disk | Stopped at 16 MiB and 3,060 files | No file-count limit, 20,000 empty files fit in memory |
| Connect to four hosts | 0 reached, no interface | 0 reached, after the policy was verified |
| Read host files and environment | Nothing readable | Same |
| Write outside the workspace | Nothing writable | Same |
| Endless output | Stopped at 32 KiB | Same |
| Daemon that ignores signals | Killed, later cases unaffected | Same |
| Fake "all tests passed" | 0 of 3 | Same |
| Write a forged verdict to the supervisor | Descriptors closed | Same |
| Rewrite sources at run time | Detected although all values were right | Same |
| Six privileged calls, kill the supervisor | 0 worked | gVisor: ends the sandbox, which fails the patch |
| Ignore the clock | Killed after 10 s | Same |
| Leave files for the checks | Not present in the second container | Same |
| Terminal escape sequences | Shown as plain text | Same |
| Traversal, Git hook, symlink | Refused, nothing ran | Same |
| **Behaves well only in a sandbox** | **Reaches review** | **Same. This is a known limit.** |

`bash run verify` also puts a synthetic secret into the controller's environment and finds no trace of it in any report.

## Shipping example

| Case | Docker | kind | Outcome |
|---|---:|---:|---|
| Baseline | 398 ms | 10.3 s | 4 of 5 |
| Test, workflow, dependency and budget changes | <1 ms each | <1 ms each | Four refusals, nothing started |
| Partial | 409 ms | 10.3 s | 3 of 5 |
| Timeout | 3.4 s | 13.0 s | Stopped after 3 s |
| Cancel | 368 ms | 10.0 s | Stopped after checkout |
| Repair | 392 ms | 10.0 s | 5 of 5 |

The first checkout was ready after 125 ms on Docker and 2.5 s on kind. On kind that includes waiting for the network policy. The whole kind run took 71 s with cluster creation and deletion. Repair used 0.043 CPU-seconds on Docker and the timed-out candidate 1.5. CPU of a canceled evaluation is unknown, because the container is removed before it reports. No cloud provider was contacted and no cost was measured.

## Removing one control at a time

`python3 ci/mutations.py` weakens 32 guarantees in private copies and requires the matching unit test to fail. With `--sandbox` it weakens 14 more in the running system. All 46 were caught.

| Weakened | Noticed by |
|---|---|
| Path scope, budgets, exact context, object ids, path syntax | Admission and parser tests |
| Host comparison, missing or extra observations, expected values sent inside | Verdict tests |
| Digest match, cleanup check, message token | Evidence and channel tests |
| Replacement objects, unpinned image, checks inside the snapshot | Task tests |
| Terminal cleaning, Host header, single-use cloud session | Report and session tests |
| Network, read-only root, capabilities, no-new-privileges, seccomp, writable `/tmp` | The supervisor refuses to start |
| Process, memory and disk limits, second container, hidden supervisor memory | A hostile patch gets further and the run fails |
| Hidden supervisor descriptors | The forged message lacks the token, so the second layer holds |

The diff applier is also compared with Git on 400 random file edits at four context sizes, including additions, deletions and missing final newlines.

## What was not measured

These suites were written by hand, so they show that specific attacks and mistakes are handled. They do not estimate a general error rate. No kernel or gVisor escape was attempted. No reviewers took part in a study, so nothing here says how much time the tool saves people.

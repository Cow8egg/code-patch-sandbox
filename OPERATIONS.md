# Operations

## Where to run it

Run the controller from a reviewed checkout against a dedicated local Docker engine. Anyone who can replace the wrapper, the worker, a task file, its checks or the CLI binaries controls the outcome, so keep all of them away from the branch under review. Use a disposable virtual machine for contributors you do not know. The [threat model](docs/threat-model.md) lists each control and what it does not cover.

Host tools read their own ambient configuration. Do not point `DOCKER_HOST` at a shared or remote engine.

The review page binds a random IPv4 loopback port, checks the Host header, accepts reads only and has no launch or merge action. Other local processes can read the report. Everything it shows is untrusted text and is never inserted as HTML. The terminal output replaces control characters.

## Budgets

Limits apply to each stage separately, and two stages run per candidate. Checkout, build cache and temporary files share one memory-backed filesystem that also counts toward the memory limit. Docker rejects a CPU limit above the size of the engine, so the controller lowers it to fit. `-jobs` sets how many candidates run at once, and their budgets add up.

A stage gets `stage_seconds` for launch, checkout and all commands. Each command gets `command_seconds`. Cleanup has its own 40-second deadline, because the original one may have expired.

## Kubernetes

Use kind v0.33.0 and kubectl v1.38.0. Before going offline, cache the node image using the exact digest in [run](run) with `docker pull`. `bash run kind [TASK]` creates a cluster with a random name and a private configuration, a restricted namespace and a deny-all network policy, then deletes it. No existing context is selected. The engine must be able to run privileged kind nodes. The review pods are unprivileged.

Kubernetes has no process limit per pod, so the node gets the task's limit. `bash run kind TASK -runtime gvisor` also downloads a checksum-pinned gVisor release into the node and runs the pods under it. If pods stay pending, compare free CPU and memory with the task's limits. "Too many open files" in the node log means that the machine ran out of inotify instances, usually because several clusters are running.

## When something goes wrong

- **Exit 4, sandbox refused to start** — the message names the missing control. Check for a custom engine configuration that disables seccomp or adds a network.
- **Exit 4, no result** — confirm that Docker runs Linux containers and that the image matches the engine's architecture. Try `bash run demo -case repair`.
- **Exit 3** — export the diff again without color, external drivers or rename detection. A stale base means that the diff was made against another commit. Never route a refused diff to a shell.
- **Command not found** — the image lacks the tool, or a compiled file needs `"exec": true`.
- **Output differs only at the end** — matching is exact, including the final newline.
- **Old report** — the page reads reports once at startup. Files from versions before task files are refused; delete `.review/report.json`.

Interrupting the controller removes the current containers, confirms their absence and removes the temporary image. After a hard kill, list `docker ps -a --filter label=review`, inspect ownership and remove only the matching ids. Then remove the matching `review-local:patch-…` image. For kind, check `kind get clusters` before `kind delete cluster --name NAME --kubeconfig /path/to/private-config`. Never prune the whole engine.

`bash run fetch all` stores upstream snapshots in `.cache`. Delete that directory to fetch them again.

## Continuous integration

GitHub and GitLab use [ci/verify.sh](ci/verify.sh), which downloads a checksum-pinned Go distribution. Three parts run on separate machines on GitHub:

| Part | What it does |
|---|---|
| `verify` | Linters, race-enabled unit tests, supervisor tests in a container, every bundled candidate on Docker, and a search of all reports for a synthetic host secret |
| `mutations` | Removes one control at a time and requires the right test to fail |
| `gvisor` | Installs gVisor on the disposable machine and repeats three tasks under it |

GitLab runs the first two. Both need disposable Linux amd64 workers with Bash, Docker, Python, Git, curl and a C compiler. Keep fork jobs away from private runners, protected variables and deployment identities. CI does not provision cloud resources or run kind.

Release checks use Trivy and Gitleaks on the full history, the index and generated output. No third-party Go modules are used. To scan the worker, reproduce the build context from the assets function in [run](run) and scan the resulting image.

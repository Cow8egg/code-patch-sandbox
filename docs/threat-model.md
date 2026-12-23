# What a hostile patch can and cannot do

The patch author controls every line that runs in the sandbox. The host, the container engine, the task file, the checks and the toolchain image are trusted.

## Forging the verdict

1. **Admission.** The controller parses the diff, checks each path and applies the change to an in-memory copy of the commit. It keeps the digest of that result. A refused diff starts nothing.
2. **Build stage.** A fresh container gets the original snapshot and the diff, rebuilds the tree and must report the same digest. It then runs the build and the project's own tests. This stage never receives the independent checks. The container is removed and its absence is confirmed.
3. **Evaluate stage.** A second container starts from the original snapshot and the diff again. Files left by the first one do not exist here. It runs the independent cases and returns raw output.
4. **Verdict.** The controller compares that output with values that never left the host. Check names stay on the host as well, because a name can give away the answer.

Printing "all tests passed" is therefore just wrong output. Exit codes of the project's own tests are controlled by the patch, so a failure blocks approval and a pass proves nothing.

Inside each container a small supervisor runs as process 1 under the same user id as the patched code. It marks itself non-dumpable, so its memory, descriptors and environment cannot be opened or traced. Commands write to separate pipes. Each message to the host repeats a random token that commands never see. After every command the supervisor kills all other processes, and before every case it restores the drivers. A changed source file or a surviving process fails the check.

## Isolation

| Control | Docker | kind |
|---|---|---|
| Network | none, only loopback | deny-all policy, confirmed from inside before patched code starts |
| Filesystem | read-only root, one tmpfs with size and file-count limits, no host mounts | read-only root, one size-limited memory volume. The number of files is bounded only by memory |
| Identity | user 65532, no capabilities, no-new-privileges | same, restricted namespace, no service account token |
| System calls | engine's default seccomp profile | RuntimeDefault |
| CPU, memory, processes | cgroup limits, no swap | cgroup limits, process limit set on the node |
| Time | per command and per stage, enforced twice | same, plus activeDeadlineSeconds |
| Output | per command, no log file on the host | per command |

Before any patched code runs, the supervisor measures user id, capabilities, no-new-privileges, seccomp, root filesystem and interfaces, and tries to write to common temporary directories. On Kubernetes it connects to the cluster's API address until that fails. It refuses to continue if a control is missing or if a runtime socket, service account token or known credential is present. Images that declare a `VOLUME` are refused, because Docker would back it with an unlimited writable host directory.

The [containment task](../tasks/containment/suite.json) attacks these controls with 18 hostile patches. It exposed three gaps while this version was built:

| Gap | Fix |
|---|---|
| On kind, a new pod could reach the network for about a second before the deny-all policy applied | The supervisor waits until connections fail and otherwise refuses to start |
| Runtimes add writable directories despite a read-only root: `/dev/shm` on Kubernetes, `/tmp` under gVisor | Read-only mounts cover them, and the supervisor checks |
| `/dev/mqueue` was writable, a small store outside the disk limit | The message queue limit is zero |

## What remains possible

- **Behaving well only here.** Code can notice that it is in a sandbox, or misbehave only on inputs that no check covers. The bundled `sandbox-aware` patch does this and reaches "review". Read the diff.
- **A kernel exploit.** Containers share the host kernel. Use a disposable machine for unknown contributors, and prefer gVisor, which puts a user-space kernel in between: `-runtime runsc` on an engine that has it, or `bash run kind containment -runtime gvisor`. gVisor reduces this risk and does not remove it. Its own threads and memory count toward the same limits, so it gets 256 extra processes, and some hostile patches end the whole sandbox instead of one command. That still counts as a failure.
- **Answers already in the repository.** The patched code can read its own snapshot, including the project's tests. Do not reuse published expected values as your only checks.
- **Weak checks.** Passing means that these cases passed. It is not a proof of correctness.
- **Resource use up to the limits.** Several runs at once add up. Side channels such as timing between containers are not addressed.
- **Unusual file names.** The built-in list of protected names is conservative and incomplete. Name your own test and build files in `protect`.

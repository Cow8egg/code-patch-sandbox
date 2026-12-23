# Operating the workbench

## Local trust boundary

Run the controller only from a reviewed checkout against a dedicated local Docker engine. Anyone who can replace the wrapper, worker, tests, Docker configuration or CLI binaries controls this experiment. Keep these files outside the proposed patch. The dashboard binds a random IPv4 loopback port, checks Host, accepts reads only and never offers a launch or merge API. Other local processes can read its synthetic report.

The one-file fixture is a Go template. The host supplies the original, task and approved replacement. There is no shell, mounted repository, Docker socket, dependency installer or credential discovery in the scratch image. Local workers reject common credential variables and mounted service account tokens. Docker proxy variables are explicitly cleared. The controller uses local runtime CLIs, which may have their own ambient configuration. Do not select a remote engine. No arbitrary contribution should ever run in these developer containers.

| Control | Docker | Local Kubernetes |
|---|---|---|
| CPU, RAM | 0.5 CPU, 64 MiB with equal swap cap | 500m and 64 MiB requests and limits |
| Writable checkout | 4 MiB private tmpfs | 4 MiB memory emptyDir, 8 MiB ephemeral storage limit |
| Processes | 32 PID cgroup | kubelet podPidsLimit 32 on the disposable node |
| Clock | 12 s per stage plus independent cleanup | same and activeDeadlineSeconds 12 |
| Worker | UID 65532, read-only root, no capabilities, no privilege escalation | same, RuntimeDefault seccomp, restricted namespace |
| Network | none | deny-all policy, service links and token mount disabled |

Kubernetes policy enforcement depends on the CNI. No packet-level proof is claimed. The host clock also covers launch and log polling. Cleanup gets up to 25 additional seconds per stage. Cgroup, log files, image cache and the cluster's control plane are distinct from the writable checkout. Docker build caches can persist. The process caps do not bound total host resources across simultaneous runs. Run on a disposable worker and limit concurrency externally.

## Kubernetes

Use kind v0.33.0 and kubectl v1.38.0. Before going offline, cache the node using the exact `kindest/node` digest in [run](run) with `docker pull`. Check available CPU and memory before creating a cluster. The wrapper uses a random cluster name, a private config, a restricted namespace and local image loading with pull policy Never. No existing Kubernetes context is selected. Cluster creation requires a trusted local Docker engine able to run privileged kind nodes. The review pods are unprivileged.

## Failures and cleanup

- **Worker deadline** — confirm Docker runs Linux containers of the host architecture, cgroup limits are available and the engine is not overloaded. For Kubernetes, check node image availability and capacity. Reproduce a fast case with `bash run demo -case repair`.
- **Patch refused** — export standard Git text without rename detection, external diff drivers or color. The inspector is intentionally conservative. Never route a refused patch to a shell.
- **No report** — run a successful demo first. The dashboard reads one snapshot at startup. Restart it after a run. Output is written atomically with private permissions. An unsuccessful infrastructure run leaves the previous report unchanged. Use separate `-out` directories for simultaneous runs, including when opening the dashboard.
- **Interruption** — the controller deletes the current worker and checks the corresponding label. The wrapper removes its random image and cluster on exit. After a hard kill, inspect the printed `patch-…` name. For Docker, list only `docker ps -a --filter ancestor=review-local:NAME`, inspect ownership and remove only the matching container ID, then `docker image rm review-local:NAME`. For kind, verify the exact name with `kind get clusters` before `kind delete cluster --name NAME --kubeconfig /path/to/private-config`. Use a disposable config, never a shared one. Never prune the whole engine.

## CI and release review

GitHub and GitLab use [ci/verify.sh](ci/verify.sh), which downloads a checksum-pinned Go distribution. Both need isolated disposable Linux amd64 workers with Bash, Docker, Python, Git, curl and a C compiler. Keep fork jobs away from private runners, protected variables and deployment identities. CI does not provision cloud resources or run kind. The release checks use Trivy and Gitleaks, including a full-history checkout, the staged index and generated output. Run them from a full clone. No patch data is uploaded as a workflow artifact.

The Docker build context is assembled in a private temporary directory. To scan the worker independently, reproduce the two-file context in [run](run), scan the resulting local tag with Trivy for vulnerabilities and secrets, and inspect its history. No third-party Go module dependencies are used.

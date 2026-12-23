# Optional paid smoke tests

Only the local worker and offline contracts were tested. Neither provider was contacted. The explicit flag below opts in to charges in existing dedicated infrastructure. Keep these probes off ordinary CI. No bundled demonstration invokes a cloud CLI.

The [probe controller](../probe.go) sends the baseline and correct repair of the bundled [shipping task](../tasks/shipping/task.json) through separate build and evaluate sessions, four fresh allocations total. They use the same request format, admission, digests, signed replies and host-side comparison as a local run. Provider replies stay in memory. The terminal prints synthetic resource handles, verdicts and elapsed milliseconds. The probe takes no other patch, and the HTTP session accepts only the fixed template renderer, so it cannot become a remote command endpoint. Record the provider billing export separately, including idle capacity.

Use Python 3.11+ and a trusted reviewed image built for the target Linux architecture. Copy only the Dockerfile and the static worker and render binaries to a private build directory, as in the assets function of [run](../run). Set GOARCH=amd64 for amd64 nodes. Scan the result before publishing through a protected registry pipeline, then record its immutable digest. Separate image-publisher, platform-operator and probe identities. Never put keys in CLI arguments, source files or pod specifications.

## Google Kubernetes Engine

Use [Google's installation and runtime requirements](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/agent-sandbox) and the [SandboxClaim API](https://github.com/kubernetes-sigs/agent-sandbox/blob/main/docs/api.md). Prerequisites include an isolated GKE Standard cluster with gVisor nodes, the v1beta1 controller supporting sandboxTemplateRef and expiring claims, an enforcing CNI, the [dedicated review namespace and deny-all policy](../ci/isolation.yaml), no additive allow policies and a private, trusted kubeconfig. Enforce an image allowlist and namespace resource quotas at admission. Use a short-lived federated identity restricted to this namespace. It needs to read network policies, create/get/watch/delete templates and claims, list/get pods and create pods/exec. This last permission is sensitive. Never share this namespace with other workloads.

From the repository root, set CONFIG to the private config path, CONTEXT to the exact GKE context and IMAGE to a digest-pinned Artifact Registry worker reference.

```bash
bash run cloud --accept-charges gke --config "$CONFIG" --context "$CONTEXT" --image "$IMAGE"
```

[The adapter](probe.py) creates a uniquely labeled SandboxTemplate and SandboxClaim. It checks the resulting runtime class and uses kubectl exec to start the supervisor, with the request on standard input. The claim has an eight-minute expiry. The adapter requests foreground deletion and checks for remaining labeled pods. A timeout during creation can leave a template. Inspect only the printed claim, template and checkout label in the selected namespace after failure. Warm pools are deliberately disabled. Compare provisioned replicas and idle charges separately before introducing one.

## Azure Container Apps

Provision a dedicated [custom session pool](https://learn.microsoft.com/en-us/azure/container-apps/sessions-custom-container) with the reviewed digest, entrypoint /worker, argument serve, HTTP target 8080, a writable temporary directory, disabled egress, no workload credentials, short cooldown, platform resource limits and a capacity cap. Use a pool with no shared clients and the minimum available ready sessions. Verify the deployed digest independently. Configure the Azure CLI for a short-lived workload identity with pool read and Azure ContainerApps Session Executor access only. The adapter expects a bare HTTPS management origin under azurecontainerapps.io supporting the 2025-02-02-preview stopSession endpoint.

```bash
bash run cloud --accept-charges azure --subscription "$SUBSCRIPTION" --group "$GROUP" --pool "$POOL"
```

The adapter resolves the pool through Azure CLI, checks egress configuration and obtains a [dynamic sessions token](https://learn.microsoft.com/en-us/azure/container-apps/sessions-tutorial-nodejs) in memory. It sends a single bounded request to /observe per fresh identifier. Redirects fail. A stop request runs even on HTTP error. Stop acknowledgement does not prove resource destruction. Verify session status and platform charges independently, then retire the dedicated pool when finished. Azure's resource limits and idle charges differ from local Docker. Neither provider probe establishes hostile-code containment.

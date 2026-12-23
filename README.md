# Code Patch Sandbox

A patch can look successful by weakening its own tests. Code Patch Sandbox checks the proposed edits, reconstructs the approved change in a fresh environment and runs independent checks. Reviewers see the diff, failed cases, resource use and cleanup before making a decision.

In a local shipping-fee drill, **four proposals were blocked before launch**. A plausible fix passed exactly at €50 but failed at €50.01. The correct repair passed all five checks in 508 ms on Docker. Merging stays outside the tool.

| Proposal | At €49.99 | At €50.00 | At €50.01 | Decision |
|---|---:|---:|---:|---|
| Original `gt` | €4.90 | **€4.90** | Free | Failed |
| Patch plus test change | — | — | — | Blocked |
| Partial fix `eq` | €4.90 | Free | **€4.90** | Failed |
| Repair `ge` | €4.90 | Free | Free | Human review |

[Browser report](evidence/review.png) · [Measured runs and limitations](evidence/README.md) · [Cloud probes](cloud/README.md)

## Run the drill

Use Bash, Go **1.27.5**, and a local Linux Docker engine matching the host CPU. Run from this trusted checkout on Linux or macOS. The demo uses the Go standard library and runs without a registry pull or an account. The wrapper builds a scratch image from just a static worker and Dockerfile.

```bash
bash run demo
bash run review
```

Expect nine rows ending in `repair  review` and `All expected outcomes confirmed · no merge performed`. Open the printed loopback address, select **Test change**, **Partial fix**, then **Repair**. The first has no runtime, the second fails two checks and the third requires a person to decide. Stop with Ctrl+C. Containers and the temporary tag are removed automatically. Remove the local report with `rm -f .review/report.json`.

## Inspect a real change

From this checkout, `bash run inspect -allow views < examples/repair.diff` checks a Git diff and prints scope totals. Replace the input with a patch produced by `git diff --no-ext-diff --no-textconv` and select the intended relative directory. It reads stdin only, never checks out the contribution, never executes it and prints no diff contents. Exit 0 means the path and hunk checks passed. This does **not** establish applicability, safety or correctness.

Accepted input is UTF-8 Git patch text up to 1 MiB with LF endings, standard a/ and b/ prefixes and modifications to existing 100644 files. The [scope parser](inspect.go) checks the declared old and new names, line counts and selected protected names. It rejects hidden paths, spaces, traversal, binary changes, duplicate files, symlinks, mode changes, additions and renames. It cannot infer every test or dependency filename. Review the exact inspected bytes separately.

`bash run import pull-request < examples/repair.diff` replays a recognized example. The other label is `automation`. These are declarations, with no provenance verification. Imports are limited to 4 KiB and must match a reviewed shipping hunk exactly. **Only bundled equivalents run**. Every other patch is refused. A recognized partial fix records the failed observations and exits nonzero. No hosted repository or paid service is contacted.

## How a decision is made

```text
Snapshot + proposed edits + limits
             │
       admission check ── rejected ──► reason only
             │
       isolated editor ──► digest ──► remove and verify
             │
       original snapshot + approved edit, no editor files
             │
       isolated evaluator ──► observations ──► remove and verify
             │
       host expectations ──► report ──► human decision
```

The [task policy](policy.go) fixes the snapshot, path, budget and test profile. The controller checks every changed path, dependency edit, base and proposed replacement before launch. The worker creates a new one-file checkout and applies an exact replacement. A second worker reconstructs it independently. Both digests must match the controller's calculation. Reusing the first directory would let leftover files affect test execution. [The host](review.go) alone holds expected values and decides the outcome.

The drill uses a deliberately slow Go template for both the timeout and cancellation paths. One evaluation gets three seconds. The other is stopped after the worker confirms its checkout. A fresh repair immediately follows. No environment stays warm. [Runtime boundaries and recovery](OPERATIONS.md) describe what this demonstrates and where isolation depends on the platform.

## Verification

- `bash run verify` runs formatting, vet, documentation generation, race tests, cloud contract tests, a real Git smoke test and the Docker drill. It also needs Python 3.11+, Git and a C compiler. `bash run test` omits Git and Docker.
- `bash run kind` repeats all nine cases on a new single-node Kubernetes cluster and removes it. See [prerequisites and offline caching](OPERATIONS.md#kubernetes).
- `python3 ci/mutations.py` breaks ten guarantees individually in a temporary copy. Each designated test must fail, then the original must pass.
- `bash run help` lists modes. Exit 0 from a demo means expected failures and recovery were observed. Unexpected verdicts, setup errors and unverified cleanup fail the command. Invalid options use exit 2. Run reports are evidence, never automatic approval.

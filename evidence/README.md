# Local measurements

One arm64 macOS machine, Linux Docker VM, Go 1.27.5, kind 0.33.0, Kubernetes 1.37.0. Results below are individual observations, not service targets. Run `time bash run demo` and `time bash run kind` with prerequisites cached. Each run replaces the local report. Preserve them in separate private directories with `-out` to compare.

| Case | Docker elapsed | kind elapsed | Result |
|---|---:|---:|---|
| Baseline | 481 ms | 3,874 ms | 4/5 pass |
| Test, workflow, dependency and budget | <1 ms each | <1 ms each | Four admission refusals, zero starts |
| Partial | 480 ms | 4,004 ms | 3/5 pass |
| Timeout | 3,773 ms | 6,020 ms | 3 s evaluation limit |
| Cancel | 547 ms | 4,036 ms | Stopped after checkout |
| Repair | 508 ms | 5,021 ms | 5/5 pass after cancellation |

**Failure trace.** The original charged €4.90 at 5,000 cents. The candidate that also changed the expected result was refused before either worker started. The equality-only replacement passed 5,000 but charged at 5,001 and 999,999. The inclusive comparison then matched the unchanged host suite. [Full baseline in Chrome](review.png).

One command took 12.081 s through the Docker demo including compilation. The kind run took 53.281 s including provisioning and deletion. Per-case times include creation, observation and removal. First checkout readiness was observed at 205 ms on Docker and 754 ms on kind. The next checkout on the same host took 190 ms and 543 ms. These are first and subsequent starts with local images, measured by polling. They are neither uncached pull times nor warm-pool benchmarks.

The successful repair consumed 0.029064 worker CPU-seconds on Docker and 0.052194 on kind, summing process user and system time from both stages. The timed-out evaluation alone used 1.520947 and 1.519906 CPU-seconds. Canceled worker CPU is unavailable because removal precedes a reply. Orchestration and infrastructure are excluded. Both runs started ten workers and confirmed zero remaining by label. The idle pool had zero instances. No cloud invoice or monetary savings were measured.

One correct repair admitted, zero false rejections among that single positive and four policy violations blocked. This small authored suite cannot estimate general accuracy. Both import labels replayed the same synthetic hunk. No hosted identity or provenance check ran.

## Regression controls

All ten [mutations](../ci/mutations.py) failed their intended tests in isolated copies. The unchanged suite then passed.

| Removed or weakened control | Failing test |
|---|---|
| Resource budget, exact path (two) | TestProtectedBeforeLaunch |
| Git directory prefix | TestScopeAndImports |
| Inclusive threshold | TestHostOracle |
| Cleanup verification, digest match (two) | TestBadEvidence |
| Docker network isolation, service account check (two) | TestRuntimeGuards |
| Fresh checkout requirement | TestFreshCheckout |
| Single-use HTTP session | TestSingleUseSession |

The shell smoke test staged two originals, inspected one allowed edit, added a disallowed test edit and compared both the uncommitted diff and staged original afterward. The files remained unchanged by inspection. Four offline provider tests checked manifest isolation, cleanup after failure, refusal of foreign origins and stop-session handling after a redirect.

## Usability boundary

There were **zero human study participants**. Reviewer time, manual setup time and failed participant tasks are unmeasured. The scripted run required one command plus a second command to serve the report. The automated drill recovered within the same invocation. A future paired study can alternate manual-first and workbench-first order, use equivalent threshold tasks, and record time to a correct decision, failed decisions, recovery actions and leftover environments separately. Machine timings alone say nothing about reviewer productivity.

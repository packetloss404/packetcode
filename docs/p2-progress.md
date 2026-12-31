# P2 implementation and verification

The [product backlog](backlog.md#p2-product-improvements) defines the acceptance
checks. Each batch starts from the clean v0.10.0 candidate, `10a6d94`.
Keep development separate from the staged release and its native records.

| Work | Approach | Verification |
| --- | --- | --- |
| 1 | Isolated Zed, private ACP pipes and loopback replies | Approval, rejection, cancellation, reload and file state |
| 2, 5, 6, 10, 15 | Jobs, workflow and session state, checkpoint limits and remote placement | Save failures, competing writers, receipts, exclusions and no replay |
| 3, 4, 16, 17 | Redacted previews, metadata before dispatch, reasoning and diagnostics | Compare preview and wire requests with local fixtures |
| 7–9 | Review bounded evidence, compare named tests and inspect pinned source | Drift, exclusions, citation ranges, false pass prevention and input budgets |
| 11–13, 18 | Stdio resources, skill catalog, declarative packs and matcher consistency | Opt-in, bounded inputs, explicit denies and failure paths |
| 14, 19, 20 | Runnable workflow examples, terminal events and 404 navigation | Validate templates, exercise terminal input and test focus in Chromium |

For each item, reproduce the issue or inspect its existing contract, implement
the smallest complete user flow, test success and failure, and revisit any
regressions. Review other batches after integration, resolve findings, and
rerun affected checks. Keep paid or account-specific verification separate
from fixture results.

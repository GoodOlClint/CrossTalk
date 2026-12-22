# One compatibility update per run

## Problem and scope

In the [December 22 run](https://github.com/GoodOlClint/CrossTalk/actions/runs/51180029713), the report collected all four harness results, then the bump job waited for one merge before opening the next. The [Claude Code update](https://github.com/GoodOlClint/CrossTalk/pull/387) and [Codex update](https://github.com/GoodOlClint/CrossTalk/pull/388) each changed only `.github/harness-compat.json`. The continuous integration workflow classifies that file as code on both a pull request and a push to `main`.

Keep the existing harness probes, live checks, report, failure issues, model budget, credential separation and release gate. Amend [decision 0029](../decisions/0029-harness-releases-are-re-validated-by-a-scheduled-ci-job-and-the-queue-gate-trusts-the-schema-not-a-version-list.md) in place. The active run must finish before this change merges because the bump job checks the tested revision again before each merge.

## Proposal

1. Use the existing report in `harness-compat.yml`. Build one candidate from current `main` in the protected bump job. Apply each passing, changed version once using a single date in Coordinated Universal Time (UTC). Leave failed, untested and already-current rows unchanged. Reuse the harness allowlist and version checks in `scripts/harness-compat.sh`. Publish nothing on an empty diff. Derive the branch name from the candidate tree so identical reruns can reuse the same branch.
2. Change `scripts/release-build.sh land-bump` to verify the complete proposed record against current main and the report instead of checking one field. Refuse unexpected keys, versions, dates or unrelated changes. Keep the existing repository, branch, base, file list, exact commit and required-check guards. Recheck the tested code and the base record immediately before merge. Fail closed if either changed while waiting.
3. Give `ci-scope` a distinct `record` result only for the exact file alone. Validate the record against its base on Linux and macOS using the existing required job names. Use the shortcut only on pull requests. On pushes to `main` validate the record and run the full suite to preserve release evidence. Reject missing or linked files, invalid data, unknown harnesses, deleted rows and malformed versions or dates. Avoid build, race, vet, formatting, Node setup and remote container work on record-only pull requests. Keep the vulnerability scan, including scheduled scans. Preserve the docs path. Run the full suite for mixed, renamed, unknown or ambiguous changes. Keep workflow triggers unchanged.

## Verification and rollout

Use the existing script tests in `cmd/crosstalk`. First demonstrate the current slow classification and lack of a batch update. Pin multiple passes, partial failure, empty and repeated runs, date stability, invalid input, unrelated edits and a moving base. Test the exact file alone, deletion, rename, a mixed docs change and a mixed code change. Check the real workflow steps and the fast validator with valid and invalid records. Run the full race suite and vulnerability check on the implementation. Have Claude review the branch, then deliver one pull request after the live run. Measure the next generated update without forcing another paid model run.

Revert that pull request to restore serial updates and full testing of the record. Neither the record format nor the deployed binary changes.

## Review disposition

- **Release safety.** The release job checks the tagged commit’s own push run. A fast push after a failed or canceled code run could mask that failure. Keep a full push run for each merged batch. Four changed harnesses would incur one full push run instead of four full pull request runs and four full push runs.
- **Record integrity.** Compare keys with the base record so deletion is distinguishable from a row never added. Preserve the full suite for an unreadable base and fail the data check when the comparison cannot be completed.
- **Midnight and base changes.** Send the same report, date and base commit to generation and verification. Compare with the fetched base again before merging. Refuse any intervening update.
- **Retries.** Reuse a matching branch only after verification. When a later run supersedes a failed batch with a different tree, close its stale pull request during cleanup after the replacement merges. Do not grant the workflow authority to close other branches. Test changed-date and identical retries.
- **Old reports.** Claude identified a stale rerun that could undo a newer version record. A changed candidate now requires the same record at the tested revision and the proposed base. A fresh run can still validate a deliberate upstream rollback. Identical results remain a no-op.

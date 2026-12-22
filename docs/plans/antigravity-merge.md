# Merging standalone Antigravity support

Use the [approved standalone scope](antigravity-research-plan.md), [usability changes](antigravity-usability.md) and [decision 0012](../decisions/0012-antigravity-harness-via-hook-mailbox.md) for [#276](https://github.com/GoodOlClint/CrossTalk/issues/276). This is a proposed merge sequence. Release and automatic permission grants are out of scope.

## Order of work

1. Start from green `main` with [the Go 1.27.5 patch](https://github.com/GoodOlClint/CrossTalk/pull/383). Leave `go.mod`, dependency upgrades and the compatibility workflow’s generated version record out of the feature.
2. Fix [sender retention #382](https://github.com/GoodOlClint/CrossTalk/issues/382) in its own pull request before widening use of mailboxed questions. Reproduce the sender’s `submitted` record followed by a bodyless `mailboxed` outcome. Advance 25 hours, compact and restart. Verify the original deadline and reply route survive, a matching receipt allows cleanup and an expiry notice in `mailboxed`, `delivered` or `confirmed` prevents a second expiry. Keep the tests independent of Antigravity.
3. The Pi fix can proceed in parallel. Take `internal/harness/pi/install.go`, the Pi case of `TestRefreshWithOnlyOnePlugin`, the Pi text in decision 0030 and the spike index, and the [Pi evidence](../spikes/25-pi-live-run.md) and related plan updates. Verify refresh with Pi installed alone, including a changed path, an edited extension and the opt-out. The [Pi compatibility run](https://github.com/GoodOlClint/CrossTalk/actions/runs/50990365714/attempts/2) and recording a passing version are separate checks.
4. Prepare one Antigravity pull request from updated `main`. Bring over only the feature files and hunks. Split the shared refresh test, decision 0030 and spike index according to which change lands first. Keep private captures, review drafts and unrelated work out of the branch. Replace the research plan’s links to the three review drafts with its own section 10 on review disposition. Check all document links against that branch.

## Antigravity review order

- Review receiver admission and mailbox selection first. Count the entire encoded page against 7,000 bytes before marking entries delivered. Verify escaping, notices, repeat delivery, pagination, rejection of oversized arrivals and progress past an oversized historical entry. Keep other harnesses uncapped by this policy.
- Review identity and registration together. Only a verified standalone parent can register, send, collect, reply or change controls. A nested caller can list agents. Check that a refused first call has no registration or journal side effects. Keep hook and marker helpers in `internal/harness/antigravity` until [#274](https://github.com/GoodOlClint/CrossTalk/issues/274) establishes a second use.
- Exercise explicit macOS installation, automatic registration on the first ordinary prompt, five eagerly loaded tools, mailbox discovery, refresh and uninstall. Ship the simulated client, installer tests, user guidance, skill and manifest descriptions with the implementation. Review `nested` and `too_large` guidance alongside `TestSkillCoversStatesAndCodes`. Keep version numbers and marketplace references unchanged.

## Evidence before merge

Run these checks in each clean candidate checkout. The probe check applies only to the Antigravity branch. Require empty formatting output.

```sh
git diff --check origin/main...HEAD
gofmt -l .
go build ./...
go vet ./...
go test -race -timeout 10m ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
python3 -I probes/antigravity/check.py
```

Obtain an independent Claude review of each final branch before opening its pull request. Record each finding and its disposition. Verify the reviewed commit passes the Linux and macOS tests, remote end-to-end test and Go vulnerability scan before merging. Check the resulting run on `main`.

[Spike 27](../spikes/27-antigravity-live-run.md) covers the signed-in global installation, manual approval isolation, idle and mid-turn delivery, replies, cold resume, paging, binary replacement and cleanup on macOS with Antigravity 1.6.2. Repeat affected cases if the split changes behavior. Before release, verify `/fork` isolation and distinguish an interrupted live tool call from the simulated crash test. Document the first-prompt retry, the old address remaining until exit after `/clear` and the misleading reachability flag on older senders.

## Rollback

Revert the feature pull request independently of Pi and sender retention. On opted-in machines, run `crosstalk uninstall antigravity` with the supporting binary before downgrading. Preserve journals and user-managed approvals. Verify the generated plugin is gone and other installed harnesses still work.

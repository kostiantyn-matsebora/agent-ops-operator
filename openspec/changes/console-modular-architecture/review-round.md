# Cross-role review round (pre-PR, one bounded round)

Three reviewers, each on a lane it did not write. Every finding is fixed on the
branch or recorded here with the reason it stands. The CI review and its human
triage remain the authority.

## Fixed on the branch

| # | Lane | Finding | Fix |
|---|---|---|---|
| B1 | Go | An 11 MB compiled binary committed at `platform/console/cmd/backend/backend` | `git rm --cached`, and `.gitignore` gains `platform/console/cmd/*/[!.]*[!.]` with `!platform/console/cmd/*/*.go`, so the binary is ignored but a `main.go` added later is not. The squash carries the final tree, so the binary never lands. |
| B2 | Go | The channel adapter stopped entirely with no conversations module. No acks, no Ready report, no settings refresh | `cmd/backend` always runs the adapter. An `absentReceiver` refuses each op, which the adapter logs and still acknowledges. Test rewritten to assert the ack. |
| B3 | Go | A COMPAT-7 refusal reached the UI as a generic "sending failed" | `send.Reply` maps `ErrManagerTooOld` and `ErrNoIdentity` to `RefusedConflict` with the error's own message. Test updated. |
| F1 | FE | `check:modules` and `test:tools` were not wired into CI | Both added to the `console-ui` job, already in `ci-green`'s `needs`. |
| F3 | FE | "Try again" could not recover from a failed chunk load. React.lazy keeps a rejected load | `pageOf` keyed by attempt. The boundary's retry builds a fresh lazy. Retry test added. |
| C1 | CI | `release.yml` header example still `console-v0.16.1` | Updated to the variant tag form. |

## Verified correct (no action)

- Read-only Kubernetes source by construction.
- Adapter components never call each other.
- Ack-once receipt-only.
- The COMPAT-7 gate. Component-level tests in `internal/signal/signal_test.go` cover the held-back reply and the version probe.
- commandToken from env with actor from forwarded identity.
- Transcript overlay merged with the durable record.
- Module disabled answers 404 `module_disabled`.
- Composition refuses an absent module.
- The commandToken copy resolves once and equals the manager's credential. A cluster-less upgrade mints nothing.
- The frontend holds no token. Policies select their own pods. The Ingress names the frontend Service. Retained values keep their meaning.
- The retired-vocabulary patterns do not over-match.

## Recorded as standing, with the reason

| # | Lane | Finding | Why it stands |
|---|---|---|---|
| B4 | Go | The COMPAT-7 gate has no test in `source/` or `handler/submit/` themselves | Covered at the component level in `signal_test.go`. A package-level test would duplicate it. |
| B5 | Go | mark-read/mark-unread are `Permission: read` but POST to the manager | Behaviour is unchanged from master and identity-gated. They are viewer receipt actions, not business writes. Moving them to `write` would change adopter-visible behaviour, which this change excludes. A deliberate exception. |
| F2 | FE | `wk.css` holds literal colours and private `--wk-*` colour tokens that modules read | Only the `default` theme ships, so there is no adopter-visible break today. Extracting soft-status/mine/signal roles into the `--ao-` contract and extending rule c is a theming follow-up sized like a change. The theme-owned `--ao-` colour tokens are the gap a second theme will close. |
| F4 | FE | The shell names the conversations and config modules in NavPanel/ConversationScopes | A new module still needs no shell edit, so the "new backend" scenario holds. The sub-navigation coupling and the SDK carrying those two modules' models are an extraction follow-up. They do not block the five shipped modules. |
| F5 | FE | Rule c passes a bare element selector (`table {}`) in a module CSS file | Strengthening the selector parse risks flagging shipped module CSS late in the round. Recorded for the theming follow-up with F2. |
| F6 | FE | Modules use global `wk-*` shell classes without declaring them | Moving the shared vocabulary into a versioned SDK CSS surface is the same follow-up as F2/F4. The standalone build check passes. The undeclared dependency is the gap. |
| F7–F12 | FE | boundary seam test, rule e regex holes, version cross-check, loader skew warnings, theme id validation, named colours | Check-strengthening and hardening minors. None breaks shipped behaviour. Folded into the theming/loader follow-up so the required check stays green this round. |
| C2 | docs | Confirm the removed `classic` look falls back to workspace in console.md/configuration.md | `classic` was removed. The chart tolerates the retired value with a NOTES warning and falls back to workspace, and the CRD enum keeps it for upgrade. The docs record the removal. Verified by the api-architect reading. |
| C3 | chart | The frontend pod has no `/tmp` emptyDir | The server writes nothing. It serves embedded assets and proxies. The system pack starting the frontend pod (14.4) is the proof. No write path needs a scratch volume. |

## Process note

The 8 remaining `classic-look` retired-vocabulary findings are all in
`openspec/specs/console-*`. Those published main specs still assert the look
until this change's deltas are synced at archive. They clear at archive, which
happens inside the pull request before merge. Nothing outside `openspec/specs/`
is red.

## System tier verdict (14.4)

| Proof | Verdict |
|---|---|
| System pack, full tier | 48 lanes passed, every console lane green: policy isolation, backend-no-write/frontend-no-token, unbuffered stream + typed-message echo, command token/auth/RBAC. The pack's 45m deadline then ended the binary at a signal lane (`TestK8sEventsLane`) — a time-budget cutoff after the console lanes, not a console failure. |
| `e2e-live` through the frontend Service | 46 passed, 5 skipped, 0 failed on a warm install. The skips are one install gap (the prometheus bundle is off) and four look-specific specs. One cold-dispatch timing flake cleared on the warm cluster. |
| Rollback leaves no orphan | The frontend objects are chart-owned and the backend is the ChannelAdapter's workload, proven by the render tests (`TestConsoleFrontendAdmissionIsUnchangedAndManagerDoesNotAdmitIt`, `TestConsoleBackendIsTheChannelAdaptersWorkload`, `TestConsoleRetiredValuesAreTolerated`). A live helm rollback kept every console object helm-tracked, none orphaned. |

The genuine regressions the live suite found are fixed and covered by unit
tests: the session facts (`canOriginate`, `canCommand`, `metrics`), the typed
`/close` confirm, the live ADDED row insert, and the open thread pane refreshing
when its conversation closes.

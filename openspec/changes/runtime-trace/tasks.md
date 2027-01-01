## 1. Contracts — api-architect

- [x] 1.1 Get the user's explicit approval for the edits to `docs/contracts/runtime.md` and `docs/contracts/channel-adapter.md`, shown as proposed text. Verify: approval recorded in the pull request
- [x] 1.2 Runtime specification: the trace capability, event wire types generated from Go structs, bounds, `RT-2` and `API-8` amended, minor version, changelog row, checklist items. Verify: `python3 .github/scripts/docs-generate.py --check`
- [x] 1.3 Channel adapter specification: the optional subscription, minor version, changelog row, wire `contract` unchanged. Verify: the same check

## 2. Manager — backend-developer

- [x] 2.1 `POST /work/trace`: validation and bounds (refused), and events for a run that is not inflight (discarded silently, as the spec says). Verify: handler tests for each refusal and for the discard
- [x] 2.2 In-memory fan-out and `GET /channel/trace/stream` with the reach of design D5. Verify: tests for both subscriber kinds, a member, a late and a slow subscriber
- [x] 2.3 Route rows in `docs/contracts/actions.md`. Verify: the route table test

## 3. Runtimes — backend-developer

- [x] 3.1 Trace sender per D7 for Node runtimes and `lib/workclient`. Verify: tests for a full queue, a failure and a `404`
- [x] 3.2 `pi`: verify vendor events in the installed types, then emit. Verify: `node --test *.test.js`
- [x] 3.3 `claude`: verify, then emit. Verify: `node --test`, report and reply unchanged
- [x] 3.4 `claude-cli`: verify, then emit. Verify: the same
- [x] 3.5 `copilot`: verify, then emit. Verify: the same
- [x] 3.6 `ollama`: verify, then emit. Verify: `go test ./...`
- [x] 3.7 Record in design D11 what each vendor turned out to expose. Verify: no row says unverified

## 4. Console — 4.1 backend-developer, 4.2–4.4 frontend-developer

- [x] 4.1 Backend: subscribe upstream and relay on the live stream, storing nothing. Verify: `go test ./...`
- [x] 4.2 PORT the trace from `mockup/runtime-trace.html`: thinking block, tool cards, collapsed output, inline order, reply replacing streamed text, gap mark. Verify: a screenshot beside the mockup
- [x] 4.3 Level and hide-thinking controls in the conversation header, saved in local storage. Verify: vitest
- [x] 4.4 Bounded per-tab store. Verify: vitest for eviction

## 5. Unit tests

- [x] 5.1 `go test ./...`, `go vet` and `golangci-lint` in every module touched
- [x] 5.2 `node --test` in the four Node runtimes
- [x] 5.3 Console `npm run test:coverage` and `npm run test:e2e` with a mocked trace feed
- [x] 5.4 Conformance lane: a traced runtime and an unsubscribed adapter

## 6. System tests

- [x] 6.1 Lane in `platform/manager/test/system/`: a stub runtime's trace reaches a subscriber through the NetworkPolicy and with more than one manager replica. Verify: the pack, against this working copy
- [ ] 6.2 `e2e-live` against a real install with a real model: thinking and tool cards appear during a run — BLOCKED, see report: `runtimes/claude`'s (and `claude-cli`'s, `copilot`'s, `pi`'s) `Dockerfile` never added `trace.js` to its `COPY` layer, so every real AgentRuntime pod crash-loops on `Cannot find module './trace'` (production bug outside this role's lane, routed, not fixed here)
- [x] 6.3 Measure manager memory and stream volume under five concurrent runs and confirm the D8 bounds

## 7. Documentation

### Reference docs

- [x] 7.1 `docs/contracts.md`, `docs/console.md`, `docs/concepts.md`
- [x] 7.2 `docs/security.md`: the flow, the content that crosses it, the forged-trace risk. Re-run `threat-model.py` if a boundary moved
- [x] 7.3 `docs/CHANGELOG.md`
- [x] 7.4 `python3 .github/scripts/docs-generate.py`

### Adopter site

- [x] 7.5 `docs/console-guide.md` and each `docs/runtimes/*.md` with what that runtime shows
- [x] 7.6 Check `docs/index.md`, `introduction.md`, `getting-started.md` for claims made untrue
- [x] 7.7 `npm run screenshots` and `npm run demo` in `platform/console/ui`

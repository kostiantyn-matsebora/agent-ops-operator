## Gotchas

| Gotcha | Fix |
|---|---|
| RBAC `resources:` must be lowercase plurals | wrong case breaks the informer silently |
| SSH deploy keys need LF-only, trailing newline | build the Secret from base64, never `--from-literal` |
| envtest needs `KUBEBUILDER_ASSETS` | `kubectl auth can-i` needs `--subresource=eviction` for `pods/eviction` |
| Clearing `close-topics` first does nothing | `helm uninstall` FIRST, then clear it, or the namespace hangs `Terminating` |
| A rendered pod isn't a running one | pin env-var NAMES, smoke new workloads |
| `resource-policy: keep` isn't retroactive | annotate BEFORE the release that stops rendering it |
| Helm never upgrades an existing CRD | `kubectl apply -f chart/crds/` on every install, or fields silently prune |
| A tag can publish nothing, silently | check the REGISTRY not the tag, 3 tags per push max |
| One smoke run per tag races | reuse a passed check run, `gh api` check-runs needs `--method GET` |
| Idle `worker_status` looks dead | check the ARTIFACT (PR/branch/comment), never the transcript |
| `gh variable set` can store a wrapped newline | `.strip()` can't reach it — `printf`, verify with `cat -A` |
| A cloud routine's push rules | fresh `change/<name>` only — labels arrive via `/fire`, not `issues` |
| `lookup` is empty without a cluster | generate under `.Release.IsInstall` only, verify with `--dry-run=server` |
| A hand-patched field survives `helm upgrade` | 3-way merge only patches diffs, check the OBJECT |
| Kubelet remembers a pulled image ID forever | push a DERIVED image (extra `LABEL`) |
| Cilium: EPERM not ECONNREFUSED on no endpoint | a rollout race, check endpoint/ReplicaSet age |
| A member-result dedup id built from `conv.Name` | reopens the exact name-reuse hazard `conversation-identity` closes — key it on `conv.ID` in BOTH the fast path (`internal/conversations/handler/workdone.go`'s `routeMemberResult`) and the reconciler backstop (`internal/conversations/handler/reconciler_thread.go`'s `deliverMemberResults`), which must agree on the string or the backstop never recognizes the fast path's append |
| HA config-entry failures log under `config_entries` | parse the domain from the MESSAGE TEXT |
| Telegram's `reply_to_message` never nests | name the addressed form in the menu text |
| Two `getUpdates` consumers, one bot token | 409s — stop the old poller, confirm, then start new |
| Two Telegram components held the same bot token, splitting custody the gateway's own name argued against | consolidate into the gateway — `POST /telegram/call/{method}` relay, one chart-generated shared call token |
| `jetstream.KeyValue.WatchAll`'s `ResumeFromRevision` implies `DeliverLastPerSubject` | it silently collapses every intermediate write to one key's LATEST value — a resumed `Watch` must subscribe to the raw stream directly |
| A KV bucket with `History: 1` keeps nothing to replay after a purge | `History` must exceed 1 on any bucket a resumed `Watch` reads |
| An ordered consumer's reset reuses its ORIGINAL delivery policy | `DeliverNew` is re-resolved at recreation, losing writes in between — start at an explicit sequence (`DeliverByStartSequence`, `LastSeq+1`) |
| A readiness check gated on the one-time import, on EVERY replica, deadlocks an upgrade from kube: the old replicas hold the Lease until a new one is ready, and only the Lease holder imports | gate the import on the ELECTED replica only, a standby is ready once the server is reachable. Verify: `TestNatsReadinessCheckDoesNotWaitForTheImportOnAStandby` |
| A KV bucket and an object store are created with direct gets ON, and any replica may answer one, including a follower that has not applied the write the feed just named | the reconciler read not-found, took it as deleted, and a Signal was stored and never passed over — turn `AllowDirect` off on every stream and reopen the handle. Verify: `TestNoBucketAllowsAReadFromAReplicaThatMayLag` |
| A fold-fed mirror and its own process's just-appended entry race | two sequential `Claim` calls on one `Bus` value over-claimed past a per-invocation cap about 1-in-3 runs, because the stream's fold hadn't caught up to this process's own prior append yet — a STRANGER's stale view only ever delays a claim (design D-2), but a process must fence against its own append, not just a stranger's (`lib/cqrs-command-nats`'s `selfSeq`) |
| A candidate transport library's `Publish(topic, ...)` silently ignored `topic` and used its own internally configured stream name instead | spiked before building on it (design D-3) — found only by testing against a real in-process server, not by reading the library's docs |
| A JetStream stream name forbids dots, and a declared queue name (`in.signal`, `out.<channel>`) has one | relevant only if a transport maps a queue name directly onto a stream name — the append-only log (D-2) puts the queue in the subject, `<queue>.<key>.msg`, which has no such restriction |
| A test harness built with no `cqrs-command.Transport` field panicked the instant a converted endpoint ran, aborting the WHOLE envtest binary instead of failing one test | wire a `cqrs-command/memory` transport into every shared test-server constructor the moment a handler can reach `s.Transport`, before any converted endpoint lands — a nil dependency should fail the ONE test that needs it, never the suite |
| A coordinator verb's cascade can be built at ACCEPT time while its own authorization check is deferred into the task it also builds | an unauthorized Coordinator `close` verb could close live descendants before its own task ever ran and refused them — a scope check gating a cascade must run before ANY of that cascade is enqueued, never after |
| A Helm `{{- define -}}` template's trailing `-}}` trims the leading indent of only its FIRST content line, de-indenting one list item when `rules:` is followed by `{{ include "X" . }}` with no explicit indent | write the rule chunk at column zero and pipe every call site through `\| indent 2`, the pattern `chart/charts/kubernetes/templates/mcp-server.yaml` already uses calling `agentops.runtimeReadRules`/`runtimeWriteRules` (hit in `chart/templates/rbac.yaml`, `split-conversation-namespace`) |
| A value delivered to a `ChannelAdapter`/`SignalAdapter`-driven workload as a literal env var (POD_NAMESPACE, MANAGER_URL, ADAPTER_TOKEN — reconciler-injected constants) and a value delivered through the bound Channel's opaque `spec.config` (displayName, writeEnabled, metricsUrl — adopter-set, read live) are TWO DIFFERENT DELIVERY MECHANISMS, and `adapters.md`'s "a ChannelAdapter CR carries no env" is about the FIRST kind only | `CONVERSATION_NAMESPACE` first shipped through `spec.config`, assuming no env path existed at all — it belongs beside `POD_NAMESPACE` instead, a protocol constant every adapter already gets, not adopter configuration |
| A runtime pod declares no container port of its own — it only long-polls the manager — so "does a NetworkPolicy admit no ingress to it" has no obvious socket to dial | the egress-proxy sidecar's own listener (`global.agentops.runtimeDefaults.egressMediation.enabled`, `platform/egress-proxy/proxy.go`, default `:15001`) is the one socket inside the pod bound wider than loopback, mediating the agent's own OUTBOUND calls — probing it from another namespace is what tells a policy DROP apart from "nothing is listening here anyway" (`split-conversation-namespace`, `platform/manager/test/system/namespace_split_test.go`) |
| `ProbeDue` let the storage breaker's one canary pod through, but nothing ever closed the breaker from that attempt's OWN success — only a run reporting `continued` did, and a brand-new conversation's first-ever pod has nothing to continue, so it reports `new` and the breaker stayed open for every later, unrelated conversation regardless of whether storage had actually recovered (#567) | `storagebreaker.Breaker.Probing`/`.ConfirmProbe` name the one conversation `ProbeDue` let through, so ITS pod reaching `Running` — read in `internal/conversations/handler/reconciler_pod.go`'s `recordPodStarted` check — closes the breaker directly, without waiting on any run's continuity report. Verify: `TestCanaryPodStartClosesTheBreaker` |
| The console's SSE live stream sat on a stale "Working" through the Ingress while the run had finished, yet a port-forward straight to the frontend Service streamed fine — ingress-nginx buffers a proxied response by DEFAULT, so events piled up behind the proxy and only a snapshot refetch (switching conversations) corrected the view | the console Ingress sets `nginx.ingress.kubernetes.io/proxy-buffering: "off"` plus `proxy-read-timeout`/`proxy-send-timeout` `3600` (adopter annotations win), beside the frontend nginx's own `/api/` `proxy_buffering off`. A browser already on a buffered connection keeps it until it reconnects. Verify: `TestConsoleIngressDisablesProxyBufferingForTheLiveStream` |

### Wiring, review and CI mechanics

| Fact | Fix |
|---|---|
| A bundle ships wiring only behind an OFF-by-default flag, values-only refs | `wiringMode` picks the rendered OBJECT, never eligibility |
| `claude -p` on a bare runner runs at DEFAULT effort (198s vs 18s) | always set `--model`/`--effort` |
| A `workflow_dispatch` run's checks never reach the merge box (#131) | fan out via Actions matrix, push via deploy key |
| `apt-get upgrade` in a cached layer patches nothing | every Dockerfile reads a CI-dated `ARG APT_REFRESH` |
| A `pull_request` run's `base.sha` freezes at opening | diff `origin/<base>...<head>`, `fetch-depth: 0` |
| `t.Run` does NOT lower Sonar's `go:S3776` (closure charges the enclosing fn) | extract to a separate named top-level function |

### The testing station

| Gotcha | Fix |
|---|---|
| A station returned to `testing` by a new head waited forever: the fire record was permanent, so `fire()` read "a session is at work" from a session that ended a day earlier, and the fixing loop waited behind it (#547) | a session is at work from its fire comment until its next round marker (`conveyor.testing_session_at_work`). `testing-station.py begin` sends `restart` when a round has ended, and caps a station whose rounds are spent instead of leaving it at `testing` |
| A tier that ran but left no coverage file reads as "0 lines changed" and passes | no data is `collection_failed`, never a pass |
| A stub-runtime run proves plumbing only | an agent-facing diff needs a real-model run, and without one no tier passes |
| The tester's model equal to the author's tests the author's beliefs | `testing-station.py models` exits 5 on equal or unset |
| A cloud session never sees `CLAUDE_CODE_OAUTH_TOKEN`, though the environment sets it: the platform owns that name for its own login | store the credential as `AGENTOPS_REAL_MODEL_TOKEN`, and map it for the test process only |
| An image build in a cloud session hangs at `npm ci` and dies with `Exit handler never called`: the sandbox re-signs HTTPS with a CA the host trusts and a build container does not (a bridge container reaches the network directly, the loopback proxy is irrelevant) | `SYSTEM_BUILD_CA=<host bundle>` makes the pack bake it into local copies of the base images (`buildca.go`) |
| A cloud session's pods all fail with runc `oom_score_adj: Permission denied`: kubelet gives the pause sandbox a negative score, and lowering one needs `CAP_SYS_RESOURCE`, which the sandbox withholds | `SYSTEM_K3S_OOM_FIX=1` (ON BY DEFAULT in a cloud session, `CLAUDE_CODE_REMOTE`, though an explicit value wins) mounts a containerd drop-in (`restrict_oom_score_adj = true`) as a DIRECTORY (a single-file mount breaks `k3d kubeconfig get` with `mkdirat ... file exists`). The system pack then runs in the session. Never dispatch it to CI |
| A passed round's carry-to-fix dispatch (`cmd_judge` in `testing-station.py`) called `gh workflow run` with no `--ref`, which resolves the repository's default branch through GraphQL — refused in a cloud session's sandbox, same as `gh pr view`/`gh issue view`. The caught-and-reported fallback told a person to run the identical command by hand, which hit the same wall in another cloud session, and the 15-minute sweep never retries this carry at all, so a passed round could stall for days (#571) | resolve the default branch over REST first (`conveyor_io.default_branch`, `gh api repos/{repo} --jq .default_branch`) and pass it as `--ref` explicitly, on both the dispatch and the fallback message |
| The pack's coverage collection failed every full run with `stop the manager: context deadline exceeded` | the harness's one context had a 30-minute SETUP deadline and collection ran on it after an 85-minute pack: it has its own context now |
| `gh pr view`, `gh issue view`, `gh issue edit` and `gh issue comment` fail in a cloud session with HTTP 403 | they are GraphQL, and the sandbox refuses it: the testing station and `conveyor-state.py` use `gh api` REST routes |
| `k3d cluster create` times out on a cloud session: its host is cgroup v1, and k3s's kubelet refuses to start on one | `--kubelet-arg=fail-cgroupv1=false@server:0` in the pack's create call |
| The e2e-live specs run against an UNinstrumented console | browser coverage comes from the mocked suite (`npm run test:e2e:coverage`) only |
| A bare `node --test` in `runtimes/pi` (no explicit file list) hangs forever in this sandbox, deterministically right after `runtime.test.js`'s own child process exits: process-isolated concurrency leaves the orchestrating `node --test` idle in `epoll_wait` with zero children, and it never dispatches the files still unrun (`tools.test.js`, `vocabulary.test.js`) or prints a summary. CI never runs this suite at all (`node-runtimes`'s matrix is `[claude, copilot]` only, and `review-build.sh` has no recipe for `runtimes/pi`), so only a session's own local run ever hits it (#569) | always give `node --test` an explicit file list in `runtimes/pi` — `runtimes/pi/package.json`'s own `test` script now reads `node --test *.test.js`. Typing the coverage recipe by hand still needs the same glob BEFORE any further flags, since one positional file argument turns every token after it into another file, not an option |

### The conveyor loop — one drifted rule per issue, now in `conveyor.py`

| # | Was | Fixed by |
|---|---|---|
| #201 | a session's own `autofix` label was refused, PR left dead | only a WORKFLOW carries a person's grant forward |
| #51 | the carry required `ci` already green — backwards | `success \|\| failure` |
| #220 | a bot-dispatched round died pre-model | `allowed_bots: github-actions` |
| #243 | no `timeout-minutes`, job hung 15h unseen | sized timeout, `cancelled` handled too |
| #243 | fixer's scratch files landed in commits | real paths in the prompt, new files land only if declared |
| #248/254/255 | one rule drifted across ten copies | `conveyor.py`, every state × event tested |
| #259 | guard never heard a resolved thread | guard is archive-only now, a 15m sweep catches it |
| #259 | action checks the branch's own workflow copy vs master's | check out master's, restore after |
| #53 | moving a station LABEL didn't restart the session | explicit `restart_ok` flag |
| — | `run-name:` breaks a `workflow_run.name` match | match `.path` instead |
| #325 | `land`'s self-dispatch (`workflow_dispatch`, always sent as the bot) required a standing grant even when a person placed `conveyor:fix` directly, with none needed | gate on `trigger.label_carried` too, not `trigger.sender.bot` alone |
| #325 | `land-dispatch.py` checked only a finding's own anchor `path`, so a correct fix landed in a second file the finding's own `Where:` line named read as `unaddressed` | accept a patch touching any path the finding's `Where:` line names |
| The coordinator's prompt grew past 128 KiB on a long-lived pull request (every thread is in it), and `claude -p "$prompt"` died with `Argument list too long` before reading, so the review posted nothing and `review-clean` stayed red | pass the prompt on STDIN (`< "$prompt_file"`), never as an argument |

### Replica scaling — chat delivery and rollout races above 1 replica

| Bug | Fix |
|---|---|
| `OpQueue` is in-memory, leader-only | claim lives on the Conversation CR (`durable-chat-ops-broker`) |
| `isLeader()` matched a bare hostname, missing the Lease's uuid suffix | prefix match: `HasPrefix(holder, identity+"_")` |
| A kept-alive connection stays pinned to one replica | `CloseIdleConnections()` on the 503 path |
| A reply could mark `Delivered` with an empty `ThreadID` | skip delivery while empty, mark `owed` |
| `ChannelAdapter` re-applies `spec.image` every reconcile | patch the CR, never the Deployment |
| Hard anti-affinity stalls a same-node rollout | scale the OLD ReplicaSet to 0 |
| The old pod's grace period still blocks scheduling | force-delete it right after |
| The new pod can still lose that scheduling race | force-delete Pending pods of the CURRENT ReplicaSet too |
| ...which also caught an unrelated healthy scale-up | scope the delete to calls that cleared old affinity |
| A fresh ReplicaSet may not list right after patching | retry the list up to 30s |
| `t.Cleanup` after a risky call skips on `t.Fatal` | register `t.Cleanup` BEFORE the risky call |
| Idle conversations hold a GLOBAL slot, starving the next lane | each lane closes its own, waits for `Closed` |
| `port-forward` doesn't survive its pod being deleted | a supervisor goroutine relaunches it |
| A relaunch after a lost pod waited out kubectl's full 30s "never came up" timeout even when the process had already exited ("no endpoints available") within milliseconds, so a 30-40s console rollout under `SYSTEM_REUSE` (#568) cost one or two wasted 30s waits instead of a dozen quick ones | `Forward.start()` races the ready-scan against the process's own exit and fails at once on the latter. `Cluster.Forward`'s first connect retries too, instead of failing outright on a Service still mid-rollout |
| Leader churn stalls a few conversations for whole staleness cycles | widen only that wait to 5m |
| `/channel/ops` 503'd any non-leader unconditionally — a Service pins one connection to one replica for its whole life | non-leader reverse-proxied to the leader (`leaderProxyMiddleware`), refusing only if truly unreachable. A Telegram topic went uncreated 9+ hours before this was measured. That fix is HISTORY for `/channel/ops` alone: its test, `TestChannelOpsProxiesToLeaderWhenReachable`, is RETIRED, and `/channel/ops*` is now the EXCEPTION to the proxy, answering from ANY replica because the command processor made its queue Transport-backed (`invariants.md`). The proxy rows below still describe every OTHER route. The proxy itself is pinned by `TestLeaderProxyForwardsToTheLeaderOnANonLeader` in `internal/foundation/httpmux/` |
| `/activity/stream`'s SSE connection has the same pinning, but the activity log is itself a per-process ring buffer a non-leader's copy never fills | proxy it too, but fall through to LOCAL state when unreachable — a partial activity view beats none, unlike `/channel/ops`. Verify: `TestActivityProxiesToLeaderWhenReachable` |
| Fixing one endpoint at a time (`/channel/ops`, then `/activity*`) was itself the failure | generalized into ONE middleware proxying every route except `/healthz`, each handler keeping its own local fallback |
| The middleware was silently a no-op: the manager's own NetworkPolicy never admitted its own kind, so every non-leader dial was DROPPED with no log anywhere — measured as a 503 every ~35s for 15+ minutes across one stable leader | admit `app.kubernetes.io/name: agentops-manager` in the existing ingress rule on 8080 — a dumb-proxy design needs a traffic pattern (a component calling its own kind) nothing else did, and a NetworkPolicy allow-list is blind to it until told. Verify: `TestEveryWiredFlowIsAllowed` |
| `call-auth.yaml`'s Secret body rendered unconditionally, unlike `adapter-auth.yaml`'s own guard — a cluster-less upgrade (GitOps sync, `helm template --is-upgrade`) minted a fresh `gatewayToken` every run | gate the body on `$existingVal` or a fresh install, matching `adapter-auth.yaml`. Verify: `TestTelegramGatewayTokenRendersNoGeneratedCredentialOnUpgrade` |
| A queue entry rewritten after submit raced a consumer: a claim landing between a submit's create and its second write of `Order` failed the submit with NATS 10071, so an escalation was lost | every queue is an append-only log (D-2): a message is appended once and never modified, a claim, failure and settle are further entries, and no task carries an order or sequence field. Verify: the conformance scenario of 200 submits against a racing consumer |
| A claim-and-acknowledge contract on a PUSH stream stranded ops: a dead connection's claim held an op for the whole lease, and a retained feed with a cursor needed a replay window and render-once bookkeeping | one generic contract for every adapter (D-17): GET reads without changing, ACK hands the message over and starts a per-kind delivery TTL, DONE or FAILED reports it. A read never strands anything, and a failure is final. The console is the receipt-only exception, set by `CHANNEL_RECEIPT_ADAPTERS`, never by code. Verify: `TestChannelOpsStreamADeadConnectionStrandsNothing` |
| Retry owned by the bus AND by the adapter double-delivered: a lease lapse redelivered a message an adapter was still posting | a hand-over queue has one retry owner, the adapter, until the delivery TTL. The bus never redelivers after the acknowledgement and a failure is final, re-derived from conversation state only after the park cool-off |

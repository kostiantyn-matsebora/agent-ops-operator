## 1. Gates before any move — backend-developer

- [x] 1.1 Confirm `channel-output-only` is archived and merged. Verify `openspec/specs/console-adapter/spec.md` on master holds its output-only text, since this change's `console-adapter` delta is written against it.
- [x] 1.2 Spike the npm workspace root above the module directories: the lockfile location, hoisting and a Docker build context that copies only what each image needs. Verify with a throwaway build of both Dockerfile variants and record the result in `design.md`.
- [x] 1.3 Verify that the `ChannelAdapter` reconciler cleans up on a rollback, by pointing a test adapter back to the old image and listing what is left. Record any object the rollback step must delete.
- [x] 1.4 Check whether the manager's import check reads layer names from `layering.json`. If `manager-modulith` has not merged, generalise the check here. Verify the choice is written in `design.md`.

## 2. Build and inventory — deployment-engineer

- [x] 2.1 Add the `Dockerfile.<variant>` rule to `.github/components.sh`: one image per variant named `<component>-<variant>`, no shared-recipe image for a directory with variants, uniqueness asserted. Verify `components.sh images` lists `console-backend` and `console-frontend` and no `console`.
- [x] 2.2 Add `platform/console/Dockerfile.backend` and `Dockerfile.frontend` with a `.dockerignore` beside each, so one copies no `ui/` tree and the other no `.go` file. Verify both build for `linux/amd64` and `linux/arm64` against this working copy's tree.
- [x] 2.3 Update `ci.yml`: drop the UI-before-Go build step and add a node job for the workspace. Verify `release.yml` needs no change by running its tag parser on `console-backend-v1.2.0` and `console-frontend-v1.2.0`.
- [x] 2.4 Add a test for the variant rule in the components test suite, including a name collision. Verify it fails without the rule.

## 3. Layout and layering — backend-developer

- [x] 3.1 Create `platform/console/layering.json` for the console backend: the layers, the five module components, the two adapter components, the BFF core and the allowed edges. Verify it parses with the manager's table format.
- [x] 3.2 Parameterise the import check by root and read the layer names from the table. Verify the manager's own check passes unchanged and a planted violation in the console backend is reported with file, line and rule.
- [x] 3.3 Generate `.claude/rules/layering.md` with one section per root and adapt the three skills. Verify the rule is generated, never typed.

## 4. Console backend core and adapter components — backend-developer

- [x] 4.1 Create `internal/core` (session, identity headers, the module registry and `GET /api/modules`, the live stream, manager clients, feeds) and `cmd/backend`. Verify the backend builds and serves `/healthz`.
- [x] 4.2 Build the read-only Kubernetes source so its method set is `Get`, `List` and `Watch`. Verify with a unit test that asserts the method set, and that no write method compiles.
- [x] 4.3 Create `internal/channel`: read `GET /channel/ops/stream?adapter=console`, acknowledge each op once, tolerate a re-offer, post nothing through the channel contract, and hand ops to `conversations` through its `contract`. Verify with the fake manager that every op type is acknowledged once and `/channel/inbound` is never called.
- [x] 4.4 Create `internal/signal`: post a new conversation and a reply through the console's signal identity, a reply carrying `conversationId`. Propagate the correlation id verbatim and apply no dedup or cooldown. Verify with tests for a new request, a reply and the `409` and `404` replies.
- [x] 4.5 Call the manager's command surface from `conversations` with the `commandToken` and an `actor` taken from the forwarded identity. Verify a write with no forwarded identity is refused `403` and each action is one test.
- [x] 4.6 Enforce that the adapter components do not call each other and each is reached only through its `contract`. Verify the import check fails a planted edge in both directions.

## 5. Backend module components — backend-developer

- [x] 5.1 Move `overview` (including history, shown only when a metrics backend is configured) into `modules/overview` with `contract`, `trigger`, `handler`, `domain`, `source` and `module.go`. Verify the module's tests move unedited and pass, and its routes sit under `/api/overview/`.
- [x] 5.2 Move `queues`, `config` and `topology` the same way. Verify the same for each, and that the topology still builds from the one activity feed.
- [x] 5.3 Move `conversations`, including signal routing, the channel inbox and the transcript overlay. Verify the transcript merges the in-memory overlay with the durable record and the record wins where they differ.
- [x] 5.4 Give each module a composition entry and let `cmd/backend` call only the enabled ones. Verify the module start test composes each module alone and that a call to an absent module is refused instead of panicking.
- [x] 5.5 Serve `GET /api/modules` from the registry. Verify a module with `console.modules.<id>.enabled: false` is absent from the answer.

## 6. Frontend: nginx over the static bundle — backend-developer

- [x] 6.1 Serve the bundle with nginx and `platform/console/nginx.conf`, no Go: the entry page fallback, `404` for a missing hashed asset, long immutable caching for hashed assets, and no caching for the entry page. Verified by running the built image read-only and non-root against a fake backend (D16).
- [x] 6.2 Proxy `/api` to Service `agentops-console-backend` server side, the live stream unbuffered, the identity headers forwarded and no CORS. Verified with the same run: a header reaches the backend with its value, none is invented and `X-Forwarded-Proto` keeps the Ingress's value.
- [x] 6.3 Rename the console backend's workload, Service and account to `agentops-console-backend` (manager `AdapterWorkloadName`, the chart helper, the policies, `lib/selfexclude`, the topology source). Verify with the channels domain test, the console envtest and the chart render tests.
- [x] 6.4 Give the frontend a probe its policy admits: `httpGet /healthz` on 8081, admitted with no `from` as the manager's probe port is. Verify with the render tests.
- [x] 6.5 Retire the legacy `agentops-adapter-<name>` Deployment and Service the rename replaces (reconciler `retireLegacyWorkload`/`deleteOwned`), sparing a same-named object it does not control and doing nothing when the name did not change. Verify with the three `TestRetireLegacyWorkload*` unit tests and `TestConsoleUpgradeRetiresTheLegacyWorkload` (envtest).

## 7. Frontend SDK, shell and loader — frontend-developer

- [x] 7.1 Create the `sdk` package: tokens and theme context, look context, the API client for the console backend only, the session, the live-update subscription and the manifest types. Verify it imports no module and no look, and it is versioned.
- [x] 7.2 Create the `shell` package: login, navigation, the router, the look and theme switch, the module registry and the loader. The shell calls only each manifest's `load()`. Verify a module listed with no manifest is skipped and the browser console names the id and the reason.
- [x] 7.3 Read the module list from `GET /api/modules`. Verify a module the list omits never loads and its chunk is never fetched.
- [x] 7.4 Generalise `boundary.test.ts`: keep its three rules and add the SDK rule and the rule that a module imports only the SDK. Verify with planted violations that each fails and names the file.
- [x] 7.5 Add the standalone module build check: build each UI component alone with the SDK and peers installed, and assert the five extraction rules. Verify a planted violation of each rule fails and names the module and the rule.
- [x] 7.6 Run the end-to-end, screenshot and demo suites from the npm workspace root, `platform/console`, with their scripts intact. Verify `npm run test:e2e`, `npm run screenshots` and `npm run demo` start from that root and find the frontend and the console backend.

## 8. Module UI components — frontend-developer

- [x] 8.1 Move the overview, queues, config and topology pages and the model files only they use into `modules/<id>/ui`, each with a manifest and one npm package. Verify their vitest suites move unedited and pass, and each page renders from the shell.
- [x] 8.2 Move the conversations UI the same way, including the composer, the batch actions, signal routing and the channel inbox. Verify its suites pass and the viewport run passes at every named viewport.
- [x] 8.3 Move what two modules share into the SDK or the shell, and delete it from the old folders. Verify nothing is shared by copying, by a search that finds no duplicate.
- [x] 8.4 Replace the four-column layout requirement with the look-neutral one in the workspace look. Verify the layout tests pass and look at the console at each viewport by screenshot.

## 9. Theming — frontend-developer

- [x] 9.1 Define the theme contract as the semantic tokens in the SDK: brand, accent, a status ramp, surfaces, text, borders, code and graph. Make the current palette the default theme with unchanged values. Verify a unit test lists the tokens and the default theme defines every one.
- [x] 9.2 Add the theme registry and its resolution: `?theme=`, the viewer's stored choice, the install default and the build default, an unregistered name skipped, independent of colour scheme and look. Verify a resolution table test.
- [x] 9.3 Add the check that fails a literal colour or a custom property defined outside the contract in a module. Verify a planted literal and a planted private variable each fail and name the file.
- [x] 9.4 Add the visual test that renders every registered module under every registered theme in both schemes, and a grayscale render of the status ramp. Verify the four statuses separate in grayscale.

## 10. The `classic` look — frontend-developer

- [x] 10.1 Delete `looks/classic`, its pages, its components and the parity tests. Verify the build, the typecheck and every remaining suite pass and no file imports a deleted path.
- [x] 10.2 Keep the look registry with one look and hide the switcher while one is registered. Verify the switcher is absent with one look and appears when a second is registered in a test.
- [x] 10.3 Make a stored choice of `classic` and `?look=classic` fall through the unregistered-look rule and replace the stored value. Verify with the existing resolution tests.

## 11. Chart — deployment-engineer

- [x] 11.1 Point the console's `ChannelAdapter` at the console backend image and keep the `SignalAdapter` `servedBy` it, the `SignalSource` and the `Channel` as they are. Verify the render holds exactly one console backend Deployment and the Service `agentops-console-backend`.
- [x] 11.2 Render the frontend Deployment, the Service `agentops-console`, a floor ServiceAccount with no token mounted, and `console.frontend.replicas`. Verify the render tests and that the pod mounts no token.
- [x] 11.3 Define the frontend's labels once in a helper used by its Deployment, Service and policy. Verify a render test proves each policy selects exactly the pods of its own workload.
- [x] 11.4 Admit the frontend from the release namespace and `consoleFrom`, as today, and admit the console backend only from the frontend. Verify `TestEveryWiredFlowIsAllowed` covers the frontend to console backend edge and the manager's policy is unchanged.
- [x] 11.5 Keep the console backend's read-only Role and add no verb. Verify with a render test that no write verb and no `secrets` access appear.
- [x] 11.6 Point the Ingress at the Service `agentops-console`. Verify the render and that the Ingress names no adapter Service.
- [x] 11.7 Add the values `console.backend.*`, `console.frontend.*`, `console.defaultTheme` and `console.modules.<id>.enabled`, with the failures for an unknown theme or module id. Verify each failure names the accepted values.
- [x] 11.7.1 Keep `console.write.enabled`, `console.signalSourceName` and `console.metrics.url` with their meaning and their defaults, and keep `name`, `channelName`, `port`, `auth` and `ingress`. Verify with a render test that each still reaches the console backend as before, and that a values file setting only retained keys renders what it rendered.
- [x] 11.8 Tolerate `console.defaultLook: classic` with a warning in `NOTES.txt` and fail any other unknown value. Ignore `console.image` and name its replacements in the notes. Verify a render test per case.
- [x] 11.9 Copy the command credential into the console `Channel`'s Secret as `commandToken`. Verify a render test that the copy equals the manager's credential on a fresh install and on an upgrade, and a cluster-less upgrade mints no new value.
- [x] 11.10 Pass `defaultTheme` to the console backend as a key of the `Channel`'s `config` with a `configSchema` property. Verify the session carries it.

## 12. Conformance — testing-specialist

- [x] 12.1 List the console backend binary among the implementations under test and extend the suite's coverage assertion to it, since today it checks only `signals/`. Verify `go test -tags conformance -count=1 ./test/conformance/` runs the channel set and the signal set against it.
- [x] 12.2 Add scenarios for the four obligations: no op re-ingested as a signal, the correlation id propagated verbatim, no dedup or cooldown in the adapter, and receipt-only acknowledgement. Verify each scenario fails against a build that breaks its rule.

## 13. Unit tests

- [x] 13.1 Run `go build ./... && go vet ./... && go test ./...` in `platform/console` and `platform/manager`. Every package passes.
- [x] 13.2 Run `go test -tags conformance -count=1 ./test/conformance/` in `platform/manager`. It passes.
- [x] 13.3 Run the chart render tests and `TestEveryWiredFlowIsAllowed`. They pass.
- [x] 13.4 Run `npm test`, the standalone module build, the boundary test and the theme checks in the workspace. All pass.
- [x] 13.5 Run the mocked browser tier, `npm run test:e2e`, at every named viewport. It passes.
- [x] 13.6 Run `python3 .github/scripts/publication-guard.py --counts`, `python3 .github/scripts/retired-vocabulary-guard.py --counts` and the import check, each as its own call. Each reports no findings.

## 14. System tests

- [x] 14.1 Add a lane in `platform/manager/test/system/` in a cluster that enforces policies. A stray pod does not reach the console backend, and the frontend reaches no manager port.
- [x] 14.2 Add a lane that checks with `kubectl auth can-i` that the console backend's account is denied every write verb on every resource, and the frontend pod has no token.
- [x] 14.3 Add a lane for the stream. A live event arrives unbuffered through the frontend, and a message typed in the console returns to it and confirms the pending one.
- [x] 14.4 Run the system pack and the `e2e-live` suite against a real install through the Service `agentops-console`. Every console view renders from real data and the rollback leaves no object behind.

## 15. Documentation

### 15.1 Reference docs

- [x] 15.1.1 Update `docs/console.md` for the two containers and their components, the module layout and the theme contract, and publish the container and component diagrams through the site's diagram pipeline.
- [x] 15.1.2 Update `docs/concepts.md`, `docs/configuration.md` (the new values, the retired `console.image`), `docs/security.md` (the per-edge identities and policies) and `docs/testing.md`.
- [x] 15.1.3 Add the upgrade entry to `docs/CHANGELOG.md`, newest first: the three changes of behaviour, the retired image and the operator steps.
- [x] 15.1.4 Update `.claude/rules/structure.md` for the variant rule and the console layout, add the terminology row that maps "component" used for a top-level directory built into one image to a C4 container, leaving "component" inside a container (a module's backend or UI component) unchanged, update `CLAUDE.md`'s own "A DIRECTORY IS A COMPONENT" wording to the same top-level-directory scope, and update `invariants.md` where it names the console. Verify `python3 .claude/scripts/rules_compliance.py` passes on each.
- [x] 15.1.5 Add a retired-vocabulary entry for the `agentops-console` image repository string (the frontend Service keeps the bare name, so the pattern must not match it) and the `classic` look, with their replacements. Verify the guard passes.
- [x] 15.1.6 Run `python3 .github/scripts/docs-generate.py` and then `--check`, for the chart values. Both pass.

### 15.2 Adopter site

- [x] 15.2.1 Update the landing page, `docs/introduction.md`, `docs/getting-started.md` and `docs/installation.md` for the two console workloads and the single entry.
- [x] 15.2.2 Update `docs/console-guide.md` for the removed `classic` look, themes and optional modules.
- [x] 15.2.3 Re-run both `npm run screenshots` and `npm run demo` from the npm workspace root, `platform/console`, and check `README.md` against its line budget.
- [x] 15.2.4 At archive, hand-edit the stale `## Purpose` text in `console-adapter`, `console-application`, `console-deployment`, `console-ingress` and `console-chat-layout`. Verify with `openspec validate` after the archive.
- [x] 15.2.5 At archive, rename the scenario titles that the archive tool forces this change to keep. In `console-deployment` "Enabling the console is CRs-only" becomes "Enabling the console renders the CRs and one chart-owned workload". In `console-looks` "A spec runs against both looks" becomes "A spec runs against every registered look". In `console-workspace-look` "A page has the same sections in both looks" becomes "A page has the same sections across registered looks". Verify with a search that finds no "both looks" in `openspec/specs/`.

## 1. API types and snapshot — api-architect

- [x] 1.1 Add `Repositories`, `AgentFile` and `WorkingDir` to `AgentProfileSpec` and `AgentCapabilitySpec` with the entry fields `name`, `url`, `ref`, `auth`, `keepGit`. Verify the CRDs regenerate (`controller-gen object` and `crd`) and `chart/crds/` shows the fields.
- [x] 1.2 Mark `AgentProfileSpec.Repository` deprecated and treat it as a one-entry list. Verify with a unit test that `repository` and `repositories` together are refused by CEL.
- [x] 1.3 Add the CEL rules: unique and safe repo names, `agent` exclusive with `agentFile`, and no `..` or leading `/` in a path. Verify with envtest cases for each refusal.
- [x] 1.4 Add the resolved list, `agentFile` and `workingDir` to the Conversation record and its CRD mapping in both state backends. Verify the conformance suite round-trips them.

## 2. Resolution, snapshot and readiness — backend-developer

- [x] 2.1 Resolve the list in `dispatch.ResolveCapability`: the capability's list replaces the profile's, `repository` counts as one entry, both empty means no checkout. Verify with table tests for every precedence case.
- [x] 2.2 Snapshot the resolved list at conversation creation next to `SnapshotFor`, and make `runtimepod.Build` read the snapshot instead of the live profile for repositories. Verify a profile edit after creation changes nothing for a rebuilt pod, and a reopen reuses the snapshot.
- [x] 2.3 Report a dangling `agentFile.repo` or prompt qualifier, a `workingDir` naming an unknown repo, a `workingDir` with fewer than two repos, and a missing `agentFile.repo` with two or more repos as a `Ready` condition on `Pipeline` and `Coordinator`. Verify each cause in the envtest suite with its reason string.

## 3. The workspace-sync component — backend-developer

- [x] 3.1 Create `platform/workspace-sync` as its own module and image, discovered by `.github/components.sh` as `agentops-workspace-sync`. Verify `components.sh images` and `modules` list it and the multi-arch build is wired.
- [x] 3.2 Implement the manifest read and the layout: one repo is the workspace root, two or more clone to `<name>/`. Verify with tests against local bare repositories for the zero, one and many cases.
- [x] 3.3 Implement credentials without persisting them: `GIT_ASKPASS` or a per-command header for https, a 0600 key file outside `/workspace` with `GIT_SSH_COMMAND` for ssh. Verify no file under the workspace and no git config contains the token or key after a clone.
- [x] 3.4 Implement the re-run rule: completion marker per repo written last, a completed clone is never touched, a partial one is removed and cloned again, `.agentops/` excluded in git, `keepGit: false` removes `.git`. Verify with tests that kill a clone midway and re-run, and that uncommitted edits survive a re-run.
- [x] 3.5 Verify the agent file exists, is regular and stays inside its repository after symlinks. Verify with tests for a missing file, a symlink escape and a directory.
- [x] 3.6 Write the termination message naming the repository and the cause and never an env value. Verify with a test that plants a token in the environment and a failing clone.

## 4. Pod builder and contract — backend-developer

- [x] 4.1 Add the init container with the manifest env var and per-repo `valueFrom` credentials on it only, and mount the workspace at `/workspace`. Verify a pod-spec test asserts no git credential and no `REPO_*` or `GIT_*` variable on the agent container.
- [x] 4.2 Set `WORKSPACE` always and `START_DIR` when `workingDir` is set, and pass `agentFile` as an absolute path in the work unit. Verify with pod-spec and dispatch tests.
- [x] 4.3 Resolve `prompt` and `replyPrompt` against the `agentFile` repo with the `<repo>:<path>` qualifier. Verify with tests for a plain path, a qualified path and a name with a colon.
- [x] 4.4 Add the unmet-clone failure to the start-deadline condition path. Verify an unreachable repository leaves the pod in `Init:Error` and the condition carries the kubelet reason.

## 5. Runtimes stop cloning — backend-developer

- [x] 5.1 Remove the clone, `REPO_URL`, `REPO_REF` and `GIT_*` handling from `runtimes/claude`, `claude-cli` and `copilot`, read `WORKSPACE` and `START_DIR`, and use `agentFile`. Verify `node --test` passes in each, with the git-clone tests replaced by tests that nothing is cloned.
- [x] 5.2 Do the same in `runtimes/pi`. Verify `node --test`.
- [x] 5.3 Do the same in `runtimes/ollama`. Verify `go test ./...`.
- [x] 5.4 Update `test/stubruntime` and the conformance suite for the new contract and drop RT-1 and MGR-5. Verify `go test -tags conformance ./test/conformance/`.

## 6. Chart and release wiring — deployment-engineer

- [x] 6.1 Add the `workspace-sync` image to the chart values and the manager's configuration, and move the runtime bundles to the new tags. Verify the chart render tests pass and `helm template` shows the init image.
- [x] 6.2 Bump the chart major version and the image tags consistently. Verify `python3 .github/scripts/docs-generate.py --check` and the release-docs hook agree.
- [x] 6.3 Add the retired-vocabulary entries named in the design, including the `REPO_URL`, `REPO_REF` and `GIT_*` variables, and update the `says` text of the existing data-home-path term that still states `/data/workspace` never moves. Verify `python3 .github/scripts/retired-vocabulary-guard.py` passes.

## 7. Unit tests

- [x] 7.1 Run `go build ./... && go vet ./... && go test ./...` in `platform/manager` with `KUBEBUILDER_ASSETS` set, and `go test -tags conformance -count=1 ./test/conformance/`.
- [x] 7.2 Run the same Go gates in `platform/workspace-sync` and `runtimes/ollama`, and `node --test` in `runtimes/claude`, `claude-cli`, `copilot` and `pi`.
- [x] 7.3 Run the chart render tests and the script suite touched by the release wiring.

## 8. System tests

- [x] 8.1 Add a lane to `platform/manager/test/system/` that runs a one-repo and a two-repo conversation, asserts the layout at `/workspace` and `/workspace/<name>`, and asserts the agent container holds no git credential. Verify with `go test -tags system -count=1 -timeout 45m -v ./test/system/` against this working copy's tree, or dispatch `system-smoke.yml` on this branch if k3d is unavailable. (No k3d in this remote session: verified by compiling the full `-tags system` suite, `go vet`, `gofmt`, and dispatching `system-smoke.yml` on this branch for the cluster run of record.)
- [x] 8.2 Extend the lane to a failed clone: an unreachable repository reaps the pod with the kubelet reason, and a restart with `persistence.workspace` on keeps uncommitted edits.
- [x] 8.3 Add a real-runtime lane proving an actual agent, not the stub, reads a file from each of two cloned repositories in one conversation. `TestRealRuntimeReadsAcrossMultipleRepositories` (full tier, skipped without `CLAUDE_CODE_OAUTH_TOKEN`), compiled/vetted/`gofmt`-clean in this session, run of record via `system-smoke.yml`'s full tier.

## 9. Documentation

### 9.1 Reference docs

- [ ] 9.1.1 Update `docs/contracts/runtime.md` (RT-1 and MGR-5 gone, `/workspace`, `WORKSPACE`, `START_DIR`, `agentFile`) and `docs/contracts.md`. **Blocked**: `docs/contracts/runtime.md` is a versioned normative spec `.claude/rules/runtime-spec.md` says is never edited without the user's explicit approval, which this automated session cannot obtain — left untouched, flagged to the user. `docs/contracts.md` needs no change (it names no repository/workspace fact).
- [x] 9.1.2 Update `docs/concepts.md` for the repository list, resolution, layout and the path move, and `docs/crds/agent-profile.md` and `docs/crds/agent-capability.md` through their markers.
- [x] 9.1.3 Update `docs/security.md` (the credential is no longer in the agent container), `docs/gotchas.md`, and `docs/CHANGELOG.md` with the breaking change and upgrade steps.
- [x] 9.1.4 Replace the "`/data/workspace` never moves" section of `.claude/rules/terminology.md` and the matching row in `.claude/rules/invariants.md` with one statement that the workspace is `/workspace` and the context volume is `/data/context`, pointing to the `runtime-workspace-persistence` spec for the reason.
- [x] 9.1.5 Re-run `python3 .github/scripts/docs-generate.py` and commit the generated blocks.

### 9.2 Adopter site

- [x] 9.2.1 Update `docs/guides/agent-from-a-repository.md`, `docs/guides/agent-profile.md` and `docs/guides/agent-runtime.md`, including the note that a one-repo prompt does not carry to two repos.
- [x] 9.2.2 Update `docs/runtimes/claude.md`, `claude-cli.md`, `copilot.md`, `ollama.md` and `pi.md`. (Only `pi.md` carried hand-written single-repository prose. The other four needed no change.)
- [x] 9.2.3 Update `docs/installation.md` and `docs/configuration.md` for the new image and the upgrade steps, and `docs/getting-started.md` and the landing page where they show a repository. (Neither `getting-started.md` nor the landing page shows a repository field.)
- [x] 9.2.4 Run `python3 .claude/scripts/rules_compliance.py` over the touched pages, `python3 .github/scripts/publication-guard.py --counts` and `python3 .github/scripts/retired-vocabulary-guard.py --counts`.

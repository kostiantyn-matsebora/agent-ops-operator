# Contributing

Thank you for looking. This project is small and its workflow is unusual enough
that **you cannot infer it from the tree** — so this page states it rather than
assuming a contributor will guess.

Before anything else: the [code of conduct](CODE_OF_CONDUCT.md) applies here,
and a security problem goes to [SECURITY.md](SECURITY.md), never to an issue.

## Start with an issue or a discussion

- **A bug** → an issue, using the bug template. It asks for the chart version,
  the image tags and the condition on the object, because those three are where
  every diagnosis in this repository has actually started.
- **An idea, or a question about whether something fits** →
  [Discussions](https://github.com/kostiantyn-matsebora/agent-ops-operator/discussions).
- **A feature** → an issue, using the feature template. It asks what you are
  trying to do before what you want built: the second is often not the cheapest
  answer to the first.

**A maintainer may hand an issue straight to a session.** An issue labelled
`conveyor:implement` (one station) or `conveyor:run` (the standing instruction
that carries the change through every later station), by somebody with write
access, starts one cloud session. The label is refused from anyone without
write access.

That session proposes a change from what you wrote, implements it on its own
branch and opens a pull request.

The issue gains exactly two automated comments: one linking that session, and
the pointer the promotion leaves as it does for any promoted issue.

That pull request opens UNLABELLED — the session holds no write access of its
own, so it places nothing.

Before the fixing loop, a testing station runs. A session, never CI, runs the
unit, system and e2e tests.

It measures the coverage of the lines the pull request adds or changes against
floors of 90, 70 and 50 percent. A different model writes what is missing.

Where the change alters what a real model does, those tests run against a real
model. A stub run does not count as passing for such a change.

The station gets five rounds of its own, and `conveyor:keep-going` grants five
more.

A pull request is mergeable only once every required check is green, no review
thread is open, no analysis issue is unaddressed and it merges cleanly. The
fixing loop merges the base in, and asks a person about any conflict in
hand-written code.

Where `conveyor:run` authorised it, a workflow reads the issue again once the
pull request opens and carries that instruction forward as `conveyor:fix`, so
the review's findings are fixed without a reply in each thread. After a person
merges, the same instruction is carried forward as `conveyor:archive`, and a
second session archives the change and opens the archive pull request.

**Where the line is** is on the issue and the pull request, as labels that
grant nothing: `station:<implement|testing|fix|merge|archive|done>` on the issue, and
`loop:<running|waiting|stalled|capped|mergeable>` on the pull request.

What it does not change is who decides. The proposal, the pull request and
the review are read by a person, a dispute waits for one, and a person
merges. Nobody has to use it: an issue nobody labels is picked up the ordinary
way.

**Please open one before a large pull request.** This project has strong
opinions about its model — what a `Pipeline` is allowed to carry, where wiring
lives, what the manager may never read — and several of them were arrived at by
building the alternative first. A short conversation is cheaper than a rewrite.

## How a change is proposed here

**This repository plans changes as specifications, in `openspec/`.** Every
non-trivial change is a directory under `openspec/changes/<name>/` holding a
proposal, delta specs, a design note and a task list; when the work is done the
deltas fold into `openspec/specs/` and the change is archived.

That is why the diff on a substantial pull request contains prose as well as
code, and why `openspec/specs/` — not the code — is the answer to "is this
behaviour intended".

You do **not** have to author an openspec change to contribute. The rule of
thumb:

| Your change | What it needs |
|---|---|
| a typo, a broken link, a one-line fix | a pull request, nothing else |
| a bug fix that does not alter documented behaviour | a pull request, and a test |
| anything that changes what a CRD means, what a contract carries, or what the chart grants | an openspec change first — say so in the issue and we will work it out |

If you have the [OpenSpec CLI](https://github.com/Fission-AI/OpenSpec)
installed, `openspec list` shows what is in flight and `openspec show <name>`
prints one. Reading an archived change under `openspec/changes/archive/` is the
fastest way to see the shape.

### One change, one worktree, one branch, one pull request

**Every openspec change is implemented in its own git worktree**, on its own
branch, and lands as a single pull request:

```sh
git worktree add -b change/<name> ../agent-ops-worktrees/<name> origin/master
cd ../agent-ops-worktrees/<name>
```

**A remote session's clone is the other shape of that working copy.** A change
worked in a cloud session checks out `change/<name>` in the session's own clone
and adds no worktree beside it: the clone is already its own HEAD, files and
index, which is the whole of what the worktree rule asks for.

- **The worktree lives OUTSIDE the repository, and that is forced.** The release
  inventory is derived by searching the tree for module manifests and container
  recipes, so a second copy beneath the root reports twice as many components and
  hands CI a doubled matrix — silently, and looking like a new component rather
  than a working copy.
- **The branch is the statement of provenance.** It is named for the change, so
  nothing asks you to type that name again; the pull request template has no
  field for it.
- **The merge is a squash**, so the pull request's TITLE becomes the commit
  subject on `master` and must follow the convention below. A check enforces it,
  because a title is the one field nobody proofreads.
- **`openspec archive` runs inside the pull request**, not after it merges. The
  diff then shows the delta specs folding into `openspec/specs/`, which is the
  part a reviewer of this project should be looking at.

**Why this is stricter than it looks.** Several people and sessions work this
repository at once, and while they shared one checkout it cost work twice: a
branch collision that had to be cherry-picked back, and a `git clean` that
deleted somebody else's entire unstaged change directory. A worktree gives each
piece of work its own HEAD and its own files.

`.claude/rules/worktree-delivery.md` is the full rule.

### The roles that implement it

Five role agents live in `.claude/agents/` — `api-architect`,
`backend-developer`, `deployment-engineer`, `frontend-developer`,
`testing-specialist` — each owning a lane of the tree and carrying its own
review bar.

- **A change's tasks file names the fulfilling agent per implementation
  section**, and the apply workflow dispatches each named section to its
  role. The session stays the sole integrator: it verifies, ticks and
  commits.
- **Before the pull request opens, each section's diff is cross-reviewed by
  another role**, one round — findings are fixed or recorded, never dropped.
- **Contract-shaped artifacts** — delta specs touching a CRD field, an
  adapter contract or an HTTP endpoint — are drafted by `api-architect` at
  propose and update.
- **The automated review reads with the same bars**: a component's file
  readers hold the routed role's review criteria beside the routed rules,
  taken from the base branch.

None of this changes what a human contributor writes by hand. A tasks file
section without a named agent is simply worked directly.

### The issue that tracks it

Each change has **one** GitHub issue, opened when it is proposed and closed when
it archives, carrying an `opsx:` label saying which phase it is in.

**It is a pointer, never a copy.** The body is generated and links the change
directory and the pull request; the rationale, design, specs and tasks live in
`openspec/changes/<name>/` and are not restated there.

**If you filed an issue that becomes a change, your issue becomes the tracking
issue.** It is not closed in favour of one we wrote — your thread is where the
conversation already is. An issue handed to a session by the `conveyor:implement`
or `conveyor:run` label is promoted in exactly the same way, by the same
script.

## Documentation is part of the change, not a follow-up

**This is the rule most likely to send a pull request back**, so it is stated
here rather than discovered in review.

A change is not finished until every document it made untrue is updated **in
the same pull request**. Both halves, and they are skipped independently:

1. **The reference docs** — [`docs/concepts.md`](docs/concepts.md) for CRD
   semantics, [`docs/contracts.md`](docs/contracts.md) for the HTTP and adapter
   contracts, a bundle page for a subchart, `docs/CHANGELOG.md` for a breaking
   change.
2. **The adopter site** — the landing page, the Introduction, Getting started,
   Installation and the guides under `docs/guides/`. This is the half that gets
   skipped, because a change feels done once the reference is right, and the
   adopter never reads the reference.

`.claude/rules/documentation.md` carries the routing table: what kind of change
goes in which file.

**Some blocks are generated and are never edited in place.** A page's `yaml`
examples come from `<!-- generated: … -->` markers filled by
`.github/scripts/docs-generate.py`; the console screenshots and the landing
recording come from `npm run screenshots` and `npm run demo` in
`platform/console/ui`. Editing the output by hand looks like it worked and is
reverted by the next run. CI fails on a stale one.

## The tree

**One directory per container**, grouped by what that container is at runtime,
and **the path is the published image name**:

```
platform/   manager, console, housekeeping, context-sync, egress-proxy
runtimes/   the client side of the work contract
signals/    push to /signal/inbound
channels/   serve /channel/*
gateways/   speak no agent-ops contract at all

signals/cron  →  agentops-signal-cron       (a plural group lends its singular)
platform/console  →  agentops-console       (a singular group lends nothing)
```

`.github/components.sh` derives that list from the tree, so **moving a directory
renames a published image**. A component's build context is its own directory —
nothing copies across a boundary, and shared code lives inside its consumer
until sharing is a decision somebody makes deliberately.

`.claude/rules/structure.md` is the full map. The rest of `.claude/rules/` is
one topic per file — terminology, wiring, invariants, and the gotchas that were
each paid for in debugging. **Read `invariants.md` before changing manager
behaviour.**

## The manager's layering

The operator is six modules (`wiring`, `signals`, `channels`, `coordination`, `runtimes`, `conversations`) over a kernel and a foundation.

- **Each module has five layers.** They are `contract`, `domain`, `store`, `handler` and `trigger`, plus a root package that composes them.
- **An import goes down or across a contract.** Another module's trigger, handler, store and domain are private.
- **`platform/manager/layering.json` is the one table.** A new package goes into it in the same change, never into a baseline, because there is none.
- **`.claude/rules/layering.md` says where code goes.** `docs/testing.md` describes the three checks that hold it.

## Build and test

Every module is its own Go module with standard-library-only dependencies,
except the operator. From the repository root:

```sh
# every module, discovered rather than listed — the same answer CI's matrix gets
for m in $(.github/components.sh modules | jq -r '.[]'); do
  (cd "$m" && go build ./... && go vet ./... && go test ./...)
done
```

**The Go gate judges the lines your change adds or touches**, not the whole
tree, which predates it. One config, `.golangci.yml`, for every module, and
`.claude/rules/go.md` holds the reasoning:

```sh
# from a module, before pushing — the same ratchet CI applies
golangci-lint run --config ../../.golangci.yml --new-from-merge-base=origin/master ./...
```

A suppression names its linter and its reason: `//nolint:gosec // fixed argv`.

The operator has one spelling of each gate, in `platform/manager/Makefile`:

| Target | Runs |
|---|---|
| `make -C platform/manager test` | build, vet and the whole suite |
| `make -C platform/manager lint` | the Go gate on the lines you added, against `BASE` (default `origin/master`) |
| `make -C platform/manager layers` | the size check and the import check |

The operator lives in `platform/manager/`:

```sh
cd platform/manager

# after editing api/v1alpha1/ — regenerates deepcopy and the CRDs the chart ships
go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.16.5 object paths=./api/...
go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.16.5 crd paths=./api/... \
  output:crd:artifacts:config=../../chart/crds

# unit tests plus the envtest integration suite against a real API server
KUBEBUILDER_ASSETS=$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.19 \
  use 1.31.x --bin-dir ~/.envtest -p path) go test ./...
```

The console's UI:

```sh
cd platform/console/ui && npm ci && npm test && npm run build
```

The chart:

```sh
helm lint chart/
helm template agent-ops chart/ --set global.demo.enabled=true
```

Two tiers sit above that, behind build tags so the plain `go test ./...` never
starts a cluster ([the tier model](docs/testing.md)):

```sh
cd platform/manager
# contract conformance — every adapter's built binary against a fake manager
go test -tags conformance -count=1 -v ./test/conformance/
# the system pack — k3s under k3d, needs docker, k3d, kubectl and helm
go test -tags system -count=1 -timeout 45m -v ./test/system/
```

On every pull request CI runs the module, operator, UI and chart checks above,
the Go gate on added lines inside the module and `operator-vet-lint` jobs,
plus `kubeconform` over each rendered chart permutation and the two guards
over the published tree, below.

The operator's envtest suite runs in `operator-test`, beside
`operator-vet-lint` rather than after it — `go vet` and `go test` each
compile the module, so there is no standalone `go build ./...` step either.

A console pull request also runs `console-e2e`: a real-browser Playwright
smoke against the built UI bundle, mocked API, no cluster.

Of the two cluster tiers, a pull request meets CONFORMANCE only — no pull
request provisions a cluster.

The cluster smoke gates a release, on the tagged commit before anything is
published, and runs on demand on any branch (`system-smoke.yml`).

The `full` tier — the real agent runtime with a real credential — runs
nightly when master moved and on dispatch (`system-full.yml`), and gates
nothing. It also runs `e2e-live`, the console's real-browser suite, against
that same run's own cluster, after the pack's own assertions pass.

`platform/manager/` and `runtimes/ollama/` need Go 1.25. The others declare
1.23 and build under either. Every image is built with `golang:1.27`, because
the toolchain that builds a binary is the standard library it ships.

### The image scan

Every image CI builds is scanned with Trivy in the same
job — `.github/actions/trivy-scan`, called from the `images` matrix — and the
findings land in the repository's **Security → Code scanning** tab under
`trivy-<component>`.

**What fails your pull request:** a CRITICAL or HIGH finding **with a fixed
version available**. The job log names the package, the installed version and
the version that fixes it, so the fix is nearly always a bump — a base image, a
Go dependency, an npm package.

**A finding on a Debian package whose fix the base already ships needs no
bump at all.** The apt layer of every image that runs `apt-get` is rebuilt
once a day — the workflows pass the date as the `APT_REFRESH` build argument,
and the layer's `apt-get upgrade` picks the fix up. A scan that names a fixed
version Debian has published means the layer was cached before it existed:
the next day's build resolves it, and a change to that `RUN` line forces it
today. An `apt-get upgrade` in a cached layer runs nothing, which is what the
argument exists for.

**What does not:** a finding with no fix released (`ignore-unfixed`). An
unfixable upstream CVE is information, not a task, and a gate that cannot be
made green is one somebody switches off. Severity below HIGH is not gated.

**A fixable finding you cannot act on now** is excepted in `.trivyignore`, one
CVE per line, with the reason and an expiry: `CVE-2026-12345 exp:2026-10-31`.
An expired entry stops suppressing its finding — Trivy honours the date itself.
Never loosen the severity threshold or exempt a component; that changes what
is checked everywhere in order to permit one thing.

**A pull request from a fork** runs the gate and skips the upload: its token
cannot write security events, and the gate is the half that protects the merge.

**The published images are re-scanned weekly** by `image-scan.yml`, against a
newer database and with nothing changed here. It reports under
`trivy-published-<component>`, then fails on the same fixable CRITICAL/HIGH
the pull-request gate fails on, so the README's published-images badge goes
red. The fix is a re-release of the image it names — a component tag, three
per push at most.

### Code analysis

Every component a pull request touches — and every component a push to
`master` touches, which is what sets each project's baseline — is analysed by
SonarCloud under its own project, named for the image it publishes
(`agentops-<component>`). The
analysis is the LAST STEP of the job that built and tested the component —
`operator-test`, `modules (<path>)`, `node-runtimes (<runtime>)` — through
`.github/actions/sonar-scan`, so it reads the coverage profile from where the
tests left it and no suite runs twice. The dashboards are the organisation's
page on [sonarcloud.io](https://sonarcloud.io/), one project per component.

**One project is not a component: `agentops-scripts`**, the workflow's own
scripts under `.github/scripts/`. The `scripts` job runs their suite
(`.github/tests/run.sh`), collects Python coverage in every process the
suite spawns, and analyses them the same way — named explicitly at that one
call, because `components.sh` lists what publishes an image and the scripts
publish none. It runs when the scripts, their tests or the hooks they
exercise change, and on every path that rebuilds everything.

**IT IS THE ONE PROJECT NOT ASSIGNED TO THE `agentops` GATE.** Tooling, never
a delivered artifact — no image, no chart, nothing `components.sh` or a
release tag names — assigned instead to `agentops-unenforced`: created empty
by `sonar-provision.sh --gate` and kept that way, never synced with
conditions the way `agentops` is. The scan still runs and still posts real
findings to the pull request; none of them can block a merge. Every other
project stays on `agentops`.

**What fails your pull request:** the scanner not running or not submitting,
AND the quality gate's verdict on the submitted analysis. The scan step waits
on the gate (`sonar.qualitygate.wait`) and fails the component's job on
`ERROR`, which reports through `ci-green` like every gate. It was measured
before it was required — the first change that submitted analyses deferred
the gate until the counts were known — and it is required now because it is
the termination signal of the automatic fixing loop (below, *Pull requests*):
a loop that ended while the gate was red would end with the merge blocked by
the one check it never read. The verdict is also SonarCloud's own check on the
pull request, per component, for reading; nothing in branch protection names
that check, so a hand run of `ci.yml` (`gh workflow run ci.yml -f pr=<n>`)
carries the same gate.

**WHICH GATE — TODAY, THE BUILT-IN ONE.** Every project is judged by the
organisation's default gate, whose conditions are all on NEW code.
`sonar-provision.sh --gate` is what replaces it with `agentops`: those same
new-code conditions, copied verbatim from the built-in gate, plus one this
repository adds — **the component's OVERALL line coverage at or above 80%**.
Written as a script rather than clicked in a dashboard, so what every
component is judged by is one `git show` away.

**IT HAS NOT BEEN RUN, AND THAT IS THE POINT OF THE FLAG.** Since the verdict
fails the component's job, a coverage condition added before a component
reaches the threshold does not turn its dashboard red — it holds every pull
request that touches it, and NO component is over 80% today — the thirteen
measured locally run 28.7% to 78.1%, and the two Node runtimes report only
the files their suites loaded, so their real figure is not known here. So turning it on is an act somebody takes when the tree is ready,
never a side effect of provisioning a project — which is also why CI, which
calls this script itself for a missing project, cannot turn it on. A gate on
new code alone let a component sit at 27% and one at 79% pass identically,
which is why the number the tree is asked to reach has to become a condition
something evaluates; making it evaluate before anything meets it is a
different thing from measuring.

**THE GATE ALSO HOLDS EVERY COMPONENT'S EXISTING BACKLOG TO AT LEAST A B,
NOT ONLY WHAT A PULL REQUEST TOUCHES.** A new-code condition judges only what
a diff adds, so a component could sit at an E reliability rating forever with
nothing ever asking. `sonar-provision.sh --gate` adds three more conditions,
provisioned the same idempotent way as coverage: the component's OVERALL
reliability rating, security rating and maintainability rating each at least
B (`reliability_rating`, `security_rating` and `sqale_rating` — maintainability
keeps its historical SQALE key — each `GT 2` on the 1–5, A–E scale). Every
Blocker and High severity finding open in a project's code — by the Clean
Code impact severity scale this organisation reads issues under, not the
retired five-level one — keeps its rating below B, so reaching B means fixing
those, never relaxing the threshold.

**`test/system/**` AND `test/conformance/**` ARE EXCLUDED FROM COVERAGE, NOT FROM
ANALYSIS** (`sonar.coverage.exclusions` in `.github/actions/sonar-scan`). Both
are build-tag gated (`system`, `conformance`), so the plain `go test ./...` that
produces `coverage.out` never runs them — a diff touching `cluster.go`,
`install.go`, `wiring.go` or `runner.go` there has no coverage data at all,
which the new-code condition reads as uncovered regardless of what the
conformance suite or a live k3d cluster actually exercises. Bugs,
vulnerabilities and smells in these files are still scored exactly as
elsewhere; only the coverage metric is exempted.

**A pull request from a fork is analysed by nothing**, shown as a SKIPPED job:
the scanner's token is withheld from fork workflows, so there is nothing you
could do about it and nothing you should.

**Coverage locally**, with the flags CI uses, is in `.claude/rules/build-test.md`.

**A NEW COMPONENT'S PROJECT IS CREATED BY ITS FIRST RUN, INSIDE THE MONOREPO
BINDING.** The analysis step looks the project up before it scans and, when
it is absent, provisions it through the script below with the job's own
token — deliberately, rather than letting the scanner do it: the scanner
would create one on the spot bound to no repository, which decorates no pull
request while looking exactly like a project somebody set up. The same
script provisions everything at once when run by hand:

```sh
SONAR_TOKEN=<token> SONAR_ORG=<organisation key> .github/scripts/sonar-provision.sh            # all
SONAR_TOKEN=<token> SONAR_ORG=<organisation key> .github/scripts/sonar-provision.sh <name>...  # some
SONAR_TOKEN=<token> SONAR_ORG=<organisation key> .github/scripts/sonar-provision.sh --gate     # and the gate
```

It derives every component's key and name from `components.sh`, appends the
`scripts` unit, and is idempotent; a name that is neither is refused rather
than provisioned.

**IT DOES NOT TOUCH THE QUALITY GATE UNLESS ASKED** — that is `--gate`, and
the separation is why CI can call this script itself for a missing project
without deciding what the whole organisation is judged by. Provisioning the
gate needs a second permission, *Administer Quality Gates*, and fails on a
403 naming it. The script posts the monorepo wizard's own request; if
SonarCloud changes it, the wizard's *Import JSON* takes the same `projects`
array.

**Reading the analysis from an agent session**, project-scoped in `.mcp.json`:
SonarCloud's own native, hosted MCP endpoint (`https://api.sonarcloud.io/mcp`)
— no local process, no Docker container, nothing to keep updated. Auth rides
as an ordinary HTTP header, filled from the same `SONAR_TOKEN` the scripts
above read. Set the host env var once and every session picks it up, at the
moment ITS OWN Claude Code process starts — a var exported after that, or in
a shell that never launched it, reaches nothing, and the fix is relaunching
from a shell that has it, not restarting the app in place. The config
carries no literal token or organisation key, per the publication guard
below.

**THERE IS NO READ-ONLY FLAG HERE, AND THAT IS NOT THE SAME AS "NOTHING TO
SET."** The retired Docker `sonarqube-mcp-server` enforced
`SONARQUBE_READ_ONLY=true`; the hosted endpoint exposes no equivalent this
session could find, and its tool set is NOT read-only — it carries
`change_sonar_issue_status` and `change_security_hotspot_status`, both used
directly earlier in this very change (accepting `S6350` on `runtime-claude`
and a hash-algorithm finding on `signal-ha`). Whatever `SONAR_TOKEN` this
config resolves to therefore has WRITE reach over every project it can see —
scope it accordingly, the same way any other write-capable credential in
this repository is treated.

## Commit messages

**`type(scope): what the commit does, as a sentence.`**

```
feat(wiring)!: the Pipeline names the identity, and SILENCE MEANS NO POWER
fix(console): the asset harnesses wrote to platform/docs, and said it worked
docs(guides): the guides never explained the field a reader has to set
chore(git): ignore build artifacts by pattern, and drop the one that slipped
```

- **Types**: `feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `ci`.
- **Scope** is the component, the subsystem or the surface — `manager`,
  `console`, `wiring`, `site`, `openspec`.
- **`!` before the colon marks a breaking change**, and a breaking change owes
  an entry in `docs/CHANGELOG.md`.
- **The subject says what changed and why it mattered**, not what files were
  touched. `git log --oneline` is meant to read as an account of the project.

## The publication guard

**This repository is read by strangers, and a guard enforces that nothing in it
names a private deployment** — no hostname, address, chat identifier or person
outside a documented allowlist, across the whole tree *and* the commit messages
of the range under review.

```sh
python3 .github/scripts/publication-guard.py            # verdict, positions and rules
python3 .github/scripts/publication-guard.py --show     # LOCAL ONLY — prints matches
```

Two things follow for a contributor:

- **Every shipped example carries a documented placeholder**, never a working
  value. An example that works when pasted unchanged is a leak that looks like
  a courtesy. `.github/publication-allowlist.json` declares the permitted
  shapes; a legitimate new reference is an **allowlist entry**, never a
  loosened pattern.
- **Record the verdict, never the text.** If you write down that the guard
  passes, write "the guard passes" — pasting a match into a commit message or a
  pull request description reintroduces exactly what the guard removed, in a
  place the guard cannot read.

## The retired-vocabulary guard

**`openspec/specs/` is published and read as the current contract, and so are
the site's pages.** A removed CRD field, a withdrawn rule or a superseded
command that reappears there as a CURRENT CLAIM tells a stranger the project
does something it stopped doing — which is worse than saying nothing, because a
spec is trusted.

```sh
python3 .github/scripts/retired-vocabulary-guard.py          # file, line and term
python3 .github/scripts/retired-vocabulary-guard.py --show   # LOCAL ONLY — prints the line
```

**It is a DENYLIST, and the guard beside it is an allowlist.** That is not an
inconsistency: the publication guard protects things that naming would publish,
so it can only describe what is permitted. Everything in
`.github/retired-vocabulary.json` is public by construction, so listing it costs
nothing — and the list is the value, being the record of what this project
stopped doing, in the one place that fails a build when someone brings it back.

**Recording a removal still passes.** Each term carries the words that mark a
sentence as a record — "removed", "retired", "no longer" — searched over the
matched line and the one either side of it. So a spec may say a field was
removed; what fails is a spec that asserts it. If you are adding a legitimate
mention, say what happened to the thing in the same sentence.

## Pull requests

The template asks three things, and they are the review:

1. **What changed**, in the terms the commit convention uses.
2. **What it affects** — a CRD's meaning, a contract, what the chart grants, or
   none of those.
3. **Whether the documentation the change made untrue was updated in the same
   commit.** See above; this is not a follow-up.

**A DRAFT RUNS NOTHING.** CI and the review both wait until the pull request
is marked ready; a hand run (`gh workflow run ci.yml -f pr=<n>`) is the way to
get CI on a draft on purpose.

**CI RUNS WHAT YOUR DIFF TOUCHED, AND `ci-green` IS THE REQUIRED CHECK.** The
jobs are derived from the tree, not listed: a change under one component builds
and tests that component alone, and a paragraph in a markdown file runs neither
the operator's envtest suite nor any image build. Five paths deliberately
rebuild everything — `.github/docker/`, `.github/components.sh`,
`.github/workflows/ci.yml`, `.github/actions/` and `.golangci.yml` — because each of them can
change how anything else is built or scanned.

**A path-filtered job that did not run reports NO status**, so a required check
naming one would block every pull request that did not touch it forever.
`ci-green` exists for that: it is the single check branch protection requires,
and it fails if any job that DID run failed.

**What reports through it**, beyond the module, chart, image and site jobs:

| Check | Fails when |
|---|---|
| `publication` | the tree names a private deployment |
| `retired-vocabulary` | it asserts a name this project stopped using |
| `openspec` | a published specification is invalid, or a change your diff touched is |
| `docs-task` | a change your diff FINISHES does not end in unit tests, system tests and documentation — three sections, in that order, every task ticked |
| `scripts` | the workflow's own scripts fail their suite, or their analysis could not be submitted or fails its quality gate — see *Code analysis* |
| `pr-title` | the title would not read as a commit subject |
| `images (<component>)` | the image does not build, or its scan finds a CRITICAL or HIGH vulnerability **with a fix available** — see *The image scan* under Build and test |
| `conformance` | an adapter's built binary does not speak the adapter contracts to a fake manager |
| `operator-test`, `modules (<path>)`, `node-runtimes (<runtime>)`, `scripts` — the analysis step | the SonarCloud analysis could not be submitted, or its quality gate is `ERROR`; see *Code analysis* under Build and test |

`openspec` and `docs-task` judge only what your pull request TOUCHED. A dozen changes are open
at any time and an unfinished one is unfinished correctly, so a gate judging all
of them would fail every pull request for work it was not about.

**Claude reviews the pull request** on open and on every push —
`claude-review.yml`, four jobs: a program builds the queue of changed
components — deciding, per path, whether it is READ this run or CARRIED from
an earlier one (below) — one job per component with a read path reads it,
one job consolidates and posts, and one that runs no model resolves threads.
The same review runs by hand against any pull request, `gh workflow run
claude-review.yml -f number=<pr>`, `-f dry_run=true` stops after the readings
(the run's artifacts) without posting, and `-f full=true` ignores the
coverage record and reads every changed path from the base. It comments on
specific lines and leaves one summary. **It builds each component before
reading it** — the same recipe CI uses — and a component that does not build
is not read at all: no model runs, the summary names it `unbuilt` with the
build's own tail, distinct from `unreviewed` (the job itself failed) or
`unread` (a file's own reader returned nothing). It reads **per component, in
parallel** — one runner per component with something to read — and within a
component **per file, blind**: one process per changed file, holding no
thread and no previous finding, so every read is an independent sample;
several files run at once from the job's shell, each holding that file, and
the rule files routed to its component's paths as a system prefix identical
for every file of the job — paid once, served from cache after. No context
in the review inherits the rule files, and what every context holds is
printed at the top of its job log. A file carrying an unresolved thread gets
a second, primed process judging just that thread — `fixed`, `standing`,
`gone` or `detached` — and the coordinator is where "not made again" lives
now: a blind finding matching an open thread is folded in, one matching a
dismissed thread is dropped, one matching a thread judged `fixed` is posted,
because the fix did not hold. **A file is read until independent reads add
nothing, then CARRIED** — not re-read, its standing threads left as they
are — from a record the review keeps on the pull request itself, a hidden
line on its own summary; a rebase, a rule-file change, or `-f full=true`
resets the record and reads everything again. The summary's third line says
how many of the pull request's changed files were read this run, how many
were carried quiet, and how many sit in unbuilt components. Then **across
files and components** — carried ones included: every identifier, field,
path or env var the change added, removed or renamed is followed to its
consumers — inside the change from what each file's reading declares and
references, outside it (and outside every carried file) by searching the
repository — because this repository's modules import nothing from one
another and a contract change breaks at runtime in a component the diff
never names. The summary states that reach. It reads this project's own
rules, so it raises a contradiction with a recorded invariant or a retired term
as well as ordinary defects. It resolves its own threads
once you fix them, and it never touches anybody else's. A pull request cannot
rewrite the review that judges it: the roles, the queue's builder and the
prompt scripts are restored from the default branch before they run, the thread resolver runs from its checkout, and a pull request editing
`claude-review.yml` itself is not reviewed until it merges.

**A pull request from a fork gets no review**, shown as a SKIPPED check rather
than a failing one: repository secrets are withheld from fork workflows by
design, so there is nothing you could do about it and nothing you should.

**A finding is acted on from the thread.** Reply `fix it` under a finding you
accept, then comment `/fix-accepted` on the pull request: one run fixes
everything accepted in one commit, answers each fixed thread with the sha and
resolves it, and leaves everything nobody accepted open — which, since branch
protection requires every conversation resolved, keeps the merge blocked until
a person deals with it. The accept phrases are in `.github/review-triage.json`,
matched mechanically; dispatching needs write access; and the step that writes
the fix cannot push, only the model-free step after it can. The full rule,
including what the landed commit still needs from you, is
`.claude/rules/worktree-delivery.md`.

**Or approve the whole pull request for fixing, once.** The `conveyor:fix`
label is change-level consent. Every open review finding, every open
SonarCloud issue AND every failed required check on the head is on the work
list.

Each one is FIXED or DISPUTED. A dispute is a reply that stays open and
mentions you.

The label is placed by someone with write access, directly or CARRIED forward
by a workflow relaying a `conveyor:run` instruction still standing on the
issue it opened from — never by a session. Anyone else's is removed with a
comment.

An item the fixing step's report never names is UNADDRESSED rather than
disputed, because silence is not a decision. A round whose fixing step wrote
no report at all ends as its own outcome, disputing nothing.

A failed check is reproduced with the job's own command before it is fixed.
A failure the tree does not explain gets one fresh run first, an empty commit
the loop pushes, and is disputed only if it is red again.

A fixed check gets no reply, because its next run is the verdict.

A fix the report claims but the patch does not evidence is UNADDRESSED too,
never a dispute: a failed fix is not a statement about the finding.

The landed commit is pushed through a write deploy key, so CI and the review
run on it. The next round starts once BOTH have concluded on the new head, up
to a bound of 5 (`.github/review-triage.json`, `max_rounds`).

A round that landed nothing while items are still eligible starts the next
round itself.

Every ending is one summary comment, saying whether the head is red or green.
At the cap, `conveyor:keep-going` grants another set of rounds and is
consumed the moment one runs under it.

**A red pull request is the loop's to fix.** Every failed required check on
the head is on the work list, and no check reads the loop's own conversation.

Two labels say why a loop is not running:

| Label | Means | You |
|---|---|---|
| `loop:waiting` | every item left is a dispute, or a thread is open | answer the dispute in its thread, or resolve the thread to dismiss it |
| `loop:stalled` | the machine stopped: no report, the fixer failed or timed out, the next round could not start | read the summary, then push or re-place the label |

Your comment on a waiting pull request starts the next round, in your own
words, if you can push here. A resolved thread fires no event, so `conveyor-sweep.yml` re-reads
waiting pull requests every fifteen minutes and starts the round for you.

An open thread blocks the merge through branch protection alone, evaluated
live.

The loop never marks anything in SonarCloud, and it cannot merge. Removing the
label stops it at the next round. An unanswered dispute holds `/opsx:archive`.

**One label runs the whole line.** `conveyor:run` on an issue is the standing
instruction: implement, drive the pull request to `conveyor:fix`-mergeable,
and — on an issue already bound to an openspec change — archive it once
merged. The archive is a session too, started by the carried
`conveyor:archive`; its pull request closes the issue, and you merge it.

An issue with no such binding runs the PLAIN lane instead. It is implemented
straight from what you wrote, ending at the merge with nothing archived.
Which lane applies is read from the binding, never judged from how the issue
is worded.

`docs/diagrams/conveyor-lifecycle.mmd` draws this line end to end, with the
implementation view beside it in `conveyor-lifecycle-implementation.mmd`.

**Releases are the maintainer's, and they are chart-shaped.** A component tag
(`<component>-v<semver>`) publishes one image and creates no GitHub Release; a
`chart-v<semver>` tag publishes the chart and announces it, notes composed from
`docs/CHANGELOG.md`. The chart version is the one an adopter types, so it is the
only one the Releases page carries.

**A tag publishes only from a commit `ci` passed.** The release workflow looks up
the run for that same SHA and waits while it is still going, because pushing a
branch and its tag together is ordinary. It refuses if the run failed, if it
never existed, or if it never finishes.

Keep a pull request to one concern. A green CI run is necessary and not
sufficient — a rendered chart is not a running one, and several of the gotchas
in `.claude/rules/gotchas.md` are things that passed every check and still
failed in a cluster.

## Licence

By contributing you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE), the same terms that cover the project.

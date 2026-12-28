# Claude context — agent-ops-operator

**Go/controller-runtime Kubernetes operator.** `README.md` for the product
view, `docs/concepts.md` for the CRD detail.

**The context is `.claude/rules/`** — one topic per file, every one loaded
at launch except where a file declares `paths:` and loads only with the
files it names.

| Scoped rule | Loads when reading |
|---|---|
| `chart.md` | `chart/**` |
| `palette-and-mark.md` | the console theme, the site's css/js, the mark's three files |
| `signal-rules.md` | `signals/**`, the console's `internal/signal/`, the manager's `internal/signals/`, their chart values |
| `runtime-spec.md` | `runtimes/**`, the manager's `internal/conversations/handler/dispatch/`/`internal/runtimes/handler/runtimepod/`/`cmd/manager/httpapi/`, `docs/contracts/runtime.md` |
| `channel-spec.md` | `channels/**`, `platform/console/*.go`, the console's `internal/channel/`, the manager's `internal/channels/`/`cmd/manager/httpapi/`, `docs/contracts/channel-adapter.md` |
| `go.md` | any `*.go` file, `.golangci.yml` |
| `layering.md` | `platform/manager/**`, `platform/console/**` |
| `authoring.md` | `.claude/rules/**`, `docs/.claude/**` |
| `writing.md` | any `*.md` file |
| `change-tests.md` | an openspec change's `tasks.md` or `proposal.md` |

**A TOP-LEVEL DIRECTORY IS A CONTAINER** — a directory under `platform/`
`runtimes/` `signals/` `channels/` `gateways/`, built into one or more images.
That is the C4 container level. See `.claude/rules/structure.md`.

- The PATH is the published name (`signals/cron` → `agentops-signal-cron`).
- `Dockerfile.<variant>` files build one image per variant (`platform/console`
  → `agentops-console-backend` and `agentops-console-frontend`).
- Inside a container "component" keeps its C4 meaning, a group of
  functionality such as a module's backend or UI.
- Operator: `platform/manager/`.

**DOCUMENTATION IS PART OF EVERY CHANGE, NOT OPTIONAL** — both the reference
docs and the adopter site, updated before the change is finished.

Every openspec change carries a DEDICATED documentation task, LAST, with
UNIT then SYSTEM TESTS before it (or one ticked line saying why the tier
doesn't apply). Enforced by a `PreToolUse` hook refusing `openspec archive`
while unticked — see `.claude/rules/documentation.md`.

**The published site carries its own context** — `docs/CLAUDE.md` plus
`docs/.claude/`, loaded on demand under `docs/`, never at launch.

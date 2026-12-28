#!/usr/bin/env bash
# The program that decides which rules a file reader reads. A reader inherits
# none, so a path the table gets wrong is a rule the review does not apply —
# and a rule the table forgets is one the review has stopped enforcing.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
S="$ROOT/.github/scripts/review-rules.py"

r() { python3 "$S" "$@" | tr '\n' ' '; }

it "a manager file gets the doctrine: invariants, terminology, wiring, adapters — and no map, no lore"
out=$(r platform/manager/cmd/manager/httpapi/signals.go)
for f in invariants terminology wiring adapters; do assert_contains "$out" ".claude/rules/$f.md"; done
assert_not_contains "$out" "structure.md"
assert_not_contains "$out" "gotchas.md"

it "the layering rule goes to a manager or console backend path and to no other component's"
assert_contains "$(r platform/manager/cmd/manager/httpapi/signals.go)" ".claude/rules/layering.md"
assert_contains "$(r platform/manager/cmd/manager/main.go)" ".claude/rules/layering.md"
assert_contains "$(r platform/console/main.go)" ".claude/rules/layering.md"
assert_not_contains "$(r signals/cron/main.go)" "layering.md"
assert_not_contains "$(r chart/values.yaml)" "layering.md"

it "the channel and signal rules go to the console's adapter paths"
assert_contains "$(r platform/console/internal/channel/adapter.go)" ".claude/rules/channel-spec.md"
assert_contains "$(r platform/console/internal/signal/adapter.go)" ".claude/rules/signal-rules.md"

it "the repository map goes only to what derives the tree"
assert_contains "$(r .github/components.sh)" ".claude/rules/structure.md"
assert_contains "$(r signals/cron/Dockerfile)" ".claude/rules/structure.md"
assert_contains "$(r runtimes/ollama/go.mod)" ".claude/rules/structure.md"
assert_not_contains "$(r README.md)" "structure.md"

it "every Go file gets the Go rule, a test file the coverage rule beside it"
assert_contains "$(r signals/cron/main.go)" ".claude/rules/go.md"
assert_contains "$(r platform/manager/internal/chat/router_test.go)" ".claude/rules/go.md"
assert_contains "$(r platform/manager/internal/chat/router_test.go)" ".claude/rules/test-coverage.md"
assert_contains "$(r .golangci.yml)" ".claude/rules/go.md"
assert_not_contains "$(r docs/concepts.md)" ".claude/rules/go.md"

it "an ingest file adds the signal rules"
assert_contains "$(r platform/manager/internal/signals/handler/ingest.go)" ".claude/rules/signal-rules.md"

it "a chart file gets the chart rule, and wiring"
out=$(r chart/values.yaml)
assert_contains "$out" ".claude/rules/chart.md"
assert_contains "$out" ".claude/rules/wiring.md"

it "a docs page gets documentation and the site's own context"
out=$(r docs/concepts.md)
assert_contains "$out" ".claude/rules/documentation.md"
assert_contains "$out" "docs/CLAUDE.md"

it "the theme gets the palette rule beside the console's"
assert_contains "$(r platform/console/ui/shell/src/theme/tokens.ts)" ".claude/rules/palette-and-mark.md"
assert_contains "$(r platform/console/ui/shell/src/theme/tokens.ts)" ".claude/rules/terminology.md"

it "every path a scoped rule's own frontmatter names routes to that rule"
for f in palette-and-mark signal-rules chart layering; do
  for pat in $(sed -n '2,/^---$/p' "$ROOT/.claude/rules/$f.md" | grep -oE '"[^"]+"' | tr -d '"'); do
    sample=$(printf '%s' "$pat" | sed 's#/\*\*#/x/y.go#; s#\*\*#x/y.go#')
    assert_contains "$(r "$sample")" ".claude/rules/$f.md"
  done
done

it "a root file gets the authoring rules"
assert_contains "$(r README.md)" ".claude/rules/authoring.md"

it "every path gets retired-vocabulary, and none gets a session rule"
for p in README.md chart/x.yaml docs/a.md platform/manager/a.go signals/cron/a.go .github/workflows/ci.yml; do
  out=$(r "$p")
  assert_contains "$out" ".claude/rules/retired-vocabulary.md"
  for f in build-test worktree-delivery session-naming publication visual-check answering gotchas; do
    assert_not_contains "$out" "$f.md"
  done
done

it "several paths are the union, each file once"
out=$(r platform/manager/a.go signals/cron/a.go)
assert_equals "1" "$(printf '%s' "$out" | tr ' ' '\n' | grep -c 'invariants.md')"
assert_contains "$out" "signal-rules.md"

it "--check passes on the real tree: every routed file exists and every rule is reachable"
python3 "$S" --check >/dev/null 2>&1
assert_status 0 "$?"

it "--check fails naming a rule no path routes to"
tmp=$(mktemp -d); mkdir -p "$tmp/.claude/rules" "$tmp/docs"
cp "$ROOT"/.claude/rules/*.md "$tmp/.claude/rules/"; cp "$ROOT/docs/CLAUDE.md" "$tmp/docs/"
echo '## Orphan' > "$tmp/.claude/rules/orphan.md"
err=$(python3 "$S" --check --root "$tmp" 2>&1 >/dev/null)
assert_status 1 "$?"
assert_contains "$err" "no path routes to .claude/rules/orphan.md"
rm -rf "$tmp"

role() { python3 -c "
import importlib.util, sys
spec = importlib.util.spec_from_file_location('rr', '$S')
rr = importlib.util.module_from_spec(spec); spec.loader.exec_module(rr)
print(rr.role_for(sys.argv[1]) or '')" "$1"; }

it "a path routes to its role: console, chart, tests, contract, backend"
assert_equals "frontend-developer"  "$(role platform/console/ui/src/App.tsx)"
assert_equals "frontend-developer"  "$(role platform/console/modules/overview/ui/src/App.tsx)"
assert_equals "deployment-engineer" "$(role chart/values.yaml)"
assert_equals "testing-specialist"  "$(role platform/manager/internal/chat/router_test.go)"
assert_equals "api-architect"       "$(role platform/manager/api/v1alpha1/conversation_types.go)"
assert_equals "backend-developer"   "$(role platform/manager/internal/chat/router.go)"

it "a path no role fits routes to none"
assert_equals "" "$(role docs/concepts.md)"
assert_equals "" "$(role README.md)"

it "--check fails on a role routed to a missing agent file"
tmp=$(mktemp -d); mkdir -p "$tmp/.claude/rules" "$tmp/.claude/agents" "$tmp/docs"
cp "$ROOT"/.claude/rules/*.md "$tmp/.claude/rules/"; cp "$ROOT/docs/CLAUDE.md" "$tmp/docs/"
cp "$ROOT"/.claude/agents/*.md "$tmp/.claude/agents/"
rm "$tmp/.claude/agents/frontend-developer.md"
err=$(python3 "$S" --check --root "$tmp" 2>&1 >/dev/null)
assert_status 1 "$?"
assert_contains "$err" "frontend-developer.md"
rm -rf "$tmp"

it "role_criteria takes the heading only at line start, and only the section"
tmp=$(mktemp -d); mkdir -p "$tmp/.claude/agents"
cat > "$tmp/.claude/agents/probe-role.md" <<'ROLE'
---
name: probe-role
---
A mention of the \`## Review criteria\` idea in prose must not match.

## Review criteria

- the one real bullet

## Appended later
never routed
ROLE
crit=$(python3 -c "
import importlib.util, pathlib
spec = importlib.util.spec_from_file_location('rr', '$S')
rr = importlib.util.module_from_spec(spec); spec.loader.exec_module(rr)
print(rr.role_criteria(pathlib.Path('$tmp'), 'probe-role'))")
assert_contains "$crit" "the one real bullet"
assert_not_contains "$crit" "Appended later"
assert_not_contains "$crit" "in prose"

it "role_criteria is empty for a file whose only heading is a prose mention"
cat > "$tmp/.claude/agents/mention-only.md" <<'ROLE'
Prose naming \`## Review criteria\` and nothing else.
ROLE
crit=$(python3 -c "
import importlib.util, pathlib
spec = importlib.util.spec_from_file_location('rr', '$S')
rr = importlib.util.module_from_spec(spec); spec.loader.exec_module(rr)
print(rr.role_criteria(pathlib.Path('$tmp'), 'mention-only'))")
assert_equals "" "$crit"
rm -rf "$tmp"

it "--check fails on a role file missing its criteria section"
tmp=$(mktemp -d); mkdir -p "$tmp/.claude/rules" "$tmp/.claude/agents" "$tmp/docs"
cp "$ROOT"/.claude/rules/*.md "$tmp/.claude/rules/"; cp "$ROOT/docs/CLAUDE.md" "$tmp/docs/"
cp "$ROOT"/.claude/agents/*.md "$tmp/.claude/agents/"
grep -v "Review criteria" "$ROOT/.claude/agents/frontend-developer.md" > "$tmp/.claude/agents/frontend-developer.md"
err=$(python3 "$S" --check --root "$tmp" 2>&1 >/dev/null)
assert_status 1 "$?"
assert_contains "$err" "no '## Review criteria' section"
rm -rf "$tmp"

summary

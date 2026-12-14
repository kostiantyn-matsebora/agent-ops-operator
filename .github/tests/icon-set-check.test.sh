#!/usr/bin/env bash
# icon-set-check.py's whole job is to disagree with the tree when it should —
# a name dropped from one copy, a site mask drawn differently than the
# console's, a page naming a stylesheet class that no longer exists. This
# drives it entirely against FIXTURES (--spec/--console/--telegram/--css/
# --docs), never the real tracked tree, so a passing suite here says nothing
# about whether today's docs/channels/console files happen to agree — that is
# `ci.yml`'s own job, run straight against the repository.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
CHECK="$ROOT/.github/scripts/icon-set-check.py"

tmp=$(mktemp -d)
# `set -u` (lib.sh) turns one unbound-variable reference anywhere below into
# an immediate exit, which would skip the plain `rm -rf "$tmp"` at the foot
# of this file and leak the fixture directory — an EXIT trap runs regardless
# of how the script ends.
trap 'rm -rf "$tmp"' EXIT

# A small, closed four-name set standing in for the real thirty-one: two kind
# defaults (pipeline, agent-capability), one existing name, one generic name.
cat > "$tmp/spec.md" <<'MD'
### Requirement: The built-in set is a closed named list

| Group | Names |
|---|---|
| Kind defaults | `pipeline`, `agent-capability` |
| Existing | `kubernetes` |
| Generic, for chart objects | `schedule` |

### Requirement: Thirteen kinds have a default icon

| Kind | Default icon |
|---|---|
| `Pipeline` | `aops:pipeline` |
| `AgentCapability` | `aops:agent-capability` |
MD

write_fixtures() {  # write_fixtures <pipeline-site-path> <agent-capability-site-path>
  cat > "$tmp/builtin.ts" <<'TS'
export const BUILTIN_ICONS: Record<string, string> = {
  kubernetes: 'M0 0h1v1H0Z',
  schedule: 'M0 0h2v2H0Z',
  pipeline:
    'M2 9h20v2H2Z'
    + 'M9 7l7 5-7 5V7Z',
  'agent-capability': 'M12 2 20 7v10l-8 5-8-5V7Z',
}
TS

  cat > "$tmp/vocabulary.go" <<'GO'
var builtinEmoji = map[string]string{
	// Existing.
	"kubernetes": "☸",

	// Kind defaults.
	"pipeline":         "🧵",
	"agent-capability": "🧩",

	// Generic.
	"schedule": "⏰",
}
GO

  cat > "$tmp/agentops.css" <<CSS
.ao-icon-pipeline {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='$1'/%3E%3C/svg%3E");
}

.ao-icon-agent-capability {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='$2'/%3E%3C/svg%3E");
}
CSS
}

run() {
  python3 "$CHECK" --spec "$tmp/spec.md" --console "$tmp/builtin.ts" \
    --telegram "$tmp/vocabulary.go" --css "$tmp/agentops.css" --docs "$@" 2>&1
}

PIPELINE_PATH='M2 9h20v2H2ZM9 7l7 5-7 5V7Z'
CAPABILITY_PATH='M12 2 20 7v10l-8 5-8-5V7Z'

echo > "$tmp/empty.md"

it "every name in all three copies, both site masks matching the console's path, is clean"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"
out=$(run "$tmp/empty.md")
assert_status 0 "$?"
assert_contains "$out" "clean"

it "a name missing from Telegram's map is reported, naming the gap"
sed -i.bak '/"schedule": "⏰",/d' "$tmp/vocabulary.go"
out=$(run "$tmp/empty.md")
assert_status 1 "$?"
assert_contains "$out" "telegram-missing"
assert_contains "$out" 'schedule'
assert_contains "$out" "missing from builtinEmoji"
mv "$tmp/vocabulary.go.bak" "$tmp/vocabulary.go"

it "a name missing from the console set is reported, naming the gap"
sed -i.bak "/^  schedule: /d" "$tmp/builtin.ts"
out=$(run "$tmp/empty.md")
assert_status 1 "$?"
assert_contains "$out" "console-missing"
assert_contains "$out" 'schedule'
assert_contains "$out" "missing from BUILTIN_ICONS"
mv "$tmp/builtin.ts.bak" "$tmp/builtin.ts"

it "a kind whose site mask differs from the console's path is reported, and --show prints both"
write_fixtures "M9 9h1v1H9Z" "$CAPABILITY_PATH"
out=$(run "$tmp/empty.md")
assert_status 1 "$?"
assert_contains "$out" "mask-mismatch"
assert_contains "$out" ".ao-icon-pipeline"
assert_not_contains "$out" "agent-capability's mask"
shown=$(python3 "$CHECK" --spec "$tmp/spec.md" --console "$tmp/builtin.ts" \
  --telegram "$tmp/vocabulary.go" --css "$tmp/agentops.css" --docs "$tmp/empty.md" --show 2>&1)
assert_contains "$shown" "$PIPELINE_PATH"
assert_contains "$shown" "M9 9h1v1H9Z"

it "a matching mask is clean, so the rule is per-kind, not an always-fail"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"
out=$(run "$tmp/empty.md")
assert_status 0 "$?"

it "a docs page naming an .ao-icon- class the stylesheet lacks is reported, file and line"
cat > "$tmp/page.md" <<'MD'
- A broken reference
  {: .ao-icon-doesnotexist}
MD
out=$(run "$tmp/page.md")
assert_status 1 "$?"
assert_contains "$out" "docs-unknown-class"
assert_contains "$out" "page.md:2"
assert_contains "$out" ".ao-icon-doesnotexist"
rm "$tmp/page.md"

it "a docs page naming a class the stylesheet DOES define is clean"
cat > "$tmp/page.md" <<'MD'
- A fine reference
  {: .ao-icon-pipeline}
MD
out=$(run "$tmp/page.md")
assert_status 0 "$?"
rm "$tmp/page.md"

it "--counts prints per-rule totals and nothing else, exit 1 when non-empty"
sed -i.bak '/"schedule": "⏰",/d' "$tmp/vocabulary.go"
counts=$(python3 "$CHECK" --spec "$tmp/spec.md" --console "$tmp/builtin.ts" \
  --telegram "$tmp/vocabulary.go" --css "$tmp/agentops.css" --docs "$tmp/empty.md" --counts 2>&1)
assert_status 1 "$?"
assert_contains "$counts" "telegram-missing: 1"
assert_contains "$counts" "total: 1"
mv "$tmp/vocabulary.go.bak" "$tmp/vocabulary.go"

it "--counts on a clean fixture set prints total: 0 and exits 0"
counts0=$(python3 "$CHECK" --spec "$tmp/spec.md" --console "$tmp/builtin.ts" \
  --telegram "$tmp/vocabulary.go" --css "$tmp/agentops.css" --docs "$tmp/empty.md" --counts 2>&1)
assert_status 0 "$?"
assert_contains "$counts0" "total: 0"

it "a kind default entirely absent from the CSS is reported, not silently passed"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"
cat > "$tmp/agentops.css" <<CSS
.ao-icon-agent-capability {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='$CAPABILITY_PATH'/%3E%3C/svg%3E");
}
CSS
out=$(run "$tmp/empty.md")
assert_status 1 "$?"
assert_contains "$out" "css-missing"
assert_contains "$out" ".ao-icon-pipeline"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"

it "a CSS class naming no known kind default is reported as orphaned"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"
cat >> "$tmp/agentops.css" <<CSS

.ao-icon-nonexistent-kind {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='M0 0h1v1H0Z'/%3E%3C/svg%3E");
}
CSS
out=$(run "$tmp/empty.md")
assert_status 1 "$?"
assert_contains "$out" "css-orphan-class"
assert_contains "$out" ".ao-icon-nonexistent-kind"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"

it "a comma-separated multi-selector rule defines BOTH classes, not just the first"
cat > "$tmp/agentops.css" <<CSS
.ao-icon-pipeline, .ao-icon-agent-capability {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='$PIPELINE_PATH'/%3E%3C/svg%3E");
}
CSS
cat > "$tmp/builtin.ts" <<TS
export const BUILTIN_ICONS: Record<string, string> = {
  kubernetes: 'M0 0h1v1H0Z',
  schedule: 'M0 0h2v2H0Z',
  pipeline: '$PIPELINE_PATH',
  'agent-capability': '$PIPELINE_PATH',
}
TS
out=$(run "$tmp/empty.md")
assert_not_contains "$out" "css-missing"
assert_not_contains "$out" "mask-mismatch"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"

it "a single-quoted url(...) glyph is read, not just the double-quoted form"
cat > "$tmp/agentops.css" <<CSS
.ao-icon-pipeline {
  --ao-glyph: url('data:image/svg+xml,%3Csvg%3E%3Cpath d="$PIPELINE_PATH"/%3E%3C/svg%3E');
}

.ao-icon-agent-capability {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='$CAPABILITY_PATH'/%3E%3C/svg%3E");
}
CSS
out=$(run "$tmp/empty.md")
assert_not_contains "$out" "css-missing"
assert_not_contains "$out" "mask-mismatch"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"

it "a bare, unquoted url(...) glyph is read too"
cat > "$tmp/agentops.css" <<CSS
.ao-icon-pipeline {
  --ao-glyph: url(data:image/svg+xml,%3Csvg%3E%3Cpath d="$PIPELINE_PATH"/%3E%3C/svg%3E);
}

.ao-icon-agent-capability {
  --ao-glyph: url("data:image/svg+xml,%3Csvg%3E%3Cpath d='$CAPABILITY_PATH'/%3E%3C/svg%3E");
}
CSS
out=$(run "$tmp/empty.md")
assert_not_contains "$out" "css-missing"
assert_not_contains "$out" "mask-mismatch"
write_fixtures "$PIPELINE_PATH" "$CAPABILITY_PATH"

summary

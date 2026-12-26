#!/usr/bin/env bash
# layering-rule.py prints each root's layer table into .claude/rules/layering.md.
# The rule file must never state the layout a second time by hand, so the test
# is that the printed block and layering.json agree, and that a drift in either
# direction is seen. A scratch copy of both takes the edits, never the real files.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
GEN="$ROOT/.github/scripts/layering-rule.py"
dir=$(mktemp -d); trap 'rm -rf "$dir"' EXIT
cp "$ROOT/platform/manager/layering.json" "$dir/layering.json"
cp "$ROOT/.claude/rules/layering.md" "$dir/layering.md"
run() { python3 "$GEN" --root platform/manager --table "$dir/layering.json" --rule "$dir/layering.md" "$@" 2>&1; }

it "the committed rule file agrees with the committed table"
python3 "$GEN" --check >/dev/null 2>&1
assert_status 0 "$?"

it "a hand edit inside the generated block fails the check"
python3 - "$dir/layering.md" <<'PY'
import sys
p = sys.argv[1]
s = open(p).read()
open(p, "w").write(s.replace("| `trigger` | 4 |", "| `trigger` | 9 |", 1))
PY
out=$(run --check); assert_status 1 "$?"
assert_contains "$out" "differs"

it "regenerating repairs it, and the check then passes"
run >/dev/null; run --check >/dev/null
assert_status 0 "$?"

it "a change to the data that the file does not show fails the check"
python3 - "$dir/layering.json" <<'PY'
import json, sys
p = sys.argv[1]
t = json.load(open(p))
t["modules"]["signals"]["domain"] = ["internal/signals/domain/...", "internal/signals/extra"]
json.dump(t, open(p, "w"), indent=2)
PY
run --check >/dev/null
assert_status 1 "$?"

it "every module and every layer of the table is printed"
out=$(python3 "$GEN" --print)
for m in conversations runtimes signals channels coordination wiring; do assert_contains "$out" "| \`$m\` |"; done
for l in main composition trigger handler store domain contract foundation; do assert_contains "$out" "| \`$l\` |"; done

it "a rule file with no markers is refused, not rewritten"
printf '## x\n' > "$dir/bare.md"
python3 "$GEN" --rule "$dir/bare.md" >/dev/null 2>&1
assert_status 2 "$?"

it "a table that is not valid JSON is refused cleanly, with no traceback"
printf '{not json' > "$dir/bad.json"
out=$(python3 "$GEN" --root platform/manager --table "$dir/bad.json" --rule "$dir/layering.md" --check 2>&1)
assert_status 2 "$?"
assert_not_contains "$out" "Traceback"

it "the console backend's block is printed too, with its own layer, groups and edges"
out=$(python3 "$GEN" --root platform/console --print)
for m in overview queues config topology conversations channel signal; do assert_contains "$out" "| \`$m\` |"; done
for l in source core webserve; do assert_contains "$out" "| \`$l\` |"; done
assert_contains "$out" "Which module may import which module's contract"

it "a drift in the console's table is seen though the manager's is in sync"
mkdir -p "$dir/c"; cp "$ROOT/platform/console/layering.json" "$dir/c/layering.json"
cp "$ROOT/.claude/rules/layering.md" "$dir/c/layering.md"
python3 - "$dir/c/layering.json" <<'PY'
import json, sys
t = json.load(open(sys.argv[1])); t["edges"]["signal"] = ["channel"]
json.dump(t, open(sys.argv[1], "w"), indent=2)
PY
python3 "$GEN" --root platform/console --table "$dir/c/layering.json" --rule "$dir/c/layering.md" --check >/dev/null 2>&1
assert_status 1 "$?"

it "--table with no single --root is refused"
python3 "$GEN" --table "$dir/layering.json" --rule "$dir/layering.md" >/dev/null 2>&1
assert_status 2 "$?"

summary

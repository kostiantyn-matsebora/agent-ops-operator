#!/usr/bin/env bash
# components.sh's Dockerfile.<variant> rule, run against throwaway trees, and
# the real tree's console inventory. COMPONENTS_SH overrides the script under
# test (how "fails without the rule" is shown: point it at the old script).
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
SCRIPT=${COMPONENTS_SH:-$ROOT/.github/components.sh}
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT

# tree <name> <file>... — a fresh tree holding the script and the given files.
tree() {
  local t="$work/$1"; shift
  mkdir -p "$t/.github"; cp "$SCRIPT" "$t/.github/components.sh"
  local f; for f in "$@"; do mkdir -p "$t/$(dirname "$f")"; echo "module x" > "$t/$f"; done
  echo "$t"
}
names() { "$1/.github/components.sh" images 2>&1 | jq -r '.[].component' 2>/dev/null | tr '\n' ' '; }

it "a directory with variants ships one image per variant, named <component>-<variant>"
t=$(tree variants platform/app/go.mod platform/app/Dockerfile.backend platform/app/Dockerfile.frontend)
assert_equals "app-backend app-frontend " "$(names "$t")"

it "...and none of the bare component, though it is a Go module"
assert_not_contains "$(names "$t")" "app "

it "...each building from the directory with its variant's file"
out=$("$t/.github/components.sh" images | jq -c '.[] | select(.component=="app-backend") | [.context,.dockerfile]')
assert_equals '["./platform/app","./platform/app/Dockerfile.backend"]' "$out"

it "a .dockerignore beside a variant is not a variant"
t=$(tree ignore platform/app/Dockerfile.backend platform/app/Dockerfile.backend.dockerignore)
assert_equals "app-backend " "$(names "$t")"

it "a plain Dockerfile still ships the bare component"
t=$(tree plain platform/app/Dockerfile)
assert_equals "app " "$(names "$t")"

it "a Go module without a Dockerfile still takes the shared recipe"
t=$(tree shared signals/cron/go.mod)
assert_equals "signal-cron " "$(names "$t")"

it "a Dockerfile beside a variant is refused"
t=$(tree both platform/app/Dockerfile platform/app/Dockerfile.backend)
out=$("$t/.github/components.sh" images 2>&1); status=$?
assert_status 1 "$status"
it "...naming the directory"
assert_contains "$out" "platform/app"

it "a variant colliding with another directory's derived name is refused"
t=$(tree collide platform/app/Dockerfile.backend platform/app-backend/Dockerfile)
out=$("$t/.github/components.sh" images 2>&1); status=$?
assert_status 1 "$status"
it "...naming the colliding component"
assert_contains "$out" "app-backend"

it "the real tree lists console-backend and console-frontend"
real=$("$SCRIPT" images | jq -r '.[].component' | tr '\n' ' ')
assert_contains "$real" "console-backend console-frontend"
it "...and no bare console"
assert_not_contains " $real" " console "

it "both console images share ONE sonar unit, the bare component"
assert_equals "console" "$("$SCRIPT" images | jq -r '[.[] | select(.context=="./platform/console") | .unit] | unique | join(",")')"
it "...and sonar-name answers empty for the console, as for any image directory"
assert_equals "" "$("$SCRIPT" sonar-name platform/console)"
it "a directory without variants has unit == component"
assert_equals "manager" "$("$SCRIPT" images | jq -r '.[] | select(.context=="./platform/manager") | .unit')"

summary

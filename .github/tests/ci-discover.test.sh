#!/usr/bin/env bash
# ci-discover.sh decides which components CI builds. Driven with changed-path
# lists; the inventory comes from the real repository.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
export ENVTEST_MODULE=platform/manager
dir=$(mktemp -d); trap 'rm -rf "$dir"' EXIT

run() { printf '%s\n' "$@" > "$dir/c"; bash "$ROOT/.github/scripts/ci-discover.sh" "$dir/c"; }

it "an openspec-only change builds no module and no image"
out=$(run openspec/changes/x/tasks.md openspec/specs/y/spec.md)
assert_contains "$out" "modules=[]"
it "...and runs no component job"
assert_contains "$out" "images=[]"
for j in operator chart docs site system scripts layers; do
  it "...$j stays off for openspec"; assert_contains "$out" "$j=
"; done
it "...the flags are empty, not true"
assert_not_contains "$out" "=true"

it "a change inside one signal adapter builds only that image"
out=$(run signals/cron/main.go)
assert_contains "$out" "signal-cron"
it "...and not another"
assert_not_contains "$out" "signal-alertmanager"

it "a docs-only change runs the docs and site jobs but no image"
out=$(run docs/concepts.md)
assert_contains "$out" "docs=true"
it "...with no image"
assert_contains "$out" "images=[]"

it "the Go gate's config rebuilds everything, since every module is linted by it"
out=$(run .golangci.yml)
assert_contains "$out" "operator=true"
it "...but a canary fixture alone does not start the envtest job"
assert_not_contains "$(run .github/tests/go-quality/spaghetti_sample.go.txt)" "operator=true"

it "a docs-only change skips the import and size checks"
out=$(run docs/concepts.md docs/guides/x.md)
assert_contains "$out" "layers=
"
it "...so does a chart-only change, which holds no Go tree"
assert_contains "$(run chart/values.yaml)" "layers=
"
it "a change inside the manager runs them"
assert_contains "$(run platform/manager/internal/chat/router.go)" "layers=true"
it "...as does an edit to the table or a baseline"
assert_contains "$(run platform/manager/layering.json)" "layers=true"
assert_contains "$(run platform/manager/size-baseline.json)" "layers=true"
it "...and an edit to a check or its own test"
assert_contains "$(run .github/scripts/layering-check.py)" "layers=true"
assert_contains "$(run .github/scripts/size-check.py)" "layers=true"
assert_contains "$(run .github/scripts/guard_baseline.py)" "layers=true"
assert_contains "$(run .github/tests/size-check.test.sh)" "layers=true"
it "...but another component's change does not"
assert_contains "$(run signals/cron/main.go)" "layers=
"
it "...and an unknown change set runs them with everything else"
assert_contains "$(bash "$ROOT/.github/scripts/ci-discover.sh")" "layers=true"

it "the shared Dockerfile rebuilds everything"
out=$(run .github/docker/go-module.Dockerfile)
assert_contains "$out" "operator=true"
it "...as does an unknown change set"
out=$(bash "$ROOT/.github/scripts/ci-discover.sh")
assert_contains "$out" "system=true"
it "...as does an empty one"
out=$(run)
assert_contains "$out" "chart=true"

summary

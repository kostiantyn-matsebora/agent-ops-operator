#!/usr/bin/env bash
# components.sh decides what exists. The runtime-host library is not a
# component, and an image that takes it as a named build context says so.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
images=$("$ROOT/.github/components.sh" images)
modules=$("$ROOT/.github/components.sh" modules)

it "the runtime-host library is not discovered as an image component"
assert_not_contains "$(jq -r '.[].context' <<<"$images")" "runtimes/host"
it "...nor as a Go module"
assert_not_contains "$(jq -r '.[]' <<<"$modules")" "runtimes/host"

it "the input-consumer is an image component"
assert_contains "$(jq -r '.[].component' <<<"$images")" "input-consumer"
it "...and a Go module"
assert_contains "$(jq -r '.[]' <<<"$modules")" "platform/input-consumer"

for r in pi claude claude-cli copilot; do
  it "runtime-$r builds with the runtimehost named context"
  assert_contains "$(jq -r --arg c "runtime-$r" '.[] | select(.component == $c) | .buildContexts' <<<"$images")" "runtimehost=runtimes/host/node"
done

it "ollama takes the Go library as the runtimehostgo named context"
assert_contains "$(jq -r '.[] | select(.component == "runtime-ollama") | .buildContexts' <<<"$images")" "runtimehostgo=runtimes/host/go"
it "every other image carries an empty buildContexts, so a consumer needs no default"
assert_equals 0 "$(jq '[.[] | select(.component | IN("runtime-pi","runtime-claude","runtime-claude-cli","runtime-copilot","runtime-ollama") | not) | select(.buildContexts != "")] | length' <<<"$images")"

it "every entry still carries the four original fields"
assert_equals 0 "$(jq '[.[] | select((.component and .context and .dockerfile and .platforms) | not)] | length' <<<"$images")"

it "every declared context path exists"
missing=0
while IFS= read -r p; do [ -d "$ROOT/$p" ] || missing=1; done < <(jq -r '.[].buildContexts | split("\n")[] | select(length > 0) | split("=")[1]' <<<"$images")
assert_status 0 "$missing"

summary

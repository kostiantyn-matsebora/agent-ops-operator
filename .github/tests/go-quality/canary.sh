#!/usr/bin/env bash
# The Go gate rejects a known piece of spaghetti, for the reason that makes it spaghetti.
#
# `spaghetti_sample.go.txt` is the shape of function the limits exist to refuse. It
# compiles and `go vet` passes it, so only the configured limits catch it. If a limit is
# loosened until the sample passes, this fails.
#
# The depguard half proves the layer contracts bite: a package outside the two backends
# importing the nats transport is refused, and a backend importing it is not.
#
# Needs golangci-lint on PATH, so CI's `operator` job runs it, after the go-lint action. `run.sh` runs only the `*.test.sh` files beside it, never this subdirectory.
# A change to the fixtures alone does not start that job. A change to `.golangci.yml` does, which is the one
# that can loosen a limit.
. "$(dirname "$0")/../lib.sh"
ROOT=$(cd "$(dirname "$0")/../../.." && pwd)
CONFIG="$ROOT/.golangci.yml"
SAMPLE="$ROOT/.github/tests/go-quality/spaghetti_sample.go.txt"
IDIOMS="$ROOT/.github/tests/go-quality/idioms_sample.go.txt"
MODULE=github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager

command -v golangci-lint >/dev/null || { echo "golangci-lint is not on PATH" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

lint() { (cd "$work" && golangci-lint run --config "$CONFIG" --output.text.path=stdout ./... 2>&1); }

mkdir -p "$work/sample"
cp "$SAMPLE" "$work/sample/sample.go"
printf 'module example.test/sample\n\ngo 1.22\n' > "$work/go.mod"
out=$(lint)

for linter in cyclop gocognit nestif revive errcheck forcetypeassert gochecknoglobals gochecknoinits; do
  it "the sample is flagged by $linter"
  assert_contains "$out" "($linter)"
done

# Alone, so a finding the first sample also raises cannot stand in for this one.
rm -rf "$work/sample"
mkdir -p "$work/idioms"
cp "$IDIOMS" "$work/idioms/idioms.go"
out=$(lint)
for linter in perfsprint prealloc usestdlibvars; do
  it "the idioms sample is flagged by $linter"
  assert_contains "$out" "($linter)"
done
it "the idioms sample is flagged for its flag parameter"
assert_contains "$out" "flag-parameter"
it "the idioms sample is flagged for its bare return"
assert_contains "$out" "bare-return"

rm -rf "$work/idioms"
mkdir -p "$work/stub" "$work/internal/chat" "$work/lib/cqrs-command-nats" "$work/internal/foundation/state/nats"
printf 'module github.com/nats-io/nats.go\n\ngo 1.22\n' > "$work/stub/go.mod"
printf 'package nats\n\nconst Version = "stub"\n' > "$work/stub/nats.go"
printf 'module %s\n\ngo 1.22\n\nrequire github.com/nats-io/nats.go v0.0.0\n\nreplace github.com/nats-io/nats.go => ./stub\n' "$MODULE" > "$work/go.mod"
for dir in chat foundation/state/nats; do
  printf 'package %s\n\nimport "github.com/nats-io/nats.go"\n\nvar _ = nats.Version\n' "$(basename "$dir")" \
    > "$work/internal/$dir/use.go"
done
printf 'package commandnats\n\nimport "github.com/nats-io/nats.go"\n\nvar _ = nats.Version\n' \
  > "$work/lib/cqrs-command-nats/use.go"
out=$(lint)

it "a package outside the two backends cannot import the nats transport"
assert_contains "$out" "internal/chat/use.go"
assert_contains "$out" "(depguard)"

it "the command bus nats backend may import the nats transport"
assert_not_contains "$out" "lib/cqrs-command-nats/use.go"

it "the state nats backend may import the nats transport"
assert_not_contains "$out" "internal/foundation/state/nats/use.go"

summary

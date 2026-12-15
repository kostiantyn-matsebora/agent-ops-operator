#!/usr/bin/env bash
# The Go edit hook. It must hand findings back on a Go edit, and fail OPEN on anything
# it cannot establish, because a hook that blocks work it does not understand gets
# disabled. These cases need no golangci-lint: an absent one is itself a fail-open case.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
HOOK="$ROOT/.claude/hooks/go_lint.py"
dir=$(mktemp -d); trap 'rm -rf "$dir"' EXIT

# PATH is the empty directory ALONE, so no real golangci-lint can leak in. The
# interpreter and git are named by path instead.
mkdir -p "$dir/empty"
PYTHON=$(command -v python3)
run() { printf '%s' "$1" | PATH="$dir/empty" "$PYTHON" "$HOOK" >/dev/null 2>&1; echo $?; }

it "a payload that is not JSON passes"
assert_status 0 "$(run 'not json')"

it "a tool that wrote no file passes"
assert_status 0 "$(run '{"tool_input":{}}')"

it "a markdown file is not this hook's business"
assert_status 0 "$(run "{\"tool_input\":{\"file_path\":\"$ROOT/README.md\"}}")"

it "a Go file that no longer exists passes"
assert_status 0 "$(run "{\"tool_input\":{\"file_path\":\"$dir/gone.go\"}}")"

it "a Go file with no golangci-lint on PATH passes"
assert_status 0 "$(run "{\"tool_input\":{\"file_path\":\"$ROOT/signals/cron/cron.go\"}}")"

it "a Go file outside any module passes"
printf 'package x\n' > "$dir/loose.go"
assert_status 0 "$(run "{\"tool_input\":{\"file_path\":\"$dir/loose.go\"}}")"

summary

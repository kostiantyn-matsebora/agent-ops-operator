#!/usr/bin/env python3
"""PostToolUse hook: after a Go file is written, judge the lines the edit added
against `.golangci.yml` and hand the findings back to the model.

WHY A HOOK. The Go gate runs in CI, a round trip later. This runs it on the
edit itself, so the model fixes the function while it still holds it. The
limits are CI's own: one config, one version, `.claude/rules/go.md`.

THE RATCHET, LOCALLY. `--new-from-merge-base=origin/master` judges the lines
this branch adds, the very lines CI judges. Where `origin/master` is not
there, `--new-from-rev=HEAD` judges what differs from the last commit instead.
A file nobody has committed is judged whole, which is the point for new code.

EXIT 2 IS THE ANSWER, as in `rules_compliance.py`: stderr goes back to the
model, which fixes the file. Nothing is undone here.

FAILS OPEN on anything it cannot establish: a payload that is not JSON, a
path that is not a Go file or is gone, no `golangci-lint` on PATH, no
`go.mod` above the file, a timeout, a linter that crashes. A hook that blocks
work it does not understand gets disabled, and then it enforces nothing.
"""
from __future__ import annotations

import json
import pathlib
import subprocess
import sys

TIMEOUT_SECONDS = 60
LINT_FOUND_ISSUES = 1


def module_of(path: pathlib.Path) -> pathlib.Path | None:
    """The directory holding the go.mod this file belongs to."""
    return next((d for d in path.parents if (d / "go.mod").is_file()), None)


def repository_of(path: pathlib.Path) -> pathlib.Path | None:
    """The root holding `.golangci.yml`, the one config every module shares."""
    return next((d for d in path.parents if (d / ".golangci.yml").is_file()), None)


def go_file(payload: object) -> pathlib.Path | None:
    if not isinstance(payload, dict):
        return None
    tool_input = payload.get("tool_input") or {}
    file_path = tool_input.get("file_path") if isinstance(tool_input, dict) else None
    if not isinstance(file_path, str) or not file_path.endswith(".go"):
        return None
    path = pathlib.Path(file_path)
    return path if path.is_file() else None


def ratchet(module: pathlib.Path) -> str:
    """CI's own ratchet when the base branch is known here, the last commit if not."""
    try:
        known = subprocess.run(  # noqa: S603
            ["git", "rev-parse", "--verify", "--quiet", "origin/master"],  # noqa: S607
            cwd=module, capture_output=True, timeout=TIMEOUT_SECONDS, check=False,
        ).returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        known = False
    return "--new-from-merge-base=origin/master" if known else "--new-from-rev=HEAD"


def lint(module: pathlib.Path, config: pathlib.Path) -> subprocess.CompletedProcess[str] | None:
    command = [
        "golangci-lint", "run", "--config", str(config),
        ratchet(module), "--output.text.colors=false", "./...",
    ]
    try:
        return subprocess.run(  # noqa: S603
            command, cwd=module, capture_output=True, text=True,
            timeout=TIMEOUT_SECONDS, check=False,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None


def main() -> int:
    try:
        path = go_file(json.load(sys.stdin))
    except (ValueError, OSError):
        return 0
    if path is None:
        return 0
    path = path.resolve()
    module, root = module_of(path), repository_of(path)
    if module is None or root is None:
        return 0
    result = lint(module, root / ".golangci.yml")
    if result is None or result.returncode != LINT_FOUND_ISSUES:
        return 0
    findings = [ln for ln in result.stdout.splitlines() if str(path.relative_to(module)) in ln]
    if not findings:
        return 0
    sys.stderr.write(
        "golangci-lint (the Go gate, .claude/rules/go.md) flags lines this edit added:\n"
        + "\n".join(findings) + "\n"
        "Fix the whole function, or suppress with //nolint:<linter> // <reason>.\n"
    )
    return 2


if __name__ == "__main__":
    sys.exit(main())

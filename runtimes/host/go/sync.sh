#!/usr/bin/env bash
# Vendors this package into every Go runtime that consumes it.
#
# runtimes/host/go has no go.mod on purpose. .github/components.sh treats a go.mod
# at depth 2 or more as an image component, and this library is never published.
# Each consumer holds a copy, and a test in the consumer asserts the copy is
# identical to this directory. Run this after any edit here.
set -euo pipefail

src="$(cd "$(dirname "$0")" && pwd)"
for dest in "$src/../../ollama/internal/runtimehost" "$src/../../../test/stubruntime/internal/runtimehost"; do
  rm -rf "$dest"
  mkdir -p "$dest"
  for f in "$src"/*.go; do
    cp "$f" "$dest/"
  done
done

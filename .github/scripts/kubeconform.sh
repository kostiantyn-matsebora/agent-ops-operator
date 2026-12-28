#!/usr/bin/env bash
# kubeconform with a schema cache and a retry on a failed schema download.
# The default schemas come from raw.githubusercontent.com on every run, and one
# network failure there turned master red with nothing invalid.
# Only a download failure is retried. An invalid object fails at once.
set -uo pipefail
cache="${KUBECONFORM_CACHE:-${RUNNER_TEMP:-${TMPDIR:-.}}/kubeconform-cache}"
attempts="${KUBECONFORM_ATTEMPTS:-4}"
delay="${KUBECONFORM_DELAY:-5}"
mkdir -p "$cache"
for ((i = 1; ; i++)); do
  out=$(kubeconform -cache "$cache" "$@" 2>&1)
  status=$?
  if ((status == 0 || i >= attempts)) || ! grep -q 'failed downloading schema' <<<"$out"; then
    printf '%s\n' "$out"
    exit "$status"
  fi
  echo "schema download failed, attempt $i of $attempts, retrying" >&2
  sleep $((delay * i))
done

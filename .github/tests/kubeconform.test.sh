#!/usr/bin/env bash
# kubeconform.sh against a fake kubeconform: a failed schema download is
# retried, an invalid object is not, and the retries are bounded.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
RUN="$ROOT/.github/scripts/kubeconform.sh"

tmp=$(mktemp -d)
mkdir -p "$tmp/bin"
cat > "$tmp/bin/kubeconform" <<'FAKE'
#!/usr/bin/env bash
echo x >> "$FAKE_CALLS"
echo "args: $*"
n=$(wc -l < "$FAKE_CALLS")
if [ "$n" -le "$FAKE_FAILS" ]; then
  echo "$FAKE_MESSAGE"
  exit 1
fi
FAKE
chmod +x "$tmp/bin/kubeconform"

run() { # <fails> <message>
  : > "$tmp/calls"
  out=$(PATH="$tmp/bin:$PATH" FAKE_CALLS="$tmp/calls" FAKE_FAILS="$1" FAKE_MESSAGE="$2" \
    KUBECONFORM_CACHE="$tmp/cache" KUBECONFORM_DELAY=0 "$RUN" -strict file.yaml 2>&1)
  status=$?
  calls=$(($(wc -l < "$tmp/calls")))
}

it "retries a failed download and succeeds, passing the cache and the arguments"
run 2 "x failed validation: failed downloading schema at https://example.com"
assert_status 0 "$status"
assert_status 3 "$calls"
assert_contains "$out" "args: -cache $tmp/cache -strict file.yaml"

it "does not retry an invalid object"
run 9 "x is invalid: missing property"
assert_status 1 "$status"
assert_status 1 "$calls"
assert_contains "$out" "missing property"

it "gives up after the last attempt and prints what kubeconform said"
run 9 "failed downloading schema"
assert_status 1 "$status"
assert_status 4 "$calls"
assert_contains "$out" "failed downloading schema"

rm -rf "$tmp"
summary

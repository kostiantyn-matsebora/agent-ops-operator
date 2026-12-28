#!/usr/bin/env bash
# layering-check.py decides whether the manager's imports respect layering.json.
#
# Driven with a small TABLE of its own and a hand-built `go list -json` stream, so
# no Go toolchain, no module download and no real tree are involved. The real
# table is only checked for being a valid table. Whether today's tree passes is
# asked of the real `go list` by the CI job, which has the toolchain.
. "$(dirname "$0")/lib.sh"
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
CHECK="$ROOT/.github/scripts/layering-check.py"
dir=$(mktemp -d); trap 'rm -rf "$dir"' EXIT
M=ex.test/m

# A two-module table: `a` and `b`, a kernel, a foundation, one CRD package.
write_table() {  # write_table <file> [python expression editing the dict `t`]
  python3 - "$1" "${2:-pass}" <<'PY'
import json, sys
deny = ["net/http", "k8s.io/", "{module}/api/"]
mod = lambda n: {"composition": [f"internal/{n}"], "contract": [f"internal/{n}/contract"],
                 "trigger": [f"internal/{n}/trigger"], "handler": [f"internal/{n}/handler"],
                 "store": [f"internal/{n}/store"], "domain": [f"internal/{n}/domain"]}
t = {"module": "ex.test/m",
     "layers": {
       "main": {"rank": 6, "same_module": [], "other_modules": ["composition", "contract"], "foundation": True},
       "composition": {"rank": 5, "same_module": ["trigger", "handler", "store", "domain", "contract"], "other_modules": ["contract"], "foundation": True},
       "trigger": {"rank": 4, "same_module": ["contract"], "other_modules": [], "foundation": True},
       "handler": {"rank": 3, "same_module": ["domain", "store", "contract"], "other_modules": ["contract"], "foundation": True},
       "store": {"rank": 2, "same_module": ["domain", "contract"], "other_modules": [], "foundation": True},
       "domain": {"rank": 1, "same_module": ["contract"], "other_modules": [], "foundation": False},
       "contract": {"rank": 1, "same_module": [], "other_modules": [], "foundation": False},
       "foundation": {"rank": 0, "same_module": [], "other_modules": [], "foundation": True}},
     "deny_imports": {"domain": deny, "contract": deny, "kernel": deny},
     "group_rules": {
       "kernel": {"imports": ["foundation"], "from_layers": "all"},
       "foundation": {"imports": ["kernel", "crd"], "from_layers": "impure"},
       "crd": {"imports": ["kernel"], "from_layers": "impure"},
       "harness": {"imports": ["*"], "from_layers": "none"}},
     "kernel": ["internal/kernel"], "foundation": ["internal/foundation/..."],
     "crd": ["api/v1"], "main": ["cmd/m"], "harness": ["test/..."],
     "modules": {"a": mod("a"), "b": mod("b")}}
exec(sys.argv[2])
json.dump(t, open(sys.argv[1], "w"))
PY
}

# write_golist <file> <pkg>=<imp>,<imp> ... : a `go list -json` stream, with the
# files written so the report can name a line. Imports are module-relative, or
# kept as written for net/http, fmt and k8s.io/.
write_golist() {
  local out="$1"; shift
  python3 - "$out" "$dir/src" "$@" <<'PY'
import json, os, sys
out, src, specs = sys.argv[1], sys.argv[2], sys.argv[3:]
objs = []
for spec in specs:
    pkg, _, imps = spec.partition("=")
    imps = [i for i in imps.split(",") if i]
    full = [i if i in ("net/http", "fmt") or i.startswith("k8s.io/") else "ex.test/m/" + i for i in imps]
    d = os.path.join(src, pkg)
    os.makedirs(d, exist_ok=True)
    with open(os.path.join(d, "x.go"), "w") as fh:
        fh.write("package x\n\nimport (\n" + "".join(f'\t"{i}"\n' for i in full) + ")\n")
    objs.append({"ImportPath": "ex.test/m/" + pkg, "Dir": d, "GoFiles": ["x.go"], "Imports": full})
with open(out, "w") as fh:
    for o in objs:
        fh.write(json.dumps(o, indent=1) + "\n")
PY
}

run() { python3 "$CHECK" --table "$dir/t.json" --golist "$dir/g.json" "$@" 2>&1; }

write_table "$dir/t.json"

# --- the table ---------------------------------------------------------------

it "the committed layering.json is a valid table"
out=$(python3 "$CHECK" --table "$ROOT/platform/manager/layering.json" --golist /dev/null 2>&1)
assert_status 0 "$?"

it "a module naming an unknown layer is rejected, exit 2"
write_table "$dir/bad.json" 't["modules"]["a"]["controller"] = ["internal/a/controller"]'
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"
it "...naming the layer"
assert_contains "$out" "unknown layer \`controller\`"

it "a package listed twice is rejected"
write_table "$dir/bad.json" 't["modules"]["b"]["domain"].append("internal/a/domain")'
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"
it "...naming both entries"
assert_contains "$out" "internal/a/domain"
assert_contains "$out" "listed twice"

it "a package matched by a subtree entry and an exact one is listed twice"
write_table "$dir/bad.json" 't["modules"]["a"]["domain"] = ["internal/a/domain/..."]; t["foundation"].append("internal/a/domain/x")'
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"

it "the same key twice in one object is rejected, not silently collapsed"
printf '{"module": "x", "module": "y"}' > "$dir/bad.json"
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"
assert_contains "$out" "appears twice"

it "a layer naming an unknown layer in its edges is rejected"
write_table "$dir/bad.json" 't["layers"]["trigger"]["same_module"].append("service")'
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"

it "an edges source mapping to a non-list is rejected"
write_table "$dir/bad.json" 't["edges"] = {"a": "b"}'
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"
assert_contains "$out" "must map to a list"

# --- the edges -----------------------------------------------------------------

it "a clean tree passes"
write_golist "$dir/g.json" \
  "internal/kernel=" "internal/foundation/state=internal/kernel" \
  "internal/a/contract=internal/kernel" "internal/a/domain=internal/a/contract,internal/kernel" \
  "internal/a/handler=internal/a/domain,internal/a/store,internal/b/contract,internal/foundation/state" \
  "internal/a/store=internal/a/domain,api/v1" "internal/a/trigger=internal/a/contract,internal/foundation/state" \
  "internal/a=internal/a/trigger,internal/a/handler" "internal/b/contract=" "cmd/m=internal/a,internal/b/contract,api/v1" "api/v1="
out=$(run)
assert_status 0 "$?"
assert_contains "$out" "layering: clean"

it "an upward import is reported with file, line and rule"
write_golist "$dir/g.json" "internal/a/domain=internal/a/handler" "internal/a/handler="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "internal/a/domain/x.go:4: upward-import:"

it "...and the report names no source text"
assert_not_contains "$out" 'import ('

it "a string literal that looks like an import path is not the import's line"
printf '// see "ex.test/m/internal/a/handler"\npackage x\n\nimport (\n\t"ex.test/m/internal/a/handler"\n)\n' > "$dir/src/internal/a/domain/x.go"
out=$(run)
assert_contains "$out" "internal/a/domain/x.go:5: upward-import:"

it "another module's non-contract package is a cross-module import"
write_golist "$dir/g.json" "internal/a/handler=internal/b/domain" "internal/b/domain="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "cross-module-import"

it "another module's contract is allowed from a handler"
write_golist "$dir/g.json" "internal/a/handler=internal/b/contract" "internal/b/contract="
out=$(run)
assert_status 0 "$?"

it "...but not from a trigger, whose row names no other module"
write_golist "$dir/g.json" "internal/a/trigger=internal/b/contract" "internal/b/contract="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "cross-module-import"

it "a package in no entry of the table is unlisted"
write_golist "$dir/g.json" "internal/chat="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "unlisted"
assert_contains "$out" "internal/chat/x.go"

it "a downward import the layer's row does not name is a forbidden edge"
write_golist "$dir/g.json" "internal/a/trigger=internal/a/handler" "internal/a/handler="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "forbidden-edge"

it "a domain importing the foundation is a forbidden edge"
write_golist "$dir/g.json" "internal/a/domain=internal/foundation/state" "internal/foundation/state="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "forbidden-edge"

it "the kernel importing a module is upward"
write_golist "$dir/g.json" "internal/kernel=internal/a/contract" "internal/a/contract="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "upward-import"

it "the foundation importing a module is upward"
write_golist "$dir/g.json" "internal/foundation/state=internal/a/contract" "internal/a/contract="
out=$(run)
assert_contains "$out" "upward-import"

it "a domain importing HTTP, Kubernetes or a CRD type is a forbidden dependency"
write_golist "$dir/g.json" "internal/a/domain=net/http,k8s.io/api/core/v1,api/v1" "api/v1="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "forbidden-dependency:"
assert_contains "$out" "may not import net/http"
assert_contains "$out" "may not import k8s.io/api/core/v1"
assert_contains "$out" "may not import ex.test/m/api/v1"

it "a domain or contract importing a CRD type is a forbidden edge even with no deny list"
write_table "$dir/t2.json" 't["deny_imports"] = {}'
write_golist "$dir/g.json" "internal/a/domain=api/v1" "internal/b/contract=api/v1" "api/v1="
out=$(python3 "$CHECK" --table "$dir/t2.json" --golist "$dir/g.json" 2>&1)
assert_status 1 "$?"
assert_contains "$out" "forbidden-edge"

it "a store may import a CRD type, a domain may not"
write_golist "$dir/g.json" "internal/a/store=api/v1" "api/v1="
out=$(run)
assert_status 0 "$?"

it "a prefix is a path prefix, never a string prefix"
write_golist "$dir/g.json" "internal/a/domain=net/httpx"
out=$(run)
assert_not_contains "$out" "forbidden-dependency"

it "a package with only test files is not read"
python3 - "$dir/g.json" <<'PY'
import json, sys
open(sys.argv[1], "w").write(json.dumps({"ImportPath": "ex.test/m/internal/zzz", "Dir": "/x", "TestGoFiles": ["a_test.go"], "TestImports": ["net/http"]}))
PY
out=$(run)
assert_status 0 "$?"

# --- no baseline ---------------------------------------------------------------

write_golist "$dir/g.json" "internal/chat=" "internal/a/domain=internal/a/handler" "internal/a/handler="

it "every violation fails wherever it is: nothing accepts a known one"
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "unlisted"
assert_contains "$out" "upward-import"

it "there is no baseline option to read or write"
echo '{"entries": ["unlisted internal/chat"]}' > "$dir/b.json"
out=$(run --baseline "$dir/b.json")
assert_status 2 "$?"
assert_contains "$out" "unrecognized arguments"
out=$(run --write-baseline)
assert_status 2 "$?"
assert_contains "$out" "unrecognized arguments"

it "the script names no baseline flag"
if grep -q -- "--baseline\|--write-baseline" "$CHECK"; then fail "the script still carries a baseline option"; fi

it "a main package may import another main package"
write_table "$dir/t.json" 't["main"] = ["cmd/m/..."]'
write_golist "$dir/g.json" "cmd/m=cmd/m/api" "cmd/m/api=internal/a,internal/b/contract"
out=$(run)
assert_status 0 "$?"

it "...but not a module's handler"
write_golist "$dir/g.json" "cmd/m/api=internal/a/handler" "internal/a/handler="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "cross-module-import"

it "an unreadable go list file exits 2 with a message, not a traceback"
out=$(python3 "$CHECK" --table "$dir/t.json" --golist "$dir/missing.json" 2>&1)
assert_status 2 "$?"
assert_contains "$out" "cannot read the import graph"

# --- the root, and names read from the table --------------------------------

it "a layer and a group the table names itself are read from it, not from the script"
write_table "$dir/t.json" 'for m in t["modules"].values(): m["source"] = m.pop("store"); m["source"] = [p.replace("/store", "/source") for p in m["source"]]
t["layers"]["source"] = t["layers"].pop("store")
for row in t["layers"].values():
    for f in ("same_module", "other_modules"):
        row[f] = ["source" if x == "store" else x for x in row[f]]
t["core"] = ["internal/core"]
t["group_rules"]["core"] = {"imports": [], "from_layers": "impure"}'
write_golist "$dir/g.json" "internal/core=" "internal/a/handler=internal/a/source,internal/core" "internal/a/source=internal/core" "internal/a/domain=internal/core"
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "internal/a/domain (a/domain) imports internal/core (core)"
assert_not_contains "$out" "internal/a/handler"

it "a group with no row in group_rules is rejected, exit 2"
write_table "$dir/bad.json" 't["core"] = ["internal/core"]'
out=$(python3 "$CHECK" --table "$dir/bad.json" --golist /dev/null 2>&1)
assert_status 2 "$?"
assert_contains "$out" "no row in \`group_rules\`"

it "a group importing itself is allowed even when it admits no importer"
write_table "$dir/t.json" 't["solo"] = ["internal/solo"]; t["group_rules"]["solo"] = {"imports": [], "from_layers": "none"}'
write_golist "$dir/g.json" "internal/solo=internal/solo"
out=$(run)
assert_status 0 "$?"

it "a wildcard importer cannot reach a group that admits no importer"
write_table "$dir/t.json" 't["top"] = ["internal/top"]; t["group_rules"]["top"] = {"imports": [], "from_layers": "none"}'
write_golist "$dir/g.json" "test/h=internal/top" "internal/top="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "forbidden-edge"

it "a wildcard importer cannot reach a group that admits only main"
write_table "$dir/t.json" 't["mainonly"] = ["internal/mainonly"]; t["group_rules"]["mainonly"] = {"imports": [], "from_layers": "main"}'
write_golist "$dir/g.json" "test/h=internal/mainonly" "internal/mainonly="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "forbidden-edge"

it "a pure layer cannot import a CRD type, an impure layer can"
write_golist "$dir/g.json" "internal/a/domain=api/v1" "internal/a/handler=api/v1" "api/v1="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "internal/a/domain (a/domain) imports api/v1"
assert_not_contains "$out" "internal/a/handler (a/handler) imports api/v1"

it "a group whose imports names main still cannot import main"
write_table "$dir/t.json" 't["group_rules"]["kernel"]["imports"] = ["foundation", "main"]'
write_golist "$dir/g.json" "internal/kernel=cmd/m" "cmd/m="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "upward-import"

it "edges: a contract import between modules is refused unless the table names the edge"
write_table "$dir/t.json" 't["edges"] = {"a": ["b"], "b": []}'
write_golist "$dir/g.json" "internal/a/handler=internal/b/contract" "internal/b/handler=internal/a/contract" "internal/a/contract=" "internal/b/contract="
out=$(run)
assert_status 1 "$?"
assert_contains "$out" "component-edge: internal/b/handler (b/handler) imports internal/a/contract"
assert_not_contains "$out" "internal/a/handler"

it "--root reads <root>/layering.json and checks that module's packages"
write_table "$dir/root-table.json" 't["edges"] = {"a": ["b"], "b": []}'
mkdir -p "$dir/root"; cp "$dir/root-table.json" "$dir/root/layering.json"
write_golist "$dir/root-g.json" "internal/a/handler=internal/b/contract" "internal/b/handler=internal/a/contract" "internal/a/contract=" "internal/b/contract="
out=$(python3 "$CHECK" --root "$dir/root" --golist "$dir/root-g.json" 2>&1)
assert_status 1 "$?"
assert_contains "$out" "component-edge"

it "the committed console table is a valid table"
out=$(python3 "$CHECK" --table "$ROOT/platform/console/layering.json" --golist /dev/null 2>&1)
assert_status 0 "$?"

summary

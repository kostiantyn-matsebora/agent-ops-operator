#!/usr/bin/env python3
"""The manager's import check (manager-modulith design D1, D10, D11).

Reads `platform/manager/layering.json` (the one table that states the rule as
data) and `go list -json ./...` (the import graph), and fails when:

  unlisted              a package with Go files is in no entry of the table
  upward-import         a package imports a package of a HIGHER layer, or the
                        kernel/foundation imports a module
  forbidden-edge        a downward import the layer's own row does not allow
  cross-module-import   a package imports another module's non-contract package
  forbidden-dependency  an import starts with a prefix the layer denies
                        (HTTP, Kubernetes, the bus transport, CRD types in a
                        domain or a contract)

The gate's three depguard rules (.golangci.yml) stay. This adds the module and
layer edges they do not name. Only non-test files are read: a test may reach
across, and `go list` Imports omits them.

THERE IS NO BASELINE and no option that accepts a known violation: every
violation fails, wherever it is.

REPORT. `file:line: rule: message`, never source text. The line is the first
import spec of the path in the file, since `go list` carries no positions.

Usage:
    layering-check.py [--table T] [--golist FILE|-]

Exit status: 0 clean, 1 violations, 2 the table or the import graph is unreadable.
"""

import argparse
import json
import os
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
DEFAULT_TABLE = os.path.join(ROOT, "platform", "manager", "layering.json")

GROUPS = ("kernel", "foundation", "crd", "main", "harness")
MODULE_LAYERS = ("composition", "contract", "trigger", "handler", "store", "domain")
LAYER_FIELDS = {"rank", "same_module", "other_modules", "foundation"}


class TableError(Exception):
    pass


def _no_duplicate_keys(pairs):
    seen = {}
    for k, v in pairs:
        if k in seen:
            raise TableError(f"key `{k}` appears twice in one object")
        seen[k] = v
    return seen


def covers(a, b):
    """Whether entry `a` matches every package entry `b` matches (or the reverse)."""
    def span(e):
        return (e[:-4], True) if e.endswith("/...") else (e, False)
    (pa, wa), (pb, wb) = span(a), span(b)
    if pa == pb:
        return True
    return (wa and pb.startswith(pa + "/")) or (wb and pa.startswith(pb + "/"))


def matches(entry, pkg):
    if entry.endswith("/..."):
        base = entry[:-4]
        return pkg == base or pkg.startswith(base + "/")
    return pkg == entry


def load_table(path):
    try:
        with open(path) as fh:
            t = json.load(fh, object_pairs_hook=_no_duplicate_keys)
    except (OSError, ValueError) as e:
        raise TableError(f"{path}: {e}")
    validate(t)
    return t


def validate(t):
    for key in ("module", "layers", "modules", *GROUPS):
        if key not in t:
            raise TableError(f"missing `{key}`")
    layers = t["layers"]
    for name, row in layers.items():
        if set(row) != LAYER_FIELDS:
            raise TableError(f"layer `{name}` must have exactly the fields {sorted(LAYER_FIELDS)}")
        for field in ("same_module", "other_modules"):
            for ref in row[field]:
                if ref not in layers:
                    raise TableError(f"layer `{name}`.{field} names unknown layer `{ref}`")
    for g in ("main", "foundation"):
        if g not in layers:
            raise TableError(f"`layers` has no `{g}`")
    for scope in t.get("deny_imports", {}):
        if scope != "kernel" and scope not in layers:
            raise TableError(f"deny_imports names unknown layer `{scope}`")
    entries = []  # (entry, where)
    for g in GROUPS:
        for e in t[g]:
            entries.append((e, g))
    for mname, mod in t["modules"].items():
        for layer, pkgs in mod.items():
            if layer not in MODULE_LAYERS:
                raise TableError(f"module `{mname}` names unknown layer `{layer}`")
            for e in pkgs:
                entries.append((e, f"{mname}.{layer}"))
    for e, _ in entries:
        if not isinstance(e, str) or not e or e.startswith("/") or e.endswith("/"):
            raise TableError(f"`{e}` is not a package path relative to the module")
    for i, (a, wa) in enumerate(entries):
        for b, wb in entries[i + 1:]:
            if covers(a, b):
                raise TableError(f"package `{a}` ({wa}) and `{b}` ({wb}) are listed twice")


def classify(table, pkg):
    """-> (group, module, layer) or None."""
    for g in GROUPS:
        if any(matches(e, pkg) for e in table[g]):
            return (g, None, g)
    for mname, mod in table["modules"].items():
        for layer, pkgs in mod.items():
            if any(matches(e, pkg) for e in pkgs):
                return ("module", mname, layer)
    return None


PURE_LAYERS = ("domain", "contract")


def edge_rule(table, imp, tgt):
    """The rule an import of `tgt` by `imp` breaks, or None."""
    layers = table["layers"]
    ig, im, il = imp
    tg, tm, tl = tgt
    if ig == "harness":
        return None
    if tg == "harness":
        return "forbidden-edge"
    if ig == "kernel":
        return None if tg in ("kernel", "foundation") else "upward-import"
    if ig == "crd":
        return None if tg in ("crd", "kernel") else "upward-import"
    if ig == "foundation":
        return None if tg in ("foundation", "kernel", "crd") else "upward-import"
    if tg == "crd":
        # a pure layer imports no CRD type, whatever deny_imports lists
        return "forbidden-edge" if il in PURE_LAYERS else None
    if tg == "kernel":
        return None
    if tg == "foundation":
        return None if layers[il]["foundation"] else "forbidden-edge"
    if tg == "main":
        return None if ig == "main" else "upward-import"
    row = layers[il]
    if ig == "main" or im != tm:
        return None if tl in row["other_modules"] else "cross-module-import"
    if tl == il or tl in row["same_module"]:
        return None
    # ranks ascend: a higher rank is a higher layer, so a target ranked above the
    # importer is an upward import and one below it, not listed, is forbidden.
    return "upward-import" if layers[tl]["rank"] > row["rank"] else "forbidden-edge"


def denied(table, scope, imp_path):
    for prefix in table.get("deny_imports", {}).get(scope, []):
        p = prefix.replace("{module}", table["module"])
        if p.endswith("/"):
            hit = imp_path.startswith(p)
        else:
            hit = imp_path == p or imp_path.startswith(p + "/")
        if hit:
            return True
    return False


def read_golist(text):
    dec, i, out = json.JSONDecoder(), 0, []
    while True:
        while i < len(text) and text[i].isspace():
            i += 1
        if i >= len(text):
            return out
        obj, i = dec.raw_decode(text, i)
        out.append(obj)


def _import_lines(fh):
    """Yield (line number, line) for each line inside an import declaration,
    so a string literal elsewhere in the file is never read as an import."""
    in_block = False
    for n, line in enumerate(fh, 1):
        code = line.split("//", 1)[0].strip()
        if in_block:
            if code.startswith(")"):
                in_block = False
                continue
            yield n, code
        elif code.startswith("import"):
            rest = code[len("import"):].strip()
            if rest.startswith("("):
                in_block = True
                rest = rest[1:].strip()
                if rest.endswith(")"):
                    in_block = False
                    rest = rest[:-1].strip()
                if rest:
                    yield n, rest
            else:
                yield n, rest
        elif code.startswith("func ") or code.startswith("type ") or code.startswith("var "):
            return


def import_line(pkg_dir, files, imp):
    needle = f'"{imp}"'
    for f in files:
        path = os.path.join(pkg_dir, f)
        try:
            with open(path) as fh:
                for n, code in _import_lines(fh):
                    if code.endswith(needle):
                        return path, n
        except OSError:
            continue
    return (os.path.join(pkg_dir, files[0]) if files else pkg_dir), 1


def find(table, packages):
    """-> [(key, file, line, rule, message)]"""
    mod = table["module"]
    found = []
    for p in packages:
        path = p["ImportPath"]
        files = list(p.get("GoFiles", [])) + list(p.get("CgoFiles", []))
        if not files or not (path == mod or path.startswith(mod + "/")):
            continue
        rel = path[len(mod) + 1:] if path != mod else "."
        me = classify(table, rel)
        here = p["Dir"]
        if me is None:
            found.append((f"unlisted {rel}", os.path.join(here, files[0]), 1, "unlisted",
                          f"{rel} is in no entry of layering.json"))
            continue
        scope = "kernel" if me[0] == "kernel" else me[2]
        for imp in p.get("Imports", []):
            f, n = import_line(here, files, imp)
            if denied(table, scope, imp):
                found.append((f"forbidden-dependency {rel} -> {imp}", f, n, "forbidden-dependency",
                              f"{rel} ({me[2]}) may not import {imp}"))
            if not imp.startswith(mod + "/"):
                continue
            trel = imp[len(mod) + 1:]
            them = classify(table, trel)
            if them is None:
                continue  # reported once, as its own `unlisted`
            rule = edge_rule(table, me, them)
            if rule:
                found.append((f"{rule} {rel} -> {trel}", f, n, rule,
                              f"{rel} ({_name(me)}) imports {trel} ({_name(them)})"))
    return found


def _name(c):
    return c[2] if c[1] is None else f"{c[1]}/{c[2]}"


def read_golist_text(a):
    """The `go list -json` text: stdin, a file, or a fresh run beside the table."""
    if a.golist == "-":
        return sys.stdin.read()
    if a.golist:
        with open(a.golist) as fh:
            return fh.read()
    return subprocess.run(["go", "list", "-json", "./..."], cwd=os.path.dirname(os.path.abspath(a.table)),
                          check=True, capture_output=True, text=True).stdout


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--table", default=DEFAULT_TABLE)
    ap.add_argument("--golist", help="`go list -json` output to read instead of running it (- is stdin)")
    a = ap.parse_args(argv)

    try:
        table = load_table(a.table)
    except TableError as e:
        print(f"layering.json invalid: {e}", file=sys.stderr)
        return 2

    try:
        text = read_golist_text(a)
    except (OSError, subprocess.CalledProcessError) as e:
        detail = (e.stderr or "").strip() if isinstance(e, subprocess.CalledProcessError) else ""
        print(f"layering: cannot read the import graph: {e} {detail}".rstrip(), file=sys.stderr)
        return 2
    found = find(table, read_golist(text))

    bad = 0
    shown = set()
    for key, f, n, rule, msg in sorted(found, key=lambda x: (x[1], x[2], x[0])):
        if key not in shown:
            shown.add(key)
            print(f"{os.path.relpath(f)}:{n}: {rule}: {msg}")
            bad += 1
    if bad:
        print(f"layering: {bad} problem(s)", file=sys.stderr)
        return 1
    print("layering: clean")
    return 0


if __name__ == "__main__":
    sys.exit(main())

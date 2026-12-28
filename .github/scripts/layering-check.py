#!/usr/bin/env python3
"""The import check (manager-modulith design D1, D10, D11), one per root.

Reads `<root>/layering.json` (the one table that states the rule as data) and
`go list -json ./...` run in that root (the import graph). The root is the
manager (`platform/manager`, the default) or the console backend
(`platform/console`). Group names and module layer names come from the table:
a group is a top-level list of packages (other than `comment`); every group
except `main` has a row in `group_rules`, and a module layer is any row of `layers` that is not a group.
It fails when:

  unlisted              a package with Go files is in no entry of the table
  upward-import         a package imports a package of a HIGHER layer, or the
                        kernel/foundation imports a module
  forbidden-edge        a downward import the layer's own row does not allow
  cross-module-import   a package imports another module's non-contract package
  component-edge        a module imports another module's layer, and the
                        table's optional `edges` does not name that edge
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
    layering-check.py [--root DIR] [--table T] [--golist FILE|-]

Exit status: 0 clean, 1 violations, 2 the table or the import graph is unreadable.
"""

import argparse
import json
import os
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
DEFAULT_ROOT = os.path.join(ROOT, "platform", "manager")
TABLE_NAME = "layering.json"
# The manager's table is the default the other scripts read (review-prompt.py's
# manager block). Kept as a public name so a consumer need not know the root.
DEFAULT_TABLE = os.path.join(DEFAULT_ROOT, TABLE_NAME)

# The table's own keys. Every other top-level list is a group of packages.
RESERVED = {"comment", "module", "layers", "deny_imports", "modules", "group_rules", "edges"}
# Who may import a group: every layer, those with `foundation: true`, `main` alone, or nobody.
FROM_LAYERS = {"all", "impure", "main", "none"}
GROUP_RULE_FIELDS = {"imports", "from_layers"}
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


def groups_of(t):
    """The group names: top-level lists of packages, in the table's order."""
    return [k for k, v in t.items() if k not in RESERVED and isinstance(v, list)]


def module_layers(t):
    """The layers a module may have: every row of `layers` that is not a group."""
    groups = set(groups_of(t))
    return [name for name in t["layers"] if name not in groups]


def load_table(path):
    try:
        with open(path) as fh:
            t = json.load(fh, object_pairs_hook=_no_duplicate_keys)
    except (OSError, ValueError) as e:
        raise TableError(f"{path}: {e}")
    validate(t)
    return t


def validate(t):
    for key in ("module", "layers", "modules", "group_rules", "main"):
        if key not in t:
            raise TableError(f"missing `{key}`")
    groups = groups_of(t)
    mlayers = module_layers(t)
    layers = t["layers"]
    for name, row in layers.items():
        if set(row) != LAYER_FIELDS:
            raise TableError(f"layer `{name}` must have exactly the fields {sorted(LAYER_FIELDS)}")
        for field in ("same_module", "other_modules"):
            for ref in row[field]:
                if ref not in layers:
                    raise TableError(f"layer `{name}`.{field} names unknown layer `{ref}`")
    if "main" not in layers:
        raise TableError("`layers` has no `main`")
    validate_group_rules(t, groups)
    validate_edges(t)
    for scope in t.get("deny_imports", {}):
        if scope not in groups and scope not in layers:
            raise TableError(f"deny_imports names unknown layer `{scope}`")
    entries = []  # (entry, where)
    for g in groups:
        for e in t[g]:
            entries.append((e, g))
    for mname, mod in t["modules"].items():
        for layer, pkgs in mod.items():
            if layer not in mlayers:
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


def validate_group_rules(t, groups):
    rules = t["group_rules"]
    for g in groups:
        if g != "main" and g not in rules:
            raise TableError(f"group `{g}` has no row in `group_rules`")
    for g, row in rules.items():
        if g == "main" or g not in groups:
            raise TableError(f"`group_rules` names `{g}`, which is not a group other than `main`")
        if set(row) != GROUP_RULE_FIELDS:
            raise TableError(f"group `{g}` must have exactly the fields {sorted(GROUP_RULE_FIELDS)}")
        if row["from_layers"] not in FROM_LAYERS:
            raise TableError(f"group `{g}`.from_layers must be one of {sorted(FROM_LAYERS)}")
        for ref in row["imports"]:
            if ref != "*" and ref not in groups:
                raise TableError(f"group `{g}`.imports names unknown group `{ref}`")


def validate_edges(t):
    mods = t["modules"]
    for src, dsts in t.get("edges", {}).items():
        if not isinstance(dsts, list):
            raise TableError(f"`edges` source `{src}` must map to a list of modules")
        for name in (src, *dsts):
            if name not in mods:
                raise TableError(f"`edges` names unknown module `{name}`")


def classify(table, pkg):
    """-> (group, module, layer) or None."""
    for g in groups_of(table):
        if any(matches(e, pkg) for e in table[g]):
            return (g, None, g)
    for mname, mod in table["modules"].items():
        for layer, pkgs in mod.items():
            if any(matches(e, pkg) for e in pkgs):
                return ("module", mname, layer)
    return None


def edge_rule(table, imp, tgt):
    """The rule an import of `tgt` by `imp` breaks, or None."""
    ig, im, il = imp
    tg, tm, tl = tgt
    rules = table["group_rules"]
    # A group importing itself is an intra-group edge, never a forbidden one,
    # even when the group admits no importer. Only a group-level importer carries
    # a group name here — a module package's group is the literal "module".
    if ig in rules and tg == ig:
        return None
    # Only main imports main, whatever a group's own imports list names.
    if tg == "main":
        return None if ig == "main" else "upward-import"
    # `from_layers: none` means no OTHER group reaches it, so it outranks an
    # importer's wildcard rather than being bypassed by it.
    if tg in rules and rules[tg]["from_layers"] == "none":
        return "forbidden-edge"
    # `from_layers: main` admits only main, so it too outranks a wildcard.
    if tg in rules and rules[tg]["from_layers"] == "main":
        return None if ig == "main" else "forbidden-edge"
    if ig in rules and "*" in rules[ig]["imports"]:
        return None
    if ig in rules:
        allowed = rules[ig]["imports"]
        return None if tg in allowed else "upward-import"
    return layer_rule(table, imp, tgt)


def layer_rule(table, imp, tgt):
    """The rule a module layer or `main` breaks by importing `tgt`."""
    layers = table["layers"]
    ig, im, il = imp
    tg, tm, tl = tgt
    rules = table["group_rules"]
    row = layers[il]
    # edge_rule already answers tg == "main" before calling this, so the only
    # main-related rule left here is a group whose from_layers is main.
    if tg in rules and rules[tg]["from_layers"] == "main":
        return None if ig == "main" else "forbidden-edge"
    if tg in rules:
        # `impure` is a layer that may reach beyond its module's plain data
        return None if rules[tg]["from_layers"] == "all" or row["foundation"] else "forbidden-edge"
    if ig == "main" or im != tm:
        if tl not in row["other_modules"]:
            return "cross-module-import"
        return None if ig == "main" or component_edge_ok(table, im, tm) else "component-edge"
    if tl == il or tl in row["same_module"]:
        return None
    # ranks ascend: a higher rank is a higher layer, so a target ranked above the
    # importer is an upward import and one below it, not listed, is forbidden.
    return "upward-import" if layers[tl]["rank"] > row["rank"] else "forbidden-edge"


def component_edge_ok(table, src, dst):
    """No `edges` key: any module may reach another's layer. With one: only a named edge."""
    edges = table.get("edges")
    return edges is None or dst in edges.get(src, [])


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
        scope = me[2]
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
    # Run beside the table, not beside --root: a custom --table describes the
    # module in its own directory, and that is where go list must run.
    return subprocess.run(["go", "list", "-json", "./..."], cwd=os.path.dirname(os.path.abspath(a.table)),
                          check=True, capture_output=True, text=True).stdout


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--root", default=DEFAULT_ROOT, help="the Go module the table describes (default platform/manager)")
    ap.add_argument("--table", help="the table (default <root>/layering.json)")
    ap.add_argument("--golist", help="`go list -json` output to read instead of running it (- is stdin)")
    a = ap.parse_args(argv)
    a.table = a.table or os.path.join(a.root, TABLE_NAME)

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

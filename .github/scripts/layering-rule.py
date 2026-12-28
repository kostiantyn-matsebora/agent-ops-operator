#!/usr/bin/env python3
"""Print each root's layer table into `.claude/rules/layering.md`.

`<root>/layering.json` is the one machine-readable statement of a root's layout
(manager-modulith design D10; console-modular-architecture design D4). The
rule file an author reads must not state it a second time by hand, so the table
in it is GENERATED from the data and this script is the only writer. The roots
are the manager (`platform/manager`) and the console backend (`platform/console`),
one block between its own markers each.

    layering-rule.py                  rewrite every root's block between its markers
    layering-rule.py --check          exit 1 when a printed block differs from its data
    layering-rule.py --print          write the blocks to stdout
    layering-rule.py --root R ...     only the named root (repeatable); --table T
                                      then replaces that root's layering.json

Exit status: 0 in sync, 1 out of sync (--check), 2 unreadable input.
"""
import argparse
import json
import os
import importlib.util
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
ROOTS = ("platform/manager", "platform/console")
RULE = os.path.join(ROOT, ".claude", "rules", "layering.md")

# The group and layer names are read the way the check reads them. The check
# is loaded by path, not imported: its filename carries a hyphen
# (layering-check.py), which no Python module name can, so a normal import
# cannot reach it.
_spec = importlib.util.spec_from_file_location("layering_check", os.path.join(HERE, "layering-check.py"))
check = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(check)


def begin(root):
    return (f"<!-- layering:begin {root} (generated from {root}/layering.json "
            f"by .github/scripts/layering-rule.py, never hand-edited) -->")


def end(root):
    return f"<!-- layering:end {root} -->"


def names(items):
    return ", ".join(f"`{i}`" for i in items) if items else "none"


def render(root, t):
    layers = t["layers"]
    out = ["#### The layers", "",
           "| Layer | Rank | Same module | Other modules | Foundation |",
           "|---|---|---|---|---|"]
    for name, row in sorted(layers.items(), key=lambda kv: (-kv[1]["rank"], kv[0])):
        out.append(f"| `{name}` | {row['rank']} | {names(row['same_module'])} | "
                   f"{names(row['other_modules'])} | {'yes' if row['foundation'] else 'no'} |")
    out += ["", "#### What a layer may not import", "",
            "| Scope | Prefixes |", "|---|---|"]
    for scope, prefixes in t["deny_imports"].items():
        out.append(f"| `{scope}` | {names(prefixes)} |")
    out += ["", "#### Where each package sits", "",
            "| Group | Packages | May import | Imported by |", "|---|---|---|---|"]
    for g in check.groups_of(t):
        rule = t["group_rules"].get(g)
        imports, by = (names(rule["imports"]), rule["from_layers"]) if rule else ("the `main` layer's row", "main group only")
        out.append(f"| `{g}` | {names(t[g])} | {imports} | {by} |")
    mlayers = check.module_layers(t)
    out += ["", "#### The modules", "",
            "| Module | " + " | ".join(l.capitalize() for l in mlayers) + " |",
            "|---|" + "---|" * len(mlayers)]
    for m, mod in t["modules"].items():
        cells = " | ".join(names(mod.get(layer, [])) for layer in mlayers)
        out.append(f"| `{m}` | {cells} |")
    if "edges" in t:
        out += ["", "#### Which module may import which module's contract", "",
                "| Module | May import the contract of |", "|---|---|"]
        for m in t["modules"]:
            out.append(f"| `{m}` | {names(t['edges'].get(m, []))} |")
    return "\n".join([begin(root), "", *out, "", end(root)])


def splice(text, root, block):
    b, e = text.find(f"<!-- layering:begin {root} "), text.find(end(root))
    if b < 0 or e < b:
        raise ValueError(f"the rule file has no generated block for {root} between its markers")
    return text[:b] + block + text[e + len(end(root)):]


def load(path):
    with open(path) as fh:
        return json.load(fh)


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--check", action="store_true")
    ap.add_argument("--print", dest="show", action="store_true")
    ap.add_argument("--root", action="append", help="a root (repeatable); default: every root")
    ap.add_argument("--table", help="replaces the layering.json of the one --root named")
    ap.add_argument("--rule", default=RULE)
    a = ap.parse_args(argv)
    roots = a.root or list(ROOTS)
    if a.table and len(roots) != 1:
        print("layering-rule: --table needs exactly one --root", file=sys.stderr)
        return 2
    try:
        blocks = {r: render(r, load(a.table or os.path.join(ROOT, r, "layering.json"))) for r in roots}
        if a.show:
            print("\n\n".join(blocks.values()))
            return 0
        with open(a.rule) as fh:
            text = fh.read()
        new = text
        for r, block in blocks.items():
            new = splice(new, r, block)
    except (OSError, ValueError, KeyError, json.JSONDecodeError) as e:
        print(f"layering-rule: {e}", file=sys.stderr)
        return 2
    if a.check:
        if new != text:
            print(f"{a.rule}: a printed table differs from its layering.json; run layering-rule.py", file=sys.stderr)
            return 1
        return 0
    if new != text:
        with open(a.rule, "w") as fh:
            fh.write(new)
    return 0


if __name__ == "__main__":
    sys.exit(main())

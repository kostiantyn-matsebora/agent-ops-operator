#!/usr/bin/env python3
"""Print the manager's layer table into `.claude/rules/layering.md`.

`platform/manager/layering.json` is the one machine-readable statement of the
layout (manager-modulith design D10). The rule file an author reads must not
state it a second time by hand, so the table in it is GENERATED from the data
and this script is the only writer.

    layering-rule.py           rewrite the block between the markers
    layering-rule.py --check   exit 1 when the printed block differs from the data
    layering-rule.py --print   write the block to stdout

Exit status: 0 in sync, 1 out of sync (--check), 2 unreadable input.
"""
import argparse
import json
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
TABLE = os.path.join(ROOT, "platform", "manager", "layering.json")
RULE = os.path.join(ROOT, ".claude", "rules", "layering.md")
BEGIN = "<!-- layering:begin (generated from platform/manager/layering.json by .github/scripts/layering-rule.py, never hand-edited) -->"
END = "<!-- layering:end -->"


def names(items):
    return ", ".join(f"`{i}`" for i in items) if items else "none"


def render(t):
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
            "| Group | Packages |", "|---|---|"]
    for g in ("main", "crd", "kernel", "foundation", "harness"):
        out.append(f"| `{g}` | {names(t[g])} |")
    out += ["", "#### The modules", "",
            "| Module | Composition | Contract | Trigger | Handler | Store | Domain |",
            "|---|---|---|---|---|---|---|"]
    for m, mod in t["modules"].items():
        cells = " | ".join(names(mod.get(layer, [])) for layer in
                           ("composition", "contract", "trigger", "handler", "store", "domain"))
        out.append(f"| `{m}` | {cells} |")
    return "\n".join([BEGIN, "", *out, "", END])


def splice(text, block):
    b, e = text.find("<!-- layering:begin"), text.find(END)
    if b < 0 or e < b:
        raise ValueError("the rule file has no generated block between its markers")
    return text[:b] + block + text[e + len(END):]


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--check", action="store_true")
    ap.add_argument("--print", dest="show", action="store_true")
    ap.add_argument("--table", default=TABLE)
    ap.add_argument("--rule", default=RULE)
    a = ap.parse_args(argv)
    try:
        with open(a.table) as fh:
            block = render(json.load(fh))
        if a.show:
            print(block)
            return 0
        with open(a.rule) as fh:
            text = fh.read()
        new = splice(text, block)
    except (OSError, ValueError, KeyError, json.JSONDecodeError) as e:
        print(f"layering-rule: {e}", file=sys.stderr)
        return 2
    if a.check:
        if new != text:
            print(f"{a.rule}: the printed table differs from {a.table}; run layering-rule.py", file=sys.stderr)
            return 1
        return 0
    if new != text:
        with open(a.rule, "w") as fh:
            fh.write(new)
    return 0


if __name__ == "__main__":
    sys.exit(main())

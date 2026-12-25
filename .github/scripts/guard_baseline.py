"""The baseline the manager-modulith checks share (design D11).

A baseline is a list of KNOWN violations, one string key each. While the branch
moves the manager into its modules, a check runs against it:

  - a violation whose key is NOT in the baseline fails (nothing new gets in),
  - a baseline key that NO LONGER occurs fails (the baseline only shrinks).

The last task of the change deletes the baseline files and this module, and the
checks lose their `--baseline` flag. A check run without the flag has no exception
path, so deleting the flag IS the end state.

The key never carries a line number, so an edit above a violation does not
invalidate its entry.
"""

import json


def load(path):
    with open(path) as fh:
        data = json.load(fh)
    entries = data.get("entries")
    if not isinstance(entries, list) or not all(isinstance(e, str) for e in entries):
        raise ValueError(f"{path}: `entries` must be a list of strings")
    if len(set(entries)) != len(entries):
        raise ValueError(f"{path}: an entry is listed twice")
    return set(entries)


def write(path, comment, keys):
    with open(path, "w") as fh:
        json.dump({"comment": comment, "entries": sorted(keys)}, fh, indent=2)
        fh.write("\n")


def compare(found, baseline):
    """-> (new, stale): keys found but unknown, and keys known but gone."""
    return sorted(set(found) - baseline), sorted(baseline - set(found))

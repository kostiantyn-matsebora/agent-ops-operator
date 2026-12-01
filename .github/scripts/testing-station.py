#!/usr/bin/env python3
"""The testing station's adapter: the facts in, the machine's answer acted on.

`conveyor.py` decides. This reads the facts, asks, and writes the labels and the one
report. It runs no model. The workflow `conveyor-testing.yml` runs the sessions between
these steps.

  begin         the pull request's issue, its standing grant, the station label, the round
                number and the station's ceiling. The implement -> testing hand-over happens here.
  judge         the tiers' coverage and test outcomes -> verdicts, the report on the issue,
                and the station's ending (passed, continue or capped), written as step outputs.
  record-round  one marker comment on the ISSUE per round in which a model ran: the budget's counter.
  check-patch   a session's patch against its role (tester: test files only, fixer: no
                tester-authored file). Exits 4 on a refusal.
  check-tree    the same refusals over the working tree, for an agent that edits in place. Exits 4.
  real-model    whether the change needs a real model (the path floor and the session's judgement),
                and whether the credential is set. Exits 6 when it is needed and absent.
  models        the tester's model against the author's. Exits 5 when they are not independent.

THE BUDGET IS COUNTED FROM THE ISSUE'S COMMENTS, as the fixing loop's is counted from the
pull request's: no store, so a re-run or a second runner reads the same number. The station
has its OWN markers (`testing.round_marker`, `testing.grant_marker`) so a fixing round never
spends it and it never spends the fixing loop's.
"""
from __future__ import annotations

import argparse
import json
import pathlib
import subprocess
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import conveyor  # noqa: E402
import conveyor_io as io  # noqa: E402


def _load_report():
    import importlib.util
    spec = importlib.util.spec_from_file_location("testing_report", pathlib.Path(__file__).with_name("testing-report.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


report = _load_report()

REPORT_DIR = pathlib.Path("coverage-report")
TRAILER = "Conveyor-Tester: true"


def issue_of(body: str) -> int | None:
    import re
    m = re.search(r"\b(?:Refs|Closes)\s+#(\d+)", body or "")
    return int(m.group(1)) if m else None


def comments(repo: str, issue: int) -> list:
    raw = io.gh("api", f"repos/{repo}/issues/{issue}/comments", "--paginate")
    return io.parse_paginated(raw)


def budget(vocab: dict, thread: list) -> tuple[int, int]:
    """(rounds used, ceiling) for the station, from the issue's comments."""
    t = vocab["testing"]
    used = conveyor.count_marked(thread, t["round_marker"])
    grants = conveyor.count_marked(thread, t["grant_marker"])
    return used, conveyor.testing_cap(t["max_rounds"], grants)


def tester_authored(base: str) -> list:
    """Files the tester committed on this branch, found by the trailer its commits carry."""
    out = subprocess.run(["git", "log", f"origin/{base}..HEAD", "--format=", "--name-only", "--grep", TRAILER],
                         capture_output=True, text=True, check=False).stdout
    return sorted({f for f in out.splitlines() if f})


def patch_paths(patch: pathlib.Path) -> list:
    try:
        out = subprocess.run(["git", "apply", "--numstat", "-z", str(patch)], capture_output=True, text=True,
                             check=True).stdout
    except subprocess.CalledProcessError as exc:
        raise SystemExit(f"refused: git cannot read the patch {patch}: {(exc.stderr or '').strip()[:200]}")
    paths = []
    for rec in out.split("\0"):
        parts = rec.split("\t")
        if len(parts) == 3 and parts[2]:
            paths.append(parts[2])
    return paths


def cmd_begin(args, vocab) -> int:
    view = io.rest_pr(args.repo, args.pr)
    issue = issue_of(view.get("body") or "")
    same = (not view.get("isCrossRepository")) and (view.get("headRefName") or "").startswith("change/")
    if not (same and issue and view.get("state") == "OPEN"):
        print("not an open same-repository change/* pull request naming an issue: nothing to test")
        io.write_output("active", "false")
        return 0
    labels = io.rest_labels(args.repo, issue)
    grant = conveyor.standing_grant(vocab, labels, "testing")
    if grant is None:
        print(f"#{issue} carries no standing instruction: the testing station does not start unattended")
        io.write_output("active", "false")
        return 0
    state = vocab["station_labels"]
    if state["implement"] in labels:
        io.apply_events(args.repo, issue, station_event="testing:start", vocabulary_path=args.vocabulary)
        print(f"#{issue}: implement -> testing")
    elif state["testing"] not in labels and state["stalled"] not in labels:
        print(f"#{issue} is not at the testing station")
        io.write_output("active", "false")
        return 0
    resumed = False
    thread = comments(args.repo, issue)
    used, cap = budget(vocab, thread)
    keep = vocab["keep_going_label"]
    pr_labels = {l.get("name") for l in view.get("labels") or []}
    if used >= cap and keep in pr_labels:
        # CONSUMED ONLY WHEN IT TAKES EFFECT: the station was out of rounds and a person asked for more.
        io.rest_comment(args.repo, issue, f"{vocab['testing']['grant_marker']}\n`{keep}` grants another "
                   f"{vocab['testing']['max_rounds']} testing rounds.")
        try:
            io.gh("api", "--method", "DELETE", f"repos/{args.repo}/issues/{args.pr}/labels/{keep}")
        except RuntimeError as exc:
            print(f"::warning::`{keep}` could not be removed from #{args.pr} ({exc}): it may grant rounds again")
        if state["stalled"] in labels:
            io.apply_events(args.repo, issue, station_event="testing:resume", vocabulary_path=args.vocabulary)
        used, cap = budget(vocab, comments(args.repo, issue))
        resumed = True
    elif state["stalled"] in labels:
        print(f"#{issue} is stalled, and no `{keep}` asks for more testing rounds")
        io.write_output("active", "false")
        return 0
    if used >= cap and state["testing"] in io.rest_labels(args.repo, issue):
        # THE STATE MUST NOT CONTRADICT ITS OWN BUDGET. A station at `testing` with every round spent
        # and no grant to take would otherwise sit there, firing nothing, while the fixing loop
        # waits behind it. It is capped: `stalled`, and a person is told how to grant more.
        io.apply_events(args.repo, issue, station_event="testing:capped", vocabulary_path=args.vocabulary)
        io.rest_comment(args.repo, issue, f"The testing station spent its {cap} rounds. It is stalled; "
                   f"`{keep}` on pull request #{args.pr} grants another {vocab['testing']['max_rounds']}.")
        print(f"#{issue}: {used} of {cap} testing rounds used; stalled")
        io.write_output("active", "false")
        return 0
    # A SESSION OF AN EARLIER ROUND IS OVER, SO THIS START MAY FIRE ANOTHER. The fire record is
    # permanent; whether a session is AT WORK is read from the thread, and a station returned to
    # `testing` after its last round ended (a new head, a base merge) has none (#547).
    fire_marker, round_marker = io.FIRE_MARKERS["testing"], vocab["testing"]["round_marker"]
    ended = (not conveyor.testing_session_at_work(thread, fire_marker, round_marker)
             and any(fire_marker in (c.get("body") or "") for c in thread))
    io.write_output("restart", "true" if (resumed or ended) else "false")
    io.write_output("active", "true")
    io.write_output("issue", str(issue))
    io.write_output("round", str(used + 1))
    io.write_output("cap", str(cap))
    io.write_output("exhausted", "true" if used >= cap else "false")
    io.write_output("resumed", "true" if resumed else "false")
    print(f"#{issue}: testing round {used + 1} of {cap}")
    return 0


def cmd_judge(args, vocab) -> int:
    covs = {}
    for kv in args.tier_file:
        tier, _, path = kv.partition("=")
        f = pathlib.Path(path)
        covs[tier] = json.loads(f.read_text()) if f.exists() and f.stat().st_size else None
    outcomes = dict(kv.split("=", 1) for kv in args.outcome)
    partial = list(args.partial)
    if outcomes.get("system") == "passed" and "system" not in partial and conveyor.system_run_is_short(
            changed_paths(args.base), vocab["testing"]["agent_facing_paths"], args.system_tier):
        print("the system tier ran on the stub (--system-tier is not `full`), and this change is agent-facing: "
              "it reads as not run. Run it with SYSTEM_TIER=full and the real-model credential.")
        partial.append("system")
    verdict = report.judge(vocab, covs, outcomes, partial=partial)
    work = [conveyor.WorkItem(**w) for w in verdict["work"]]
    d = conveyor.testing_ending(work, args.round, args.cap, changed=args.changed, model_ran=args.model_ran)
    state = {"passed": "passed", "capped": "capped"}.get(d.action, "running")
    body = report.render(vocab, verdict, args.round, args.cap, state)
    REPORT_DIR.mkdir(exist_ok=True)
    (REPORT_DIR / "verdict.json").write_text(json.dumps(verdict, indent=2, sort_keys=True))
    (REPORT_DIR / "report.md").write_text(body)
    print(report.post(vocab, args.issue, body, args.repo))
    if d.station_event:
        io.apply_events(args.repo, args.issue, station_event=d.station_event, vocabulary_path=args.vocabulary)
    if d.action == "capped":
        io.rest_comment(args.repo, args.issue,
                   f"The testing station is stalled: {d.reason}. The report above names what is left. "
                   f"Place `{vocab['keep_going_label']}` on the pull request to grant another "
                   f"{vocab['testing']['max_rounds']} rounds, or take it from here.")
    if d.action == "passed" and args.pr:
        # THE FIXING LOOP STARTS ON THE HEAD THAT PASSED. A pass that pushes nothing fires no CI completion,
        # so nothing would carry the grant: ask for it explicitly.
        # CHECKED, NOT SWALLOWED: a dispatch that failed in a sandbox once left a passed station with no fixing loop
        # and nothing said so. A failure is told on the issue, with the command that does it.
        # `--ref` IS EXPLICIT, NEVER LEFT FOR `gh` TO RESOLVE: with none given, `gh workflow run` resolves the
        # repository's default branch through GraphQL, which a cloud session's sandbox refuses outright (#571).
        ref, step = None, "resolving the default branch"
        try:
            ref = io.rest_default_branch(args.repo)
            step = "dispatching the workflow"
            io.gh("workflow", "run", "remote-implement.yml", "--repo", args.repo, "--ref", ref,
                  "-f", f"carry_fix_pr={args.pr}")
        except RuntimeError as e:
            # An unresolved ref is left out of the command rather than shown as a placeholder: a person's
            # shell is not the sandbox, so `gh` resolves the default branch itself there.
            ref_arg = f" --ref {ref}" if ref else ""
            io.rest_comment(args.repo, args.issue,
                            f"The station passed, but asking for the fixing loop's carry on #{args.pr} failed "
                            f"while {step}: {e}. "
                            f"Run `gh workflow run remote-implement.yml --repo {args.repo}{ref_arg} "
                            f"-f carry_fix_pr={args.pr}`, or wait for the sweep.")
            print(f"carry dispatch failed: {e}")
    io.write_output("ending", d.action)
    io.write_output("tester_work", "true" if any(w.session == "tester" for w in work) else "false")
    io.write_output("fixer_work", "true" if any(w.session == "fixer" for w in work) else "false")
    print(f"testing round {args.round}: {d.action}: {d.reason}")
    return 0


def cmd_record_round(args, vocab) -> int:
    io.rest_comment(args.repo, args.issue, f"{vocab['testing']['round_marker']} {args.round} -->\n"
               f"Testing round {args.round} ran a session. This comment counts it against the station's budget.")
    return 0


def cmd_check_patch(args, vocab) -> int:
    paths = patch_paths(args.patch)
    if args.role == "tester":
        bad = conveyor.tester_patch_refusals(paths, vocab["testing"]["test_paths"])
        why = "the tester writes test files only"
    else:
        bad = conveyor.fixer_patch_refusals(paths, tester_authored(args.base))
        why = "a test the tester wrote is disputed, never edited"
    if bad:
        print(f"refused: {why}. Paths: {', '.join(bad)}")
        return 4
    print(f"the {args.role}'s patch touches {len(paths)} path(s), all allowed")
    return 0


def changed_paths(base: str) -> list:
    """The paths this branch changes against `origin/<base>`. Either `master` or `origin/master` names it.

    A BASE THAT DOES NOT RESOLVE IS AN ERROR, NEVER AN EMPTY LIST. `--base origin/master` once became
    `origin/origin/master`, a ref that does not exist, and `git diff` printed nothing: no changed path read
    as no agent-facing path, and a change that needs a real model was waved through on the stub."""
    base = base.removeprefix("origin/")
    ref = f"origin/{base}"
    ok = subprocess.run(["git", "rev-parse", "--verify", "--quiet", ref], capture_output=True, text=True, check=False)
    if ok.returncode != 0:
        raise SystemExit(f"error: the base {ref!r} does not resolve here. Run `git fetch origin {base}` and name the "
                         f"branch (`--base {base}`), not the ref.")
    out = subprocess.run(["git", "diff", "--name-only", f"{ref}...HEAD"], capture_output=True, text=True, check=False).stdout
    return [p for p in out.splitlines() if p]


def porcelain_paths(raw: str) -> set:
    """Paths out of `git status --porcelain -z`. A rename or copy is TWO records, `XY new` then the bare
    old path, so a fixed `rec[3:]` turned the old name into a path with its first three letters cut off."""
    paths, recs, i = set(), raw.split("\0"), 0
    while i < len(recs):
        rec = recs[i]
        i += 1
        if len(rec) <= 3:
            continue
        paths.add(rec[3:])
        if rec[0] in "RC" or rec[1] in "RC":
            if i < len(recs) and recs[i]:
                paths.add(recs[i])
            i += 1
    return paths


def cmd_check_tree(args, vocab) -> int:
    """After an agent has edited the working tree: which uncommitted paths its role refuses.
    A role is judged by what it TOUCHED, since the agent edits in place and writes no patch."""
    out = subprocess.run(["git", "status", "--porcelain", "-z", "-uall"], capture_output=True, text=True, check=True).stdout
    paths = sorted(porcelain_paths(out))
    if args.role == "tester":
        bad = conveyor.tester_patch_refusals(paths, vocab["testing"]["test_paths"])
        why = "the tester writes test files only"
    else:
        bad = conveyor.fixer_patch_refusals(paths, tester_authored(args.base))
        why = "a test the tester wrote is disputed, never edited"
    if bad:
        print(f"refused: {why}. Paths: {', '.join(bad)}")
        return 4
    print(f"the {args.role} touched {len(paths)} path(s), all allowed")
    return 0


def cmd_real_model(args, vocab) -> int:
    """Whether this change needs a real model, from the diff and the session's judgement. Exits 6 on `stop`.
    The credential is only ever tested for PRESENCE: its value is never read into this program's output."""
    import os
    t = vocab["testing"]
    # TWO NAMES, because a cloud session STRIPS `CLAUDE_CODE_OAUTH_TOKEN` (the platform owns that name for
    # its own login), so the cloud environment stores the credential as `credential_env` instead.
    # A workstation or CI has the vendor's own name. Presence of either is the whole of the test.
    names = [t["credential_env"], t.get("credential_env_fallback", "")]
    present = any(n and os.environ.get(n, "").strip() for n in names)
    d = conveyor.real_model_gate(changed_paths(args.base), t["agent_facing_paths"], args.session_requires, present)
    io.write_output("real_model", d.action)
    print(f"real model: {d.action}: {d.reason}")
    return 6 if d.action == "stop" else 0


def cmd_models(args, vocab) -> int:
    tester = args.tester or vocab["testing"]["tester_model"]
    if not conveyor.models_independent(tester, args.author):
        print(f"refused: the tester model ({tester or 'unset'}) is not independent of the author model "
              f"({args.author or 'unset'}). Set AUTHOR_MODEL, in the cloud environment, to the model the implement routine runs on.")
        return 5
    print(f"the tester ({tester}) is not the author ({args.author})")
    return 0


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--vocabulary", type=pathlib.Path, default=io.DEFAULT_VOCABULARY)
    sub = ap.add_subparsers(dest="cmd", required=True)

    b = sub.add_parser("begin")
    b.add_argument("--repo", required=True); b.add_argument("--pr", type=int, required=True)

    j = sub.add_parser("judge")
    j.add_argument("--repo", required=True); j.add_argument("--issue", type=int, required=True)
    j.add_argument("--round", type=int, required=True); j.add_argument("--cap", type=int, required=True)
    j.add_argument("--pr", type=int, default=0, help="the pull request: a passing station asks for the fixing loop's carry on it")
    j.add_argument("--tier-file", action="append", default=[], metavar="TIER=FILE")
    j.add_argument("--outcome", action="append", default=[], metavar="TIER=passed|failed|skipped")
    j.add_argument("--no-change", dest="changed", action="store_false")
    j.add_argument("--partial", action="append", default=[], metavar="TIER",
                   help="a tier whose numbers come from a partial re-run: it cannot be passed, only a full run can")
    j.add_argument("--no-model", dest="model_ran", action="store_false")
    j.add_argument("--base", default="master", help="the branch the change merges into, for the agent-facing check")
    j.add_argument("--system-tier", default="", help="the SYSTEM_TIER the system run used: an agent-facing change passes only on `full`")

    r = sub.add_parser("record-round")
    r.add_argument("--repo", required=True); r.add_argument("--issue", type=int, required=True)
    r.add_argument("--round", type=int, required=True)

    c = sub.add_parser("check-patch")
    c.add_argument("--role", choices=["tester", "fixer"], required=True)
    c.add_argument("--patch", type=pathlib.Path, required=True)
    c.add_argument("--base", default="master")

    t = sub.add_parser("check-tree")
    t.add_argument("--role", choices=["tester", "fixer"], required=True)
    t.add_argument("--base", default="master")

    rm = sub.add_parser("real-model")
    rm.add_argument("--base", default="master")
    rm.add_argument("--session-requires", action="store_true",
                    help="the session judged the model's behaviour relevant beyond the path floor")

    m = sub.add_parser("models")
    m.add_argument("--author", default="")
    m.add_argument("--tester", default="")

    args = ap.parse_args(argv)
    vocab = io.vocabulary(args.vocabulary)
    return {"begin": cmd_begin, "judge": cmd_judge, "record-round": cmd_record_round,
            "check-patch": cmd_check_patch, "check-tree": cmd_check_tree, "real-model": cmd_real_model,
            "models": cmd_models}[args.cmd](args, vocab)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except RuntimeError as exc:
        print(f"::error::{exc}", file=sys.stderr)
        sys.exit(1)

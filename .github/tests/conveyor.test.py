#!/usr/bin/env python3
"""The conveyor's state machine, over every state, event and combination of facts.

THE MACHINE IS THE RULE, SO THE TEST IS THE RULE'S TABLE. Each block enumerates
what a table or a decision reads and asserts the invariant that must hold for
ALL of it, then names the scenarios measured broken on #248, #254 and #255 as
single cases. Nothing here touches the network or a file: the machine has no I/O.
"""
from __future__ import annotations

import io
import itertools
import json
import pathlib
import sys
import unittest
from contextlib import redirect_stdout

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
import conveyor as c  # noqa: E402

VOCAB_PATH = pathlib.Path(__file__).resolve().parents[1] / "review-triage.json"
V = json.loads(VOCAB_PATH.read_text())
RUN, IMPL, ARCH, FIX, KEEP = (V["run_label"], V["implement_label"], V["archive_label"],
                              V["approve_label"], V["keep_going_label"])

WRITER = c.Placer("maintainer", "write")
READER = c.Placer("stranger", "read")
BOT = c.Placer(c.WORKFLOW_BOT, bot=True)


# ==== the two machines ==========================================================================

class TheStationMachine(unittest.TestCase):
    def test_every_state_and_event_pair_is_defined(self):
        for s, e in itertools.product(c.STATION_STATES, c.STATION_EVENTS):
            self.assertIn((s, e), c.STATION_TABLE)
            nxt = c.station_next(s, e)
            self.assertTrue(nxt is None or nxt in c.STATION_STATES, (s, e, nxt))
        self.assertEqual(len(c.STATION_STATES) * len(c.STATION_EVENTS), len(c.STATION_TABLE))

    def test_done_is_terminal(self):
        for e in c.STATION_EVENTS:
            self.assertIsNone(c.station_next("done", e))

    def test_no_event_moves_a_state_to_none_and_none_is_only_the_start(self):
        for s, e in itertools.product(c.STATION_STATES, c.STATION_EVENTS):
            self.assertNotEqual("none", c.station_next(s, e))

    def test_an_implement_session_never_regresses_the_archive_station(self):
        self.assertIsNone(c.station_next("archive", "fire:implement"))
        for s in ("none", "implement", "fix", "merge", "stalled"):
            self.assertEqual("implement", c.station_next(s, "fire:implement"))

    def test_every_state_is_reachable_from_none(self):
        seen, frontier = {"none"}, ["none"]
        while frontier:
            s = frontier.pop()
            for e in c.STATION_EVENTS:
                n = c.station_next(s, e)
                if n and n not in seen:
                    seen.add(n); frontier.append(n)
        self.assertEqual(set(c.STATION_STATES), seen)

    def test_unknown_pairs_are_errors_not_silence(self):
        with self.assertRaises(ValueError):
            c.station_next("archive", "vanish")
        with self.assertRaises(ValueError):
            c.station_next("limbo", "round:start")

    def test_the_whole_opsx_line_walks_from_proposal_to_done(self):
        walk = [("none", "fire:implement", "implement"), ("implement", "round:start", "fix"),
                ("fix", "pr:green", "merge"), ("merge", "merge:proposal_or_apply", "implement"),
                ("implement", "fire:implement", "implement"), ("implement", "round:start", "fix"),
                ("fix", "pr:green", "merge"), ("merge", "merge:finished_carried", "archive"),
                ("archive", "round:start", "fix"), ("fix", "pr:green", "merge"),
                ("merge", "merge:archive_pr", "done")]
        for start, event, want in walk:
            self.assertEqual(want, c.station_next(start, event), (start, event))

    def test_a_merge_with_nothing_to_carry_is_stalled_and_resumes_by_fire(self):
        self.assertEqual("stalled", c.station_next("merge", "merge:finished_stalled"))
        self.assertEqual("archive", c.station_next("stalled", "fire:archive"))

    def test_the_plain_lane_ends_at_the_merge(self):
        self.assertEqual("done", c.station_next("merge", "merge:plain"))


class TheLoopMachine(unittest.TestCase):
    def test_every_state_and_event_pair_is_defined(self):
        for s, e in itertools.product(c.LOOP_STATES, c.LOOP_EVENTS):
            self.assertIn((s, e), c.LOOP_TABLE)
            nxt = c.loop_next(s, e)
            self.assertTrue(nxt is None or nxt in c.LOOP_STATES, (s, e, nxt))
        self.assertEqual(len(c.LOOP_STATES) * len(c.LOOP_EVENTS), len(c.LOOP_TABLE))

    def test_a_round_owns_the_label_while_it_runs(self):
        for e in ("ci:green_clean", "thread:opened"):
            self.assertIsNone(c.loop_next("running", e), e)

    def test_an_ending_sets_its_state_from_anywhere(self):
        for s in c.LOOP_STATES:
            self.assertEqual("mergeable", c.loop_next(s, "end:mergeable"))
            self.assertEqual("waiting", c.loop_next(s, "end:waiting"))
            self.assertEqual("stalled", c.loop_next(s, "end:stalled"))
            self.assertEqual("capped", c.loop_next(s, "end:capped"))
            self.assertEqual("running", c.loop_next(s, "end:continue"))
            self.assertEqual("running", c.loop_next(s, "round:start"))

    def test_226_a_new_thread_demotes_only_a_mergeable_label_and_to_waiting(self):
        # #259: a thread on a mergeable head is a person's question, so the label says waiting, not stalled
        self.assertEqual("waiting", c.loop_next("mergeable", "thread:opened"))
        for s in ("none", "waiting", "stalled", "capped"):
            self.assertIsNone(c.loop_next(s, "thread:opened"))

    def test_225_a_green_clean_ci_cannot_leave_running_stuck_and_cannot_overwrite_it(self):
        for s in ("none", "waiting", "stalled", "capped", "mergeable"):
            self.assertEqual("mergeable", c.loop_next(s, "ci:green_clean"))
        self.assertIsNone(c.loop_next("running", "ci:green_clean"))

    def test_recovery_only_corrects_a_running_label(self):
        for s in c.LOOP_STATES:
            for e, want in (("recover:waiting", "waiting"), ("recover:capped", "capped")):
                self.assertEqual(want if s == "running" else None, c.loop_next(s, e))

    def test_259_waiting_and_stalled_are_told_apart_by_what_ended_the_round(self):
        # waiting: a person is owed an answer. stalled: the machine stopped on its own.
        self.assertEqual("waiting", c.loop_next("running", "end:waiting"))
        self.assertEqual("stalled", c.loop_next("running", "end:stalled"))
        # a waiting loop is left by a round starting (a comment, the sweep) or a green clean head
        leaving = {e for e in c.LOOP_EVENTS if c.loop_next("waiting", e) not in (None, "waiting")}
        self.assertEqual({"round:start", "end:continue", "end:mergeable", "end:stalled", "end:capped", "ci:green_clean"}, leaving)

    def test_every_state_is_reachable(self):
        seen, frontier = {"none"}, ["none"]
        while frontier:
            s = frontier.pop()
            for e in c.LOOP_EVENTS:
                n = c.loop_next(s, e)
                if n and n not in seen:
                    seen.add(n); frontier.append(n)
        self.assertEqual(set(c.LOOP_STATES), seen)

    def test_capped_is_left_only_by_a_new_round_or_a_green_clean_head(self):
        leaving = {e for e in c.LOOP_EVENTS if c.loop_next("capped", e) not in (None, "capped")}
        self.assertEqual({"round:start", "end:continue", "end:mergeable", "end:waiting", "end:stalled", "ci:green_clean"}, leaving)

    def test_a_full_fixing_loop_walk(self):
        walk = [("none", "ci:green_clean", "mergeable"), ("mergeable", "thread:opened", "waiting"),
                ("waiting", "round:start", "running"), ("running", "end:continue", "running"),
                ("running", "end:waiting", "waiting"), ("waiting", "round:start", "running"),
                ("running", "end:stalled", "stalled"), ("stalled", "round:start", "running"),
                ("running", "end:capped", "capped"), ("capped", "round:start", "running"),
                ("running", "end:mergeable", "mergeable")]
        for start, event, want in walk:
            self.assertEqual(want, c.loop_next(start, event), (start, event))


# ==== the grant rule ============================================================================

class TheGrantRule(unittest.TestCase):
    def test_run_stands_for_every_station(self):
        for station, closes in itertools.product(("fix", "archive", "implement"), (False, True)):
            self.assertEqual(RUN, c.standing_grant(V, {RUN}, station, closes))
            self.assertEqual(RUN, c.standing_grant(V, {RUN, ARCH}, station, closes))

    def test_archive_stands_for_the_archive_station_and_the_archive_pull_requests_fix_alone(self):
        for station, closes in itertools.product(("fix", "archive", "implement"), (False, True)):
            want = ARCH if (station == "archive" or (station == "fix" and closes)) else None
            self.assertEqual(want, c.standing_grant(V, {ARCH}, station, closes), (station, closes))

    def test_nothing_else_is_a_grant(self):
        for station, closes in itertools.product(("fix", "archive", "implement"), (False, True)):
            self.assertIsNone(c.standing_grant(V, {"opsx:review", "station:fix", IMPL, FIX, KEEP}, station, closes))


# ==== the decisions =============================================================================

ISSUE_LABELS = (frozenset(), frozenset({RUN}), frozenset({ARCH}), frozenset({RUN, ARCH}), frozenset({IMPL}), frozenset({"opsx:review"}))
FIRED = (frozenset(), frozenset({"implement"}), frozenset({"archive"}), frozenset({"implement", "archive"}))


def lines():
    for labels, lane, finished, fired, open_pr in itertools.product(ISSUE_LABELS, ("opsx", "plain"), (False, True), FIRED, (False, True)):
        yield c.Line(labels, lane, finished, fired, open_pr)


def pull_requests(state="OPEN", labels=frozenset({FIX})):
    for same, refs, closes, review, thread, ci in itertools.product(
            (True, False), (None, 51), (None, 51), (False, True), (False, True), ("success", "failure")):
        yield c.PullRequest(same, state, labels, refs, closes, review, thread, ci, fork=not same)


class TheFire(unittest.TestCase):
    def expected(self, label, line, placer, grant_placer=None):
        if label not in (RUN, IMPL, ARCH):
            return "ignore", None
        if placer.bot and (RUN not in line.issue_labels or grant_placer is None or not grant_placer.may_push):
            return "refuse", label
        if not placer.bot and not placer.may_push:
            return "refuse", label
        station = "archive" if (label == ARCH or (label == RUN and line.lane == "opsx" and line.change_finished)) else "implement"
        if station == "archive" and (line.lane != "opsx" or not line.change_finished):
            return "refuse", label if label == ARCH else ""
        if station in line.fired and (placer.bot or line.open_pr_from_change):
            return "skip", station
        return "fire", station

    def test_every_combination(self):
        for label, line, placer, grant in itertools.product((RUN, IMPL, ARCH, "bug"), lines(), (WRITER, READER, BOT), (WRITER, READER, None)):
            d = c.fire(V, label, line, placer, grant)
            action, extra = self.expected(label, line, placer, grant)
            with self.subTest(label=label, line=line, placer=placer.login, grant=grant and grant.login):
                self.assertEqual(action, d.action, d.reason)
                if action == "refuse":
                    self.assertEqual(extra, d.remove_label)
                if action in ("fire", "skip"):
                    self.assertEqual(extra, d.station)
                if action == "fire":
                    self.assertEqual(f"fire:{extra}", d.station_event)
                else:
                    self.assertEqual("", d.station_event)

    def test_default_never_restarts_a_fired_station_from_a_bot(self):
        """`restart_ok` defaults False, so every ordinary bot-carried path (a label event,
        `carry_fix`'s fix station) is unaffected: still skip, never fire, once fired."""
        line = c.Line(frozenset({RUN}), "opsx", False, frozenset({"implement"}), False)
        self.assertEqual("skip", c.fire(V, RUN, line, BOT, WRITER).action)

    def test_259_restart_ok_is_the_one_exception_carry_archive_asks_for(self):
        """#53: an apply merge is proof the previous implement session finished its phase,
        not a bot independently deciding a session died -- carry_archive already re-checked
        open_pr_from_change before asking for this, so restart_ok lets it through where the
        ordinary bot wall (above) still refuses everything else."""
        fired_not_open = c.Line(frozenset({RUN}), "opsx", False, frozenset({"implement"}), False)
        d = c.fire(V, RUN, fired_not_open, BOT, WRITER, restart_ok=True)
        self.assertEqual(("fire", "implement", "fire:implement"), (d.action, d.station, d.station_event))
        # STILL A SESSION AT WORK: restart_ok never overrides the open-pull-request check
        fired_open = c.Line(frozenset({RUN}), "opsx", False, frozenset({"implement"}), True)
        self.assertEqual("skip", c.fire(V, RUN, fired_open, BOT, WRITER, restart_ok=True).action)
        # `restart_ok` RELAXES THE WALL FOR WHATEVER STATION `fire` WAS ASKED ABOUT --
        # it is `carry_archive`'s ONLY caller that ever passes it true, and it only ever
        # asks about `implement`, so the archive station never sees it in practice, not
        # because `fire` singles the station out.
        finished_fired = c.Line(frozenset({RUN}), "opsx", True, frozenset({"archive"}), False)
        self.assertEqual("fire", c.fire(V, RUN, finished_fired, BOT, WRITER, restart_ok=True).action)
        # NEVER WITHOUT THE STANDING GRANT: the wall one level up still applies first
        no_run = c.Line(frozenset(), "opsx", False, frozenset({"implement"}), False)
        self.assertEqual("refuse", c.fire(V, RUN, no_run, BOT, WRITER, restart_ok=True).action)

    def test_an_unfinished_change_never_reaches_the_archive_station(self):
        for label, line, placer in itertools.product((RUN, IMPL, ARCH), lines(), (WRITER, BOT)):
            d = c.fire(V, label, line, placer, WRITER)
            if d.action in ("fire", "skip") and d.station == "archive":
                self.assertTrue(line.change_finished and line.lane == "opsx")

    def test_255_run_placed_after_the_proposal_merged_fires_implement_not_archive(self):
        line = c.Line(frozenset({RUN, "opsx:proposed"}), "opsx", change_finished=False)
        d = c.fire(V, RUN, line, WRITER)
        self.assertEqual(("fire", "implement"), (d.action, d.station))

    def test_run_placed_after_the_change_merged_fires_the_archive_station(self):
        line = c.Line(frozenset({RUN, "opsx:review"}), "opsx", change_finished=True)
        d = c.fire(V, RUN, line, WRITER)
        self.assertEqual(("fire", "archive"), (d.action, d.station))

    def test_a_carried_placement_needs_the_person_behind_it_to_still_push(self):
        line = c.Line(frozenset({RUN}), "opsx", change_finished=False)
        self.assertEqual("fire", c.fire(V, RUN, line, BOT, WRITER).action)
        for grant in (READER, None):
            d = c.fire(V, RUN, line, BOT, grant)
            self.assertEqual(("refuse", RUN), (d.action, d.remove_label))

    def test_a_dead_session_is_restarted_by_a_person_and_never_by_a_carry(self):
        base = dict(issue_labels=frozenset({RUN}), lane="opsx", change_finished=False, fired=frozenset({"implement"}))
        self.assertEqual("fire", c.fire(V, RUN, c.Line(**base, open_pr_from_change=False), WRITER).action)
        self.assertEqual("skip", c.fire(V, RUN, c.Line(**base, open_pr_from_change=False), BOT, WRITER).action)
        self.assertEqual("skip", c.fire(V, RUN, c.Line(**base, open_pr_from_change=True), WRITER).action)


class TheCarries(unittest.TestCase):
    def test_fix_is_carried_exactly_where_the_grant_stands_for_this_pull_request(self):
        for pr, line, placer in itertools.product(pull_requests(), lines(), (WRITER, READER, None)):
            d = c.carry_fix(V, pr, line, placer)
            with self.subTest(pr=pr, labels=sorted(line.issue_labels), placer=placer and placer.login):
                grant = c.standing_grant(V, line.issue_labels, "fix", pr.closes is not None)
                if not pr.same_repo_change_branch or (pr.refs is None and pr.closes is None) \
                        or grant is None or placer is None or not placer.may_push:
                    self.assertEqual("nothing", d.action)
                    continue
                self.assertEqual(("carry", grant), (d.action, d.grant))
                self.assertEqual(pr.review_completed, d.dispatch_round, "dispatch only after the review completed")
                green = pr.ci_conclusion == "success" and not pr.thread_open
                self.assertEqual(("ci:green_clean", "pr:green") if green else ("", ""), (d.loop_event, d.station_event))

    def test_archive_is_carried_only_for_a_finished_change_with_the_standing_instruction(self):
        for pr, line, placer in itertools.product(pull_requests("MERGED", frozenset()), lines(), (WRITER, READER, None)):
            d = c.carry_archive(V, pr, line, placer)
            with self.subTest(pr=pr, line=line, placer=placer and placer.login):
                if not pr.same_repo_change_branch:
                    self.assertEqual(("nothing", ""), (d.action, d.station_event))
                elif pr.closes is not None and pr.refs is None:
                    self.assertEqual(("done", "merge:archive_pr"), (d.action, d.station_event))
                elif pr.refs is None:
                    self.assertEqual("nothing", d.action)
                elif line.lane != "opsx":
                    self.assertEqual(("done", "merge:plain"), (d.action, d.station_event))
                elif not line.change_finished:
                    # #53: AN APPLY MERGE RESTARTS IMPLEMENT, the same discipline `fire`
                    # already uses for a person re-placing a label -- fired before and
                    # nothing open is a fresh instruction, fired before and something
                    # still open is a session at work, never fired at all is the
                    # ordinary first start and this function does nothing with it.
                    if RUN not in line.issue_labels:
                        self.assertEqual("nothing", d.action)
                    elif placer is None or not placer.may_push:
                        self.assertEqual("nothing", d.action)
                    elif "implement" not in line.fired:
                        self.assertEqual(("nothing", "merge:proposal_or_apply"), (d.action, d.station_event))
                    elif line.open_pr_from_change:
                        self.assertEqual(("nothing", "merge:proposal_or_apply"), (d.action, d.station_event))
                    else:
                        self.assertEqual(("restart", "implement", RUN, "merge:proposal_or_apply"),
                                         (d.action, d.station, d.grant, d.station_event))
                elif RUN not in line.issue_labels:
                    if ARCH in line.issue_labels:
                        self.assertEqual(("nothing", ""), (d.action, d.station_event))
                    else:
                        self.assertEqual(("stalled", "merge:finished_stalled"), (d.action, d.station_event))
                elif placer is None or not placer.may_push:
                    self.assertEqual("nothing", d.action)
                else:
                    self.assertEqual(("carry", "archive", "merge:finished_carried"), (d.action, d.station, d.station_event))

    def test_whatever_the_carry_carries_the_fire_accepts(self):
        """The carry and the fire agree on the archive station, for every line."""
        for line in lines():
            merged = c.PullRequest(True, "MERGED", frozenset(), refs=51)
            carried = c.carry_archive(V, merged, line, WRITER)
            if carried.action != "carry":
                continue
            after = c.Line(line.issue_labels | {ARCH}, line.lane, line.change_finished, line.fired, line.open_pr_from_change)
            fired = c.fire(V, ARCH, after, BOT, WRITER)
            self.assertIn(fired.action, ("fire", "skip"), fired.reason)
            self.assertEqual("archive", fired.station)

    def test_255_a_proposal_merge_carries_nothing_and_moves_the_line_to_implement(self):
        merged = c.PullRequest(True, "MERGED", frozenset(), refs=255)
        line = c.Line(frozenset({RUN, "opsx:proposed"}), "opsx", change_finished=False)
        d = c.carry_archive(V, merged, line, WRITER)
        self.assertEqual(("nothing", "merge:proposal_or_apply"), (d.action, d.station_event))
        self.assertEqual("implement", c.station_next("merge", d.station_event))


class TheGate(unittest.TestCase):
    def test_a_bot_start_is_accepted_exactly_where_the_grant_stands(self):
        """The #254 invariant, on every path a bot can start a round with a CARRIED label: the grant rule decides."""
        for pr, line, placer in itertools.product(pull_requests(), lines(), (WRITER, READER, None)):
            issue = pr.refs or pr.closes
            grant = c.standing_grant(V, line.issue_labels, "fix", pr.closes is not None) if issue else None
            backed = grant is not None and placer is not None and placer.may_push
            for event in ("labeled", "dispatch"):
                trig = c.Trigger(event, BOT, label=FIX if event == "labeled" else "", mode="all", label_carried=True)
                d = c.gate(V, trig, pr, line, placer)
                with self.subTest(pr=pr, line=line, event=event):
                    if pr.fork:
                        self.assertEqual("refuse", d.action)
                    elif backed:
                        self.assertEqual("round", d.action, d.reason)
                        self.assertEqual(("round:start", "round:start"), (d.loop_event, d.station_event))
                    else:
                        # A carried label whose grant no longer stands comes off, on every path.
                        self.assertEqual(("refuse", FIX), (d.action, d.remove_label))

    def test_325_a_bot_self_dispatch_on_a_label_a_person_placed_directly_needs_no_grant(self):
        """A `conveyor:fix` placed directly by a person authorizes the whole loop on its own.

        `land` self-dispatches the next round as the bot (`trigger.sender.bot`), but when the
        fix label currently on the pull request was placed by a PERSON, not carried forward by
        the workflow, `trigger.label_carried` is False -- and no standing grant is required, on
        any issue state, including one carrying no `conveyor:run`/`conveyor:archive` at all.
        """
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=325)
        for line in (c.Line(frozenset()), c.Line(frozenset({RUN}))):
            trig = c.Trigger("dispatch", BOT, mode="all", label_carried=False)
            d = c.gate(V, trig, pr, line, None)
            self.assertEqual("round", d.action, d.reason)

    def test_whatever_the_carry_carries_the_gate_accepts(self):
        for pr, line, placer in itertools.product(pull_requests(), lines(), (WRITER, READER, None)):
            if c.carry_fix(V, pr, line, placer).action != "carry":
                continue
            for event in ("labeled", "dispatch"):
                d = c.gate(V, c.Trigger(event, BOT, label=FIX, mode="all", label_carried=True), pr, line, placer)
                self.assertEqual("round", d.action, d.reason)

    def test_the_workflow_carries_the_fix_label_and_nothing_else(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX, KEEP}), refs=7)
        line = c.Line(frozenset({RUN}))
        d = c.gate(V, c.Trigger("labeled", BOT, KEEP), pr, line, WRITER)
        self.assertEqual(("refuse", KEEP), (d.action, d.remove_label))

    def test_a_completion_on_a_carried_label_re_checks_the_grant_so_removing_it_stops_the_loop(self):
        """The stop button: take `conveyor:run` off the issue and the next start refuses, removes the carried label and stalls."""
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=248)
        for event in ("review_completed", "ci_completed"):
            standing = c.gate(V, c.Trigger(event, label_carried=True), pr, c.Line(frozenset({RUN})), WRITER)
            withdrawn = c.gate(V, c.Trigger(event, label_carried=True), pr, c.Line(frozenset()), None)
            lost_write = c.gate(V, c.Trigger(event, label_carried=True), pr, c.Line(frozenset({RUN})), READER)
            self.assertEqual("round", standing.action)
            for d in (withdrawn, lost_write):
                self.assertEqual(("refuse", FIX, "end:stalled"), (d.action, d.remove_label, d.loop_event))

    def test_a_completion_on_a_label_a_PERSON_placed_needs_no_grant(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=248)
        for event in ("review_completed", "ci_completed"):
            self.assertEqual("round", c.gate(V, c.Trigger(event, label_carried=False), pr, c.Line(), None).action)

    def test_a_hand_run_in_threads_mode_needs_no_label_and_in_all_mode_needs_the_label_and_the_bound(self):
        unlabelled = c.PullRequest(True, "OPEN", frozenset(), refs=7)
        labelled = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7)
        hand = lambda mode: c.Trigger("dispatch", WRITER, mode=mode)
        self.assertEqual("threads", c.gate(V, hand("threads"), unlabelled, c.Line(), None).action)
        self.assertEqual("none", c.gate(V, hand("all"), unlabelled, c.Line(), None).action)
        self.assertEqual("round", c.gate(V, hand("all"), labelled, c.Line(), None).action)
        capped = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7, rounds_used=5, max_rounds=5)
        self.assertEqual("none", c.gate(V, hand("all"), capped, c.Line(), None).action)

    def test_a_fork_is_refused_on_every_path(self):
        fork = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7, fork=True)
        for trig in (c.Trigger("labeled", WRITER, FIX), c.Trigger("comment", WRITER, comment_is_dispatch=True),
                     c.Trigger("review_completed"), c.Trigger("dispatch", WRITER, mode="threads")):
            self.assertEqual("refuse", c.gate(V, trig, fork, c.Line(), None).action)

    def test_a_non_change_branch_in_this_repository_is_not_a_fork(self):
        """A person may label any same-repository pull request; only the carries need change/*."""
        pr = c.PullRequest(same_repo_change_branch=False, state="OPEN", labels=frozenset({FIX}), refs=None)
        self.assertEqual("round", c.gate(V, c.Trigger("labeled", WRITER, FIX), pr, c.Line(), None).action)

    def test_a_review_or_ci_completion_starts_a_round_only_on_a_labelled_open_pull_request_under_the_bound(self):
        for labels, state, used in itertools.product((frozenset(), frozenset({FIX}), frozenset({FIX, KEEP})),
                                                     ("OPEN", "MERGED", "CLOSED"), (0, 4, 5, 6)):
            pr = c.PullRequest(True, state, labels, refs=7, rounds_used=used, max_rounds=5)
            for event in ("review_completed", "ci_completed"):
                d = c.gate(V, c.Trigger(event), pr, c.Line(), None)
                with self.subTest(labels=sorted(labels), state=state, used=used, event=event):
                    if state != "OPEN" or FIX not in labels:
                        self.assertEqual("none", d.action)
                    elif used >= 5 and KEEP not in labels:
                        self.assertEqual(("none", "end:capped"), (d.action, d.loop_event))
                    else:
                        self.assertEqual("round", d.action)

    def test_the_bound_is_enforced_before_the_round_and_a_grant_extends_it_by_a_full_set(self):
        for grants in (0, 1, 2):
            cap = c.cap_for(5, grants)
            self.assertEqual(5 * (1 + grants), cap)
            under = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7, rounds_used=cap - 1, grants=grants)
            at = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7, rounds_used=cap, grants=grants)
            self.assertEqual("round", c.gate(V, c.Trigger("review_completed"), under, c.Line(), None).action)
            self.assertEqual("none", c.gate(V, c.Trigger("review_completed"), at, c.Line(), None).action)

    def test_248_a_capped_loop_does_not_start_the_round_after_the_cap(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=248, rounds_used=5, max_rounds=5)
        d = c.gate(V, c.Trigger("review_completed"), pr, c.Line(), None)
        self.assertEqual(("none", "end:capped"), (d.action, d.loop_event))

    def test_a_writers_label_starts_a_round_and_a_readers_is_stripped(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7)
        self.assertEqual("round", c.gate(V, c.Trigger("labeled", WRITER, FIX), pr, c.Line(), None).action)
        d = c.gate(V, c.Trigger("labeled", READER, FIX), pr, c.Line(), None)
        self.assertEqual(("refuse", FIX), (d.action, d.remove_label))

    def test_a_comment_is_a_dispatch_only_in_the_stated_form_from_a_writer(self):
        pr = c.PullRequest(True, "OPEN", frozenset(), refs=7)
        self.assertEqual("none", c.gate(V, c.Trigger("comment", WRITER, comment_is_dispatch=False), pr, c.Line(), None).action)
        self.assertEqual("threads", c.gate(V, c.Trigger("comment", WRITER, comment_is_dispatch=True), pr, c.Line(), None).action)
        self.assertEqual("refuse", c.gate(V, c.Trigger("comment", READER, comment_is_dispatch=True), pr, c.Line(), None).action)

    def test_259_a_persons_comment_on_a_WAITING_pull_request_starts_a_round(self):
        waiting = V["loop_labels"]["waiting"]
        on_waiting = c.PullRequest(True, "OPEN", frozenset({FIX, waiting}), refs=7)
        comment = lambda who: c.Trigger("comment", who, comment_is_dispatch=False)
        d = c.gate(V, comment(WRITER), on_waiting, c.Line(), None)
        self.assertEqual(("round", "round:start"), (d.action, d.loop_event))
        # a WRITER's answer, in their own words: the same bound a dispatch and an acceptance carry
        self.assertEqual("none", c.gate(V, comment(READER), on_waiting, c.Line(), None).action)
        # never a bot's comment, never a loop that is not waiting, never without the fix label
        self.assertEqual("none", c.gate(V, comment(BOT), on_waiting, c.Line(), None).action)
        for labels in (frozenset({FIX}), frozenset({FIX, V["loop_labels"]["running"]}),
                       frozenset({FIX, V["loop_labels"]["capped"]}), frozenset({waiting})):
            pr = c.PullRequest(True, "OPEN", labels, refs=7)
            self.assertEqual("none", c.gate(V, comment(WRITER), pr, c.Line(), None).action, sorted(labels))
        # a carried label is re-checked on this path as on every other
        carried = c.Trigger("comment", WRITER, comment_is_dispatch=False, label_carried=True)
        self.assertEqual("round", c.gate(V, carried, on_waiting, c.Line(frozenset({RUN})), WRITER).action)
        gone = c.gate(V, carried, on_waiting, c.Line(frozenset()), None)
        self.assertEqual(("refuse", FIX, "end:stalled"), (gone.action, gone.remove_label, gone.loop_event))
        # the bound still holds
        capped = c.PullRequest(True, "OPEN", frozenset({FIX, waiting}), refs=7, rounds_used=5, max_rounds=5)
        self.assertEqual("none", c.gate(V, comment(WRITER), capped, c.Line(), None).action)

    def test_254_the_archive_pull_request_under_the_archive_grant_alone(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), closes=245)
        line = c.Line(frozenset({ARCH, "opsx:archived"}), "opsx", change_finished=True)
        for event in ("labeled", "dispatch"):
            d = c.gate(V, c.Trigger(event, BOT, label=FIX, label_carried=True), pr, line, WRITER)
            self.assertEqual("round", d.action, d.reason)

    def test_the_archive_grant_does_not_stand_for_an_ordinary_pull_request(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=255)
        line = c.Line(frozenset({ARCH}), "opsx", change_finished=True)
        self.assertEqual("refuse", c.gate(V, c.Trigger("dispatch", BOT, label_carried=True), pr, line, WRITER).action)


class TheGuard(unittest.TestCase):
    def test_the_archive_command_refuses_on_a_running_round_or_an_unanswered_dispute(self):
        for labels, state, running, disputes in itertools.product(
                (frozenset(), frozenset({FIX})), ("OPEN", "MERGED"), (0, 1, 3), (0, 1)):
            pr = c.PullRequest(True, state, labels)
            archive = c.guard(V, pr, running, disputes)
            with self.subTest(labels=sorted(labels), state=state, running=running, disputes=disputes):
                if state != "OPEN" or not labels:
                    self.assertEqual("allow", archive.action)
                    continue
                self.assertEqual("refuse" if (disputes or running) else "allow", archive.action)

    def test_259_the_guard_has_no_ci_purpose_any_more(self):
        # the dispute guard left CI: a check never carries the loop's own conversation
        with self.assertRaises(TypeError):
            c.guard(V, "ci", c.PullRequest(), 0, 0)  # noqa: the old four-argument form

    def test_the_dispute_reading_is_one_function_every_reader_shares(self):
        marker = V["dispute_marker"]
        bot = {"login": "github-actions", "__typename": "Bot"}
        person = {"login": "maintainer", "__typename": "User"}
        disputed = {"body": f"{marker}\nDisputed by the fixing step: no.", "author": bot}
        self.assertTrue(c.unanswered_after_marker([{"body": "finding", "author": bot}, disputed], marker))
        self.assertFalse(c.unanswered_after_marker([disputed, {"body": "it is real, fix it", "author": person}], marker))
        # a bot's later comment is not an answer
        self.assertTrue(c.unanswered_after_marker([disputed, {"body": "landed", "author": bot}], marker))
        # a mention of the marker in prose is not a dispute (#220)
        self.assertFalse(c.unanswered_after_marker([{"body": f"the `{marker}` marker means...", "author": person}], marker))
        self.assertFalse(c.unanswered_after_marker([], marker))


class TheEndings(unittest.TestCase):
    def test_every_ending_sets_one_loop_event_and_spends_what_it_should(self):
        for kind, number, cap, thread, waiting in itertools.product(c.ENDINGS, (1, 3, 5, 6), (5,), (False, True), (False, True)):
            d = c.ending(kind, number, cap, thread, waiting)
            with self.subTest(kind=kind, number=number, thread=thread, waiting=waiting):
                self.assertIn(d.loop_event, ("end:continue", "end:mergeable", "end:waiting", "end:stalled", "end:capped"))
                self.assertEqual(kind not in c.NO_MODEL_RAN, d.counted)
                # only a retry starts the next round itself, and never at the cap
                self.assertEqual(kind in c.RETRIES and number < cap, d.dispatch_round)
                if d.counted and number >= cap:
                    self.assertEqual("end:capped", d.loop_event)
                elif kind in ("landed", "checks re-run") or kind in c.RETRIES:
                    self.assertEqual("end:continue", d.loop_event)
                elif kind == "clean":
                    self.assertEqual("end:waiting" if (thread or waiting) else "end:mergeable", d.loop_event)
                elif kind == "disputed":
                    self.assertEqual("end:waiting", d.loop_event)
                else:
                    self.assertEqual("end:stalled", d.loop_event)

    def test_259_a_failed_fix_stays_eligible_and_the_round_starts_the_next_itself(self):
        for kind in c.RETRIES:
            d = c.ending(kind, 2, 5)
            self.assertEqual(("continue", "end:continue", True, True), (d.action, d.loop_event, d.counted, d.dispatch_round), kind)
        # at the cap the retry ends the loop like every counted round
        self.assertEqual(("capped", False), (c.ending("unaddressed", 5, 5).action, c.ending("unaddressed", 5, 5).dispatch_round))

    def test_an_unaddressed_analysis_issue_never_ends_mergeable(self):
        # An issue left unaddressed ends as `unaddressed`, a retry, so even a green head is not `mergeable`.
        d = c.ending("unaddressed", 2, 5, merge_state="CLEAN", testing_passed=True)
        self.assertNotEqual("mergeable", d.action)
        self.assertEqual(("continue", "end:continue", True), (d.action, d.loop_event, d.dispatch_round))

    def test_259_only_disputes_left_is_waiting_and_a_machine_stop_is_stalled(self):
        self.assertEqual(("waiting", "end:waiting"), (c.ending("disputed", 1, 5).action, c.ending("disputed", 1, 5).loop_event))
        for kind in ("no report", "failed", "timed out", "no next round"):
            self.assertEqual("end:stalled", c.ending(kind, 1, 5).loop_event, kind)

    def test_248_five_timeouts_reach_the_cap(self):
        for n in range(1, 5):
            d = c.ending("timed out", n, 5)
            self.assertEqual(("end:stalled", True), (d.loop_event, d.counted))
        self.assertEqual("end:capped", c.ending("timed out", 5, 5).loop_event)

    def test_a_round_in_which_no_model_ran_spends_nothing(self):
        for kind in ("failed", "clean"):
            self.assertFalse(c.ending(kind, 5, 5).counted, kind)

    def test_every_round_that_ran_a_model_counts_and_can_reach_the_cap(self):
        for kind in ("landed", "timed out", "no report", "disputed", "unaddressed", "stale patch", "no next round", "checks re-run"):
            self.assertTrue(c.ending(kind, 1, 5).counted, kind)
            self.assertEqual("end:capped", c.ending(kind, 5, 5).loop_event, kind)

    def test_a_loop_that_only_disputes_is_bounded_too(self):
        # a person's answer restarts the loop each time, and the fifth still ends it
        used = [c.ending("disputed", n, 5) for n in range(1, 6)]
        self.assertEqual(["end:waiting"] * 4 + ["end:capped"], [d.loop_event for d in used])

    def test_an_unknown_ending_is_an_error_not_a_state(self):
        with self.assertRaises(ValueError):
            c.ending("vanished", 1, 5)

    def test_226_a_clean_round_with_a_thread_open_is_waiting_never_left_running(self):
        d = c.ending("clean", 2, 5, thread_open=True)
        self.assertEqual("waiting", c.loop_next("running", d.loop_event))


class TheCounters(unittest.TestCase):
    def test_one_counter_for_rounds_and_grants_since_the_label(self):
        comments = [{"body": "<!-- conveyor:round 1 -->", "created_at": "2026-08-29T11:00:00Z"},
                    {"body": "<!-- conveyor:round 2 -->", "created_at": "2026-08-29T12:00:00Z"},
                    {"body": "<!-- conveyor:round 9 -->", "created_at": "2026-08-28T12:00:00Z"},
                    {"body": "<!-- conveyor:grant -->", "created_at": "2026-08-29T13:00:00Z"},
                    {"body": "an ordinary comment", "created_at": "2026-08-29T13:00:00Z"}]
        self.assertEqual(2, c.count_marked(comments, V["round_marker"], "2026-08-29T10:00:00Z"))
        self.assertEqual(3, c.count_marked(comments, V["round_marker"], ""))
        self.assertEqual(1, c.count_marked(comments, V["grant_marker"], "2026-08-29T10:00:00Z"))

    def test_finished_means_every_box_ticked_and_at_least_one_box(self):
        cases = [("", False), ("no boxes here", False), ("- [x] a\n- [x] b", True), ("- [x] a\n- [ ] b", False),
                 ("## 1\n- [X] a\n  - [x] nested", True), ("- [ ] only", False)]
        for text, want in cases:
            self.assertEqual(want, c.is_finished(text), text)


class TheChecks(unittest.TestCase):
    REQUIRED = {"operator", "docs-task", "images"}

    def test_which_red_job_is_work(self):
        cases = [
            ("ci-green", "failure", "skip"),
            ("review-clean", "failure", "skip"),
            ("images (manager)", "failure", "work"),
            ("operator", "success", "skip"),
            ("operator", "cancelled", "skip"),
            ("docs-task", "failure", "work"),
        ]
        for job, conclusion, want in cases:
            with self.subTest(job=job, conclusion=conclusion):
                self.assertEqual(want, c.check_is_work(job, conclusion, self.REQUIRED).action)

    def test_259_a_failed_docs_task_is_work_whatever_step_failed(self):
        # there is no `waiting` answer any more: the guard that earned it is not a check
        self.assertEqual("work", c.check_is_work("docs-task", "failure", self.REQUIRED).action)
        self.assertNotIn("waiting", {c.check_is_work(j, "failure", self.REQUIRED).action for j in self.REQUIRED})


class TheStart(unittest.TestCase):
    def test_259_a_round_starts_only_on_a_head_whose_runs_have_concluded(self):
        for ci, review in itertools.product(("running", "done", "none"), repeat=2):
            d = c.round_may_start(ci, review)
            with self.subTest(ci=ci, review=review):
                self.assertEqual("defer" if "running" in (ci, review) else "start", d.action)
        self.assertIn("CI and the review", c.round_may_start("running", "running").reason)
        self.assertIn("the review is still running", c.round_may_start("done", "running").reason)

    def test_a_run_that_does_not_exist_is_not_waited_for(self):
        self.assertEqual("start", c.round_may_start("none", "none").action)

    def test_an_unknown_run_state_is_an_error(self):
        with self.assertRaises(ValueError):
            c.round_may_start("maybe", "done")


class TheCorrections(unittest.TestCase):
    def test_recover_and_refresh_only_touch_the_label_they_own(self):
        for current, used, cap, thread in itertools.product(c.LOOP_STATES, (3, 5, 6), (5,), (False, True)):
            event = c.recover(current, used, cap, thread)
            if current != "running":
                self.assertEqual("", event)
            elif used >= cap:
                self.assertEqual("recover:capped", event)
            else:
                self.assertEqual("recover:waiting" if thread else "", event)
            if event:
                self.assertIn(event, c.LOOP_EVENTS)
        for current, thread in itertools.product(c.LOOP_STATES, (False, True)):
            event = c.refresh(current, thread)
            self.assertEqual("thread:opened" if (thread and current == "mergeable") else "", event)


class TheCommandLine(unittest.TestCase):
    def run_cli(self, *argv, stdin=""):
        out = io.StringIO()
        real = sys.stdin
        sys.stdin = io.StringIO(stdin)
        try:
            with redirect_stdout(out):
                rc = c.main(["--vocabulary", str(VOCAB_PATH), *argv])
        finally:
            sys.stdin = real
        return rc, out.getvalue().strip()

    def test_next_prints_the_state_after_an_event_or_the_state_unchanged(self):
        self.assertEqual((0, "fix"), self.run_cli("next", "station", "merge", "round:start"))
        self.assertEqual((0, "done"), self.run_cli("next", "station", "done", "round:start"))
        self.assertEqual((0, "running"), self.run_cli("next", "loop", "running", "ci:green_clean"))

    def test_decide_round_trips_facts_as_json(self):
        facts = {"label": RUN, "line": {"issue_labels": [RUN], "lane": "opsx", "change_finished": True},
                 "placer": {"login": "maintainer", "permission": "write"}}
        rc, out = self.run_cli("decide", "fire", stdin=json.dumps(facts))
        d = json.loads(out)
        self.assertEqual((0, "fire", "archive", "fire:archive"), (rc, d["action"], d["station"], d["station_event"]))

    def test_decide_refuses_an_unknown_fact(self):
        with self.assertRaises(ValueError):
            self.run_cli("decide", "fire", stdin=json.dumps({"label": RUN, "line": {"nonsense": 1}, "placer": {"login": "x"}}))


# ==== the testing station =======================================================================

TEST = V["testing"]
FLOORS = TEST["floors"]
TESTING = V["station_labels"]["testing"]


def R(passed=True, covered=0, total=0, ran=True, collected=True):
    return c.TierResult(ran=ran, passed=passed, covered=covered, total=total, collected=collected)


class TheTestingStationMachine(unittest.TestCase):
    def test_implement_hands_over_to_testing_and_passing_moves_the_line_to_fix(self):
        self.assertEqual("testing", c.station_next("implement", "testing:start"))
        self.assertEqual("fix", c.station_next("testing", "testing:passed"))

    def test_a_spent_budget_stalls_the_line(self):
        self.assertEqual("stalled", c.station_next("testing", "testing:capped"))

    def test_keep_going_resumes_a_stalled_line_into_testing_and_nothing_else(self):
        self.assertEqual("testing", c.station_next("stalled", "testing:resume"))
        for s in c.STATION_STATES:
            if s != "stalled":
                self.assertIsNone(c.station_next(s, "testing:resume"), s)

    def test_nothing_but_passing_leaves_testing_for_fix(self):
        """A fixing round or a green head must not skip the station."""
        self.assertIsNone(c.station_next("testing", "round:start"))
        self.assertIsNone(c.station_next("testing", "pr:green"))

    def test_a_merge_of_the_base_sends_a_fix_or_merge_station_back_to_testing(self):
        for s in c.STATION_STATES:
            self.assertEqual("testing" if s in ("fix", "merge") else None, c.station_next(s, "testing:restart"), s)

    def test_the_testing_events_move_no_other_state(self):
        for s in c.STATION_STATES:
            if s != "implement":
                self.assertIsNone(c.station_next(s, "testing:start"), s)
            if s != "testing":
                self.assertIsNone(c.station_next(s, "testing:passed"), s)
                self.assertIsNone(c.station_next(s, "testing:capped"), s)

    def test_the_line_walks_implement_testing_fix_merge_archive_done(self):
        walk = [("none", "fire:implement", "implement"), ("implement", "testing:start", "testing"),
                ("testing", "testing:passed", "fix"), ("fix", "pr:green", "merge"),
                ("merge", "merge:finished_carried", "archive"), ("archive", "merge:archive_pr", "done")]
        for start, event, want in walk:
            self.assertEqual(want, c.station_next(start, event), (start, event))

    def test_a_merge_or_a_restart_still_ends_a_testing_station(self):
        self.assertEqual("done", c.station_next("testing", "merge:plain"))
        self.assertEqual("implement", c.station_next("testing", "fire:implement"))

    def test_a_fixing_round_does_not_start_while_the_station_runs(self):
        pr = c.PullRequest(True, "OPEN", frozenset({FIX}), refs=7)
        line = c.Line(frozenset({RUN, TESTING}))
        d = c.gate(V, c.Trigger("dispatch", WRITER, mode="all"), pr, line, WRITER)
        self.assertEqual("none", d.action)
        d = c.gate(V, c.Trigger("dispatch", WRITER, mode="all"), pr, c.Line(frozenset({RUN})), WRITER)
        self.assertEqual("round", d.action)

    def test_a_carry_waits_for_the_testing_station(self):
        pr = c.PullRequest(True, "OPEN", frozenset(), refs=7, ci_conclusion="success")
        self.assertEqual("nothing", c.carry_fix(V, pr, c.Line(frozenset({RUN, TESTING})), WRITER).action)
        self.assertEqual("carry", c.carry_fix(V, pr, c.Line(frozenset({RUN})), WRITER).action)


class TheCoverageFloors(unittest.TestCase):
    def test_the_floors_are_the_stated_ones(self):
        self.assertEqual({"unit": 90, "system": 70, "e2e": 50}, FLOORS)

    def test_a_tier_holds_its_floor_at_the_floor_and_fails_below_it(self):
        for tier, floor in FLOORS.items():
            self.assertEqual("pass", c.judge_tier(tier, floor, R(covered=floor, total=100)).status)
            self.assertEqual("under_floor", c.judge_tier(tier, floor, R(covered=floor - 1, total=100)).status)

    def test_85_percent_fails_the_unit_floor(self):
        v = c.judge_tier("unit", 90, R(covered=85, total=100))
        self.assertEqual(("under_floor", 85.0), (v.status, v.percent))

    def test_a_tier_with_no_changed_line_in_its_domain_is_not_applicable(self):
        for tier, floor in FLOORS.items():
            self.assertEqual("not_applicable", c.judge_tier(tier, floor, R(covered=0, total=0)).status)

    def test_a_tier_that_ran_and_wrote_no_data_fails_instead_of_reading_as_nothing_changed(self):
        v = c.judge_tier("system", 70, R(covered=0, total=0, collected=False))
        self.assertEqual("collection_failed", v.status)

    def test_a_failing_test_outranks_the_coverage_number(self):
        self.assertEqual("tests_failed", c.judge_tier("unit", 90, R(passed=False, covered=100, total=100)).status)

    def test_a_tier_that_did_not_run_is_not_judged_on_coverage(self):
        self.assertEqual("not_run", c.judge_tier("e2e", 50, R(ran=False, covered=100, total=100)).status)

    def test_an_unknown_tier_is_an_error(self):
        with self.assertRaises(ValueError):
            c.judge_tier("smoke", 10, R())

    def test_the_percent_is_covered_over_changed(self):
        self.assertIsNone(c.diff_percent(0, 0))
        self.assertEqual(66.7, c.diff_percent(2, 3))


class TheTestingWork(unittest.TestCase):
    def verdicts(self, **by_tier):
        return [c.judge_tier(t, FLOORS[t], by_tier.get(t, R())) for t in c.TIERS]

    def test_every_result_maps_to_its_work_and_its_session(self):
        v = self.verdicts(unit=R(passed=False, covered=1, total=1), system=R(covered=1, total=10),
                          e2e=R(ran=True, collected=False))
        got = {(w.kind, w.tier, w.session) for w in c.testing_work(v)}
        self.assertEqual({("failing_tests", "unit", "fixer"), ("missing_tests", "system", "tester"),
                          ("collection", "e2e", "fixer")}, got)

    def test_nothing_is_work_when_every_tier_passes_or_does_not_apply(self):
        v = self.verdicts(unit=R(covered=95, total=100), system=R(), e2e=R())
        self.assertEqual([], c.testing_work(v))

    def test_a_shortfall_is_always_the_testers_and_a_red_always_the_fixers(self):
        for status, session in (("under_floor", "tester"), ("tests_failed", "fixer"), ("collection_failed", "fixer"),
                                ("not_run", "fixer")):
            w = c.testing_work([c.TierVerdict("unit", status)])
            self.assertEqual(session, w[0].session)


class TheTestingEnding(unittest.TestCase):
    W = [c.WorkItem("failing_tests", "unit", "fixer")]

    def test_no_work_passes_the_station(self):
        d = c.testing_ending([], 3, 5)
        self.assertEqual(("passed", "testing:passed"), (d.action, d.station_event))

    def test_work_below_the_cap_goes_on(self):
        d = c.testing_ending(self.W, 2, 5)
        self.assertEqual(("continue", True), (d.action, d.counted))

    def test_the_fifth_round_with_a_tier_still_failing_caps_the_station(self):
        d = c.testing_ending(self.W, 5, 5)
        self.assertEqual(("capped", "testing:capped"), (d.action, d.station_event))

    def test_keep_going_extends_the_budget_by_a_full_set(self):
        self.assertEqual(10, c.testing_cap(5, 1))
        self.assertEqual("continue", c.testing_ending(self.W, 5, c.testing_cap(5, 1)).action)

    def test_a_round_that_changed_nothing_ends_the_station_early(self):
        self.assertEqual("capped", c.testing_ending(self.W, 1, 5, changed=False).action)

    def test_a_round_in_which_no_model_ran_spends_nothing(self):
        d = c.testing_ending(self.W, 5, 5, model_ran=False)
        self.assertEqual(("continue", False), (d.action, d.counted))

    def test_the_budget_is_apart_from_the_fixing_loops(self):
        self.assertEqual(5, TEST["max_rounds"])
        self.assertNotEqual(TEST["round_marker"], V["round_marker"])
        self.assertNotEqual(TEST["grant_marker"], V["grant_marker"])


class TheTester(unittest.TestCase):
    def test_the_tester_must_be_another_model_than_the_author(self):
        self.assertTrue(c.models_independent(TEST["tester_model"], "some-other-model"))
        self.assertFalse(c.models_independent(TEST["tester_model"], TEST["tester_model"]))
        self.assertFalse(c.models_independent("Claude-Sonnet-5 ", "claude-sonnet-5"))

    def test_an_unset_model_fails_closed(self):
        self.assertFalse(c.models_independent(TEST["tester_model"], ""))
        self.assertFalse(c.models_independent("", "x"))

    def test_the_tester_may_write_test_files_only(self):
        paths = TEST["test_paths"]
        ok = ["platform/manager/internal/x/y_test.go", "runtimes/claude/a.test.js", ".github/tests/x.test.sh",
              "platform/console/ui/src/a.test.tsx", "platform/console/ui/shell/e2e/a.spec.ts"]
        self.assertEqual([], c.tester_patch_refusals(ok, paths))
        self.assertEqual(["platform/manager/internal/x/y.go"],
                         c.tester_patch_refusals(ok + ["platform/manager/internal/x/y.go"], paths))

    def test_a_fixer_may_not_edit_what_the_tester_wrote(self):
        self.assertEqual(["a_test.go"], c.fixer_patch_refusals(["a_test.go", "a.go"], ["a_test.go"]))
        self.assertEqual([], c.fixer_patch_refusals(["a.go"], ["a_test.go"]))

    def test_the_tester_is_shown_no_transcript(self):
        self.assertFalse(c.tester_may_see("x/transcript-1.jsonl"))
        self.assertFalse(c.tester_may_see("dispatch/report.json"))
        self.assertTrue(c.tester_may_see("openspec/changes/x/design.md"))

    def test_a_glob_double_star_crosses_directories_and_single_star_does_not(self):
        self.assertTrue(c.path_matches("a/b/c_test.go", ["**/*_test.go"]))
        self.assertTrue(c.path_matches("c_test.go", ["**/*_test.go"]))
        self.assertFalse(c.path_matches("a/b/c.go", ["**/*_test.go"]))
        self.assertFalse(c.path_matches("a/b/c.txt", ["a/*"]))


class TheTestingFire(unittest.TestCase):
    def line(self, labels=(RUN, TESTING), fired=(), open_pr=False):
        return c.Line(frozenset(labels), "opsx", False, frozenset(fired), open_pr)

    def test_run_on_an_issue_at_the_testing_station_starts_the_testing_session_with_no_event_of_its_own(self):
        d = c.fire(V, RUN, self.line(), BOT, WRITER)
        self.assertEqual(("fire", "testing", ""), (d.action, d.station, d.station_event))

    def test_a_second_fire_is_skipped_while_the_session_is_at_work(self):
        d = c.fire(V, RUN, self.line(fired=("testing",), open_pr=True), BOT, WRITER)
        self.assertEqual("skip", d.action)

    def test_a_keep_going_resume_may_fire_again(self):
        d = c.fire(V, RUN, self.line(fired=("testing",), open_pr=True), BOT, WRITER, restart_ok=True)
        self.assertEqual(("fire", "testing"), (d.action, d.station))

    def test_the_label_decides_nothing_without_the_station_label(self):
        d = c.fire(V, RUN, self.line(labels=(RUN,)), BOT, WRITER)
        self.assertNotEqual("testing", d.station)

    def test_a_carried_fire_still_needs_a_standing_run_label(self):
        d = c.fire(V, RUN, self.line(labels=(TESTING,)), BOT, WRITER)
        self.assertEqual("refuse", d.action)


class TheRealModelGate(unittest.TestCase):
    PATHS = TEST["agent_facing_paths"]

    def gate(self, paths, requires=False, cred=True):
        return c.real_model_gate(paths, self.PATHS, requires, cred)

    def test_a_prompt_or_dispatch_or_runtime_change_requires_a_real_model(self):
        for p in ("runtimes/claude/runtime.js", "platform/manager/internal/dispatch/dispatch.go",
                  "platform/manager/internal/dispatch/templates/format.md", "platform/manager/internal/runtimepod/pod.go"):
            self.assertEqual("run", self.gate([p]).action, p)

    def test_a_change_no_model_output_reaches_does_not(self):
        self.assertEqual("not_required", self.gate(["chart/templates/service.yaml", "docs/concepts.md"]).action)

    def test_the_session_may_require_a_real_model_for_other_code(self):
        self.assertEqual("run", self.gate(["platform/manager/internal/ingest/x.go"], requires=True).action)

    def test_the_session_cannot_waive_the_floor(self):
        self.assertEqual("run", self.gate(["runtimes/pi/x.js"], requires=False).action)

    def test_a_required_real_model_with_no_credential_stops_the_station(self):
        self.assertEqual("stop", self.gate(["runtimes/pi/x.js"], cred=False).action)
        self.assertEqual("stop", self.gate(["other.go"], requires=True, cred=False).action)

    def test_no_credential_is_fine_where_none_is_required(self):
        self.assertEqual("not_required", self.gate(["docs/x.md"], cred=False).action)

    def test_the_credential_variable_is_named_once_in_the_vocabulary(self):
        self.assertEqual("AGENTOPS_REAL_MODEL_TOKEN", TEST["credential_env"])
        self.assertEqual("CLAUDE_CODE_OAUTH_TOKEN", TEST["credential_env_fallback"])

    def test_the_cli_decides_it(self):
        rc, out = TheCommandLine.run_cli(None, "decide", "real_model_gate",
                                         stdin=json.dumps({"paths": ["runtimes/pi/x.js"], "credential_present": False}))
        self.assertEqual("stop", json.loads(out)["action"])


class TheMergeState(unittest.TestCase):
    GEN = TEST["generated_paths"]

    def ready(self, state, **kw):
        return c.merge_ready(state, generated_paths=self.GEN, **kw)

    def test_every_merge_state_has_an_answer(self):
        for st in c.MERGE_STATES:
            self.assertIn(self.ready(st, conflicted=["x.go"]).action,
                          {"mergeable", "update", "ask", "defer", "regenerate"})

    def test_only_a_clean_head_is_mergeable(self):
        for st in ("CLEAN", "HAS_HOOKS", "UNSTABLE"):
            self.assertEqual("mergeable", self.ready(st).action)
        for st in ("BEHIND", "DIRTY", "BLOCKED", "DRAFT", "UNKNOWN"):
            self.assertNotEqual("mergeable", self.ready(st).action)

    def test_a_failed_build_is_work_and_outranks_a_clean_state(self):
        self.assertEqual("work", self.ready("CLEAN", checks_failed=1).action)

    def test_a_head_behind_its_base_is_updated(self):
        d = self.ready("BEHIND")
        self.assertEqual(("update", "end:continue"), (d.action, d.loop_event))

    def test_a_conflict_in_only_generated_files_is_regenerated(self):
        d = self.ready("DIRTY", conflicted=["chart/crds/agentops.dev_pipelines.yaml", "platform/manager/api/v1alpha1/zz_generated.deepcopy.go"])
        self.assertEqual("regenerate", d.action)

    def test_a_conflict_in_a_hand_written_file_is_asked_and_never_resolved(self):
        d = self.ready("DIRTY", conflicted=["chart/crds/a.yaml", "platform/manager/main.go"])
        self.assertEqual(("ask", "end:waiting"), (d.action, d.loop_event))

    def test_a_conflict_whose_files_are_unknown_is_asked(self):
        self.assertEqual("ask", self.ready("DIRTY").action)

    def test_an_open_thread_or_unpassed_tests_hold_a_clean_head(self):
        self.assertEqual("defer", self.ready("CLEAN", thread_open=True).action)
        self.assertEqual("testing", self.ready("CLEAN", testing_passed=False).action)

    def test_an_unknown_state_is_an_error(self):
        with self.assertRaises(ValueError):
            c.merge_ready("MERGED")

    def test_a_clean_round_ends_mergeable_only_on_a_mergeable_head(self):
        self.assertEqual("mergeable", c.ending("clean", 1, 5).action)
        self.assertEqual("continue", c.ending("clean", 1, 5, merge_state="BEHIND").action)
        d = c.ending("clean", 1, 5, merge_state="DIRTY", conflicted=["a.go"], generated_paths=self.GEN)
        self.assertEqual(("waiting", "end:waiting"), (d.action, d.loop_event))
        self.assertEqual("continue", c.ending("clean", 1, 5, checks_failed=1).action)

    def test_a_red_check_on_a_clean_review_starts_the_next_round_and_spends_it(self):
        d = c.ending("clean", 1, 5, checks_failed=1)
        self.assertEqual((True, True), (d.dispatch_round, d.counted))

    def test_the_command_line_forwards_the_syncs_verdict(self):
        facts = {"kind": "clean", "number": 1, "cap": 5, "merge_state": "DIRTY", "conflicted": ["chart/crds/a.yaml"],
                 "generated_paths": self.GEN, "sync_action": "asked"}
        rc, out = TheCommandLine.run_cli(None, "decide", "ending", stdin=json.dumps(facts))
        self.assertEqual("waiting", json.loads(out)["action"])

    def test_a_head_that_cannot_be_judged_yet_is_waiting_not_a_running_round(self):
        d = c.ending("clean", 1, 5, merge_state="UNKNOWN")
        self.assertEqual(("waiting", "end:waiting", False), (d.action, d.loop_event, d.dispatch_round))

    def test_the_syncs_own_asked_verdict_is_not_re_derived_from_the_file_list(self):
        # a failed regenerator names GENERATED files, which classify as trivial on their own
        d = c.ending("clean", 1, 5, merge_state="DIRTY", conflicted=["chart/crds/a.yaml"], generated_paths=self.GEN,
                     sync_action="asked")
        self.assertEqual(("waiting", "end:waiting"), (d.action, d.loop_event))

    def test_a_conflict_with_no_listed_files_says_so_instead_of_blaming_a_hand_written_one(self):
        self.assertIn("could not be listed", self.ready("DIRTY").reason)
        self.assertNotEqual("mergeable", c.ending("clean", 1, 5, testing_passed=False).action)

    def test_a_carry_marks_a_head_green_only_when_it_can_merge(self):
        for st, green in (("CLEAN", True), ("BEHIND", False), ("DIRTY", False), ("UNKNOWN", False)):
            pr = c.PullRequest(True, "OPEN", frozenset(), refs=7, ci_conclusion="success", merge_state=st)
            d = c.carry_fix(V, pr, c.Line(frozenset({RUN})), WRITER)
            self.assertEqual("ci:green_clean" if green else "", d.loop_event, st)

    def test_the_cli_decides_the_new_decisions(self):
        facts = {"merge_state": "DIRTY", "conflicted": ["x.go"], "generated_paths": self.GEN}
        rc, out = TheCommandLine.run_cli(None, "decide", "merge_ready", stdin=json.dumps(facts))
        self.assertEqual("ask", json.loads(out)["action"])


if __name__ == "__main__":
    unittest.main(verbosity=1)

#!/usr/bin/env python3
"""`sonar_api.units()` -- one SonarCloud project per `unit`, so a directory
building several images (platform/console) is analysed once, not per image."""
from __future__ import annotations

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
import sonar_api  # noqa: E402


class UnitsTest(unittest.TestCase):
    def test_entries_sharing_a_unit_collapse_to_one_named_by_the_unit(self):
        out = sonar_api.units([
            {"component": "console-backend", "context": "./platform/console", "unit": "console"},
            {"component": "console-frontend", "context": "./platform/console", "unit": "console"},
        ])
        self.assertEqual(out, [{"component": "console", "context": "./platform/console", "unit": "console"}])

    def test_an_entry_with_no_unit_is_its_own(self):
        out = sonar_api.units([{"component": "manager", "context": "./platform/manager"},
                               {"component": "cron", "context": "./signals/cron"}])
        self.assertEqual([e["component"] for e in out], ["manager", "cron"])

    def test_the_first_entry_of_a_unit_wins_and_order_is_kept(self):
        out = sonar_api.units([
            {"component": "a", "context": "./one", "unit": "u"},
            {"component": "m", "context": "./mid"},
            {"component": "b", "context": "./two", "unit": "u"},
        ])
        self.assertEqual([e["component"] for e in out], ["u", "m"])
        self.assertEqual(out[0]["context"], "./one")

    def test_input_is_not_mutated_and_empty_is_empty(self):
        src = [{"component": "x", "unit": "u"}]
        sonar_api.units(src)
        self.assertEqual(src, [{"component": "x", "unit": "u"}])
        self.assertEqual(sonar_api.units([]), [])


if __name__ == "__main__":
    unittest.main()

import shutil
import tempfile
import unittest
from pathlib import Path

import version


class NextVersion(unittest.TestCase):
    def test_first_release(self):
        self.assertEqual(version.next_version([], "patch", False), "0.0.1")
        self.assertEqual(version.next_version([], "minor", False), "0.1.0")
        self.assertEqual(version.next_version([], "major", False), "1.0.0")
        self.assertEqual(version.next_version([], "minor", True), "0.1.0-rc.1")

    def test_bumps_from_latest_stable(self):
        tags = ["v0.1.0", "v0.2.3", "v0.10.0", "v0.9.9", "sdk/v0.10.0", "junk"]
        self.assertEqual(version.next_version(tags, "patch", False), "0.10.1")
        self.assertEqual(version.next_version(tags, "minor", False), "0.11.0")
        self.assertEqual(version.next_version(tags, "major", False), "1.0.0")

    def test_release_candidates(self):
        tags = ["v0.1.0", "v0.2.0-rc.1", "v0.2.0-rc.2", "v0.1.1-rc.1"]
        # Candidates do not move the baseline.
        self.assertEqual(version.next_version(tags, "minor", True), "0.2.0-rc.3")
        self.assertEqual(version.next_version(tags, "minor", False), "0.2.0")
        self.assertEqual(version.next_version(tags, "patch", True), "0.1.1-rc.2")
        self.assertEqual(version.next_version(tags, "major", True), "1.0.0-rc.1")

    def test_rc_numbers_compare_numerically(self):
        tags = ["v0.1.0-rc.9", "v0.1.0-rc.10"]
        self.assertEqual(version.next_version(tags, "minor", True), "0.1.0-rc.11")

    def test_refuses_v2_until_the_go_module_path_changes(self):
        with self.assertRaises(ValueError):
            version.next_version(["v1.4.0"], "major", False)
        self.assertEqual(version.next_version(["v1.4.0"], "major", False, version.GO_MODULE + "/v2"), "2.0.0")
        self.assertEqual(version.go_module(), version.GO_MODULE)

    def test_ignores_leading_zeros(self):
        self.assertEqual(version.next_version(["v00.3.0", "v0.1.0"], "minor", False), "0.2.0")
        for bad in ["01.2.3", "1.02.3", "1.2.03", "1.2.3-rc.0", "1.2.3-rc.01"]:
            with self.assertRaises(ValueError, msg=bad):
                version.parse(bad)

    def test_rejects_unknown_bump(self):
        with self.assertRaises(ValueError):
            version.next_version([], "huge", False)


class Pep440(unittest.TestCase):
    def test_forms(self):
        self.assertEqual(version.pep440("1.2.3"), "1.2.3")
        self.assertEqual(version.pep440("1.2.3-rc.4"), "1.2.3rc4")
        with self.assertRaises(ValueError):
            version.pep440("1.2")


class SetVersion(unittest.TestCase):
    def test_updates_every_location(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for name, _, _ in version.LOCATIONS:
                (root / name).parent.mkdir(parents=True, exist_ok=True)
                shutil.copy(version.ROOT / name, root / name)
            version.set_version("2.3.4-rc.5", root)
            for name, _, fmt in version.LOCATIONS:
                self.assertIn(fmt("2.3.4-rc.5"), (root / name).read_text(), name)
            self.assertIn("pulumi-seaweedfs==2.3.4rc5", (root / "examples/python/requirements.txt").read_text())
            self.assertIn("\tgithub.com/moutansos/pulumi-seaweedfs/sdk v2.3.4-rc.5\n", (root / "examples/go/go.mod").read_text())

    def test_rejects_other_forms(self):
        with self.assertRaises(ValueError):
            version.set_version("1.2.3-beta.1", Path("/nonexistent"))


if __name__ == "__main__":
    unittest.main()

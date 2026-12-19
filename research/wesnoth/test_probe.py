"""Model-free checks. The separate local probe also requires GNU msgfmt."""
import copy
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import probe


class Trial(unittest.TestCase):
    def setUp(self):
        self.data = (probe.HERE / "testdata/ja.po").read_bytes()
        self.header, self.entries = probe.split_po(self.data)
        self.source = probe.extract(self.entries)
        self.result = copy.deepcopy(self.source)
        # A structural fixture only, never used as a translation judgment.
        for row in self.result["units"]:
            row["translation"] = row["source"]

    def test_noop_and_duplicate_display_text(self):
        self.assertEqual(probe.digest(self.data), probe.PIN)
        self.assertEqual(probe.render(self.header, self.entries), self.data)
        self.assertEqual(len(self.entries), 9)
        self.assertEqual(len(self.source["units"]), 8)
        a, b = self.result["units"][:2]
        self.assertEqual(a["source"], b["source"])
        self.assertNotEqual(a["id"], b["id"])
        a["translation"], b["translation"] = "野営地で休む", "宿で休む"
        out = probe.apply(self.entries, self.result)
        self.assertEqual(out["camp^Rest"][1], "野営地で休む")
        self.assertEqual(out["inn^Rest"][1], "宿で休む")
        self.assertEqual(out["menu^Cancel"], self.entries["menu^Cancel"])
        self.assertEqual(list(out), list(self.entries))
        self.assertEqual(probe.split_po(probe.render(self.header, out)), (self.header, out))

    def test_utf8_offsets_and_quotes(self):
        cafe, button = self.result["units"][-2:]
        self.assertEqual(cafe["protection"], [
            {"start": 7, "end": 13, "kind": "placeholder", "ordered": True}])
        self.assertEqual(button["source"], 'Press "Start".')
        button["translation"] = 'キー "Start" を押す'
        out = probe.apply(self.entries, self.result)
        self.assertIn(b'\\"Start\\"', probe.render(self.header, out))
        self.assertEqual(probe.split_po(probe.render(self.header, out)), (self.header, out))

    def test_unsupported_po(self):
        for invalid in (b'msgid "camp^Rest"', b'#, fuzzy\nmsgid "new"',
                        b'msgctxt "menu"\nmsgid "new"', b'msgid "new"\nmsgid_plural "plural"',
                        b'msgid "a^b^c"', b'msgid "\xff"', b'msgid "new"\n"more"'):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                probe.split_po(self.data + b"\n" + invalid + b'\nmsgstr ""\n')

    def test_modified_result(self):
        for change in (
            lambda r: r["scope"].update(artifact_namespace="stale"),
            lambda r: r.update(target_language="fr"),
            lambda r: r["units"].pop(),
            lambda r: r["units"].append({"id": "extra", "source": "x", "translation": "y"}),
            lambda r: r["units"].reverse(),
            lambda r: r["units"][0].update(id=r["units"][1]["id"]),
            lambda r: r["units"][0].update(source="changed"),
            lambda r: r["units"][0].pop("translation"),
            lambda r: r["units"][2].pop("protection"),
            lambda r: r["units"][2].update(translation="</b>開く<b>"),
            lambda r: r["units"][2].update(translation="<b></b>"),
            lambda r: r["units"][5].update(translation="ようこそ、$name"),
            lambda r: r["units"][5].update(translation="$name|$name|"),
        ):
            result = copy.deepcopy(self.result)
            change(result)
            with self.subTest(change=change), self.assertRaises(ValueError):
                probe.apply(self.entries, result)

    def test_added_markup_and_invisible_controls(self):
        for value in ("  ", "camp^休む", "休む$other|", "<i>休む</i>", "休\nむ", "休\u202eむ"):
            self.result["units"][0]["translation"] = value
            with self.subTest(value=value), self.assertRaises(ValueError):
                probe.apply(self.entries, self.result)

    def test_zero_exit_incomplete_or_changed_result_does_not_stage(self):
        source = json.dumps(self.source).encode()
        plan = {"batches": [{}], "original_sha256": probe.digest(source)}
        status = b"yakuori: batches=1/1 state=published\n"
        for mismatch in ("pending", "wrong total", "changed"):
            with self.subTest(mismatch=mismatch), tempfile.TemporaryDirectory() as tmp:
                work = Path(tmp)
                (work / "source.json").write_bytes(source)
                (work / "manifest.json").write_text("{}")

                def cli(cmd, **kwargs):
                    response = status
                    result = copy.deepcopy(self.result)
                    if cmd[2] == "verify":
                        if mismatch == "pending":
                            response = b"yakuori: batches=0/1 state=pending\n"
                        elif mismatch == "wrong total":
                            response = b"yakuori: batches=2/2 state=published\n"
                        else:
                            result["units"][0]["translation"] = "変更"
                    (work / "translated.json").write_text(json.dumps(result))
                    return subprocess.CompletedProcess(cmd, 0, json.dumps(plan).encode(), response)

                with patch("probe.subprocess.run", side_effect=cli), self.assertRaises(ValueError):
                    probe.translate(work, "yakuori", "cpu", self.header, self.entries, source, {})
                self.assertFalse((work / "staged").exists())


if __name__ == "__main__":
    unittest.main()

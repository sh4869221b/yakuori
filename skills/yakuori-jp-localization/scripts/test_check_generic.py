#!/usr/bin/env python3
"""Self-contained synthetic tests for the supplementary checker."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
CHECK = ROOT / "scripts/check_generic.py"
SRC = ROOT / "examples/source.json"
DST = ROOT / "examples/translated-example.json"


class CheckTests(unittest.TestCase):
    def call(self, *args, ok=True):
        result = subprocess.run([sys.executable, str(CHECK), *map(str, args)],
                                capture_output=True, text=True, check=False)
        self.assertEqual(result.returncode, 0 if ok else 1,
                         result.stdout + result.stderr)

    def change(self, f, operation, *, mode="preflight", raw=None):
        data = json.loads(f.read_text(encoding="utf-8"))
        operation(data)
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "test.json"
            path.write_text(raw if raw is not None else json.dumps(data, ensure_ascii=False,
                            separators=(",", ":")), encoding="utf-8")
            if mode == "compare":
                self.call("compare", SRC, path, ok=False)
            else:
                self.call("preflight", path, ok=False)

    def test_valid(self):
        self.call("preflight", SRC)
        self.call("compare", SRC, DST)

    def test_duplicate_id(self):
        self.change(SRC, lambda d: d["units"][1].update(id=d["units"][0]["id"]))

    def test_bad_span(self):
        self.change(SRC, lambda d: d["units"][0]["protection"][0].update(end=99))

    def test_unlisted_occurrence(self):
        self.change(SRC, lambda d: d["units"][0].update(source="Welcome, {name}! {name}"))

    def test_bad_tag(self):
        self.change(SRC, lambda d: d["units"][1]["protection"][1].update(pair="other"))

    def test_utf8_boundary(self):
        self.change(SRC, lambda d: d["units"][0].update(source="é", protection=[
            {"start":1,"end":2,"kind":"placeholder","ordered":False}]))

    def test_duplicate_key(self):
        self.change(SRC, lambda d: None, raw=SRC.read_text().replace('"version":1', '"version":1,"version":1'))

    def test_size(self):
        self.change(SRC, lambda d: None, raw=SRC.read_text() + " " * 1500)

    def test_unknown_field(self):
        self.change(SRC, lambda d: d.update(unexpected=True))

    def test_missing_translation(self):
        self.change(DST, lambda d: d["units"][0].pop("translation"), mode="compare")

    def test_changed_source(self):
        self.change(DST, lambda d: d["units"][0].update(source="Welcome, {name}?"), mode="compare")

    def test_changed_order(self):
        self.change(DST, lambda d: d["units"].reverse(), mode="compare")

    def test_changed_context(self):
        self.change(DST, lambda d: d["units"][0]["context"].update(scene="other"), mode="compare")

    def test_changed_document(self):
        changes = [
            lambda d: d["scope"].update(game_namespace="other"),
            lambda d: d["scope"].update(artifact_namespace="other"),
            lambda d: d.update(target_language="en"),
            lambda d: d["units"].pop(),
            lambda d: d["units"].append({"id": "new", "source": "added", "translation": "追加"}),
            lambda d: d["units"][0].update(id="new"),
            lambda d: d["units"][0]["protection"][0].update(ordered=True),
            lambda d: d["units"][0].update(translation=""),
            lambda d: d["units"][0].update(translation="ようこそ"),
            lambda d: d["units"][0].update(translation="{name} {name}"),
            lambda d: d["units"][1].update(translation="</b>開く<b>"),
            lambda d: d["units"][1].update(translation="<b>開く"),
            lambda d: d["units"][1].update(translation="<b>" + "あ" * 300 + "</b>"),
        ]
        for index, op in enumerate(changes):
            with self.subTest(index=index):
                self.change(DST, op, mode="compare")

    def test_limits_and_unicode(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "input.json"
            for n in (1495, 1496):
                path.write_bytes(SRC.read_bytes().ljust(n))
                self.call("preflight", path, ok=n == 1495)
            for data in (b"\xff", SRC.read_bytes().replace(b'"version":1', b'"version":1,"\\u0076ersion":1'), SRC.read_bytes().replace(b"Welcome", b"\\ud800")):
                path.write_bytes(data)
                self.call("preflight", path, ok=False)
        self.change(SRC, lambda d: d.update(units=[{"id": "a", "source": "x" * 980},
                                                  {"id": "b", "source": "x" * 57}]))
        self.change(SRC, lambda d: d.update(units=[{"id": "a", "source": "x" * 981}]))

    def test_duplicate_text_distinct_ids_and_empty(self):
        doc = json.loads(SRC.read_bytes())
        doc["units"] = [{"id": key, "source": "Open"} for key in ("verb", "state")]
        doc["units"].append({"id": "empty", "source": ""})
        with tempfile.TemporaryDirectory() as tmp:
            src, dst = Path(tmp) / "in", Path(tmp) / "out"
            src.write_text(json.dumps(doc), encoding="utf-8")
            for unit, text in zip(doc["units"], ["開く", "営業中", ""]):
                unit["translation"] = text
            dst.write_text(json.dumps(doc), encoding="utf-8")
            self.call("compare", src, dst)
            doc["units"][-1]["translation"] = "追加"
            dst.write_text(json.dumps(doc), encoding="utf-8")
            self.call("compare", src, dst, ok=False)

    def test_output_boundary_and_non_regular_input(self):
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "output"
            for n in (1495, 1496):
                target.write_bytes(DST.read_bytes().ljust(n))
                self.call("compare", SRC, target, ok=n == 1495)
            link = Path(tmp) / "input"
            link.symlink_to(SRC)
            self.call("preflight", link, ok=False)
            self.call("preflight", tmp, ok=False)

    def test_batch_comparison_limits(self):
        doc = json.loads(SRC.read_bytes())
        with tempfile.TemporaryDirectory() as tmp:
            src, dst = Path(tmp) / "src", Path(tmp) / "dst"
            for n in (4096, 4097):
                doc["units"] = [{"id": str(i), "source": "Go"} for i in range(n)]
                src.write_bytes(json.dumps(doc).encode())
                for unit in doc["units"]:
                    unit["translation"] = "進む"
                dst.write_bytes(json.dumps(doc, ensure_ascii=False).encode())
                self.call("compare-batch", src, dst, ok=n == 4096)
                self.call("compare", src, dst, ok=False)
                self.call("preflight", src, ok=False)

    def test_batch_comparison_byte_bounds(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "file"
            for n in (262144, 262145):
                path.write_bytes(SRC.read_bytes().ljust(n))
                self.call("compare-batch", path, DST, ok=n == 262144)
            for n in (2 * 1495, 2 * 1495 + 1):
                path.write_bytes(DST.read_bytes().ljust(n))
                self.call("compare-batch", SRC, path, ok=n == 2 * 1495)

    def test_batch_comparison_requires_unchanged_source_and_protection(self):
        self.call("compare-batch", SRC, DST)
        self.call("compare-batch", DST, DST, ok=False)
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "out"
            for mutate in (lambda units: units.reverse(),
                           lambda units: units[0]["context"].update(scene="other"),
                           lambda units: units[1].update(translation="タグ欠落"),
                           lambda units: units[0].update(translation="")):
                doc = json.loads(DST.read_bytes())
                mutate(doc["units"])
                path.write_bytes(json.dumps(doc).encode())
                self.call("compare-batch", SRC, path, ok=False)

    def test_demo(self):
        demo = CHECK.with_name("demo.py")
        def run(*args, ok=True):
            p = subprocess.run([sys.executable, "-B", str(demo), *map(str, args)],
                               capture_output=True, text=True)
            self.assertEqual(p.returncode, 0 if ok else 1, p.stderr)

        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp) / "sample"
            run(work)
            self.assertEqual(json.loads((work / "source.json").read_bytes()),
                             json.loads(SRC.read_bytes()))
            info = work / "manifest.json"
            original = info.read_bytes()
            info.write_bytes(b"{}")
            run(work, "--translated", DST, ok=False)
            info.write_bytes(original)
            bad = json.loads(DST.read_bytes())
            for text in ("{name}\twrong", "{name}" + "あ" * 33):
                bad["units"][0]["translation"] = text
                wrong = work / "bad.json"
                wrong.write_text(json.dumps(bad), encoding="utf-8")
                run(work, "--translated", wrong, ok=False)
            result = work / "dialogue-ja.tsv"
            self.assertFalse(result.exists())
            run(work, "--translated", DST)
            self.assertEqual(result.read_bytes(),
                "inn-001\tinnkeeper\tinn\tようこそ、{name}さん！\ngate-001\t\tgate\t<b>開く</b>\n".encode())
            run(work, "--translated", DST, ok=False)


if __name__ == "__main__":
    unittest.main(verbosity=2)

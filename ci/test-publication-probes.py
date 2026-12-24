#!/usr/bin/env python3
"""Exercise the shell entry point and evidence gate without Go/Docker."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent.parent


def run(*args, env=None):
    return subprocess.run(args, cwd=ROOT, env=env, text=True, capture_output=True, check=False)


class PublicationProbeTests(unittest.TestCase):
    def test_shell_syntax(self):
        for path in sorted((ROOT / "ci").glob("publication-probe*.sh")):
            with self.subTest(path=path):
                result = run("sh", "-n", str(path))
                self.assertEqual(result.returncode, 0, result.stderr)
        result = run("bash", "-n", "ci/run-publication-probes.sh")
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_names_can_be_generated_without_go(self):
        with tempfile.TemporaryDirectory() as tmp:
            first = Path(tmp) / "names with spaces"
            second = Path(tmp) / "again"
            for path in (first, second):
                result = run("sh", "ci/publication-probe-names.sh", str(path))
                self.assertEqual(result.returncode, 0, result.stderr)
            generated = {p.name: p.read_bytes() for p in first.iterdir()}
            self.assertTrue(generated)
            self.assertEqual(generated, {p.name: p.read_bytes() for p in second.iterdir()})
            for lane, sample in {
                "bridge": b"TestPipelineFaultBridge/close-error\n",
                "precommit-signals": b"TestPipelinePrecommitSignals/cuda-text-translate-stdout-sigterm\n",
                "process-recovery": b"TestPipelineProcessRecovery/publication/create/publish-rename.after\n",
                "publication-failures": b"TestPipelinePublicationFailures/healthy/text/create\n",
                "concurrent-process": b"TestPipelineConcurrentProcess/text/same-tm/sigkill\n",
                "filesystem-safety": b"TestPipelineFilesystem/physical-errno/w3/in-place/restore-eacces\n",
                "no-clobber": b"TestPipelineNoClobber/text/create-arrival\n",
            }.items():
                with self.subTest(lane=lane):
                    self.assertIn(sample, generated[lane])

    def test_entrypoint_rejects_invalid_scope(self):
        with tempfile.TemporaryDirectory() as tmp:
            evidence = Path(tmp) / "not-created"
            result = run("bash", "ci/run-publication-probes.sh", str(evidence), "typo")
            self.assertEqual(result.returncode, 2, result.stderr)
            self.assertFalse(evidence.exists())

    def test_required_lane_exit_and_evidence(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            names = directory / "names"
            names.write_text("TestRoot/item\n")
            events = directory / "events"
            log = directory / "probe.log"
            frames = [
                "=== RUN   TestRoot\n",
                "=== RUN   TestRoot/item\n",
                "    --- PASS: TestRoot/item (0.00s)\n",
                "--- PASS: TestRoot (0.00s)\n",
            ]
            good = "".join(json.dumps({"Action": "output", "OutputType": "frame", "Output": line}) + "\n"
                           for line in frames)
            env = dict(os.environ, PUBLICATION_LOG_DIR=tmp)
            # Both a command failure and a successful command with incomplete/skip
            # evidence must fail. In every case the underlying log is preserved.
            for content, command_exit, expected in (
                (good, 0, 0),
                (good, 7, 1),
                (good.splitlines(keepends=True)[0], 0, 1),
                (good + json.dumps({"Action": "skip"}) + "\n", 0, 1),
            ):
                with self.subTest(command_exit=command_exit, expected=expected, content=content):
                    events.write_text(content)
                    result = run("sh", "-ec",
                                 '. ci/publication-probe-common.sh; '
                                 'run_required probe "$1" sh -c \'cat "$1"; exit "$2"\' _ "$2" "$3"',
                                 "_", str(names), str(events), str(command_exit), env=env)
                    self.assertEqual(result.returncode, expected, result.stderr)
                    self.assertEqual(log.read_text(), content)
                    self.assertIn(content.rstrip(), result.stdout)


if __name__ == "__main__":
    unittest.main()

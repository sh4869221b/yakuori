#!/usr/bin/env python3
"""Offline example for the bundled four-column TSV. No game file access."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import sys

from check_generic import Invalid, compare, read_document, require, validate


def records(raw):
    require(raw.endswith(b"\n") and b"\r" not in raw, "expected LF records")
    rows = [s.split("\t") for s in raw[:-1].decode("utf-8").split("\n")]
    require(all(len(row) == 4 for row in rows), "expected four columns")
    return rows


def emit(rows):
    return "".join("\t".join(row) + "\n" for row in rows).encode("utf-8")


def extract(rows):
    units = []
    for key, speaker, scene, source in rows:
        spans = []
        for m in re.finditer(rb"\{name\}|</?b>", source.encode()):
            tag = m.group() != b"{name}"
            span = {"start": m.start(), "end": m.end(), "kind": "placeholder", "ordered": tag}
            if tag:
                span.update(kind="open_tag" if m.group() == b"<b>" else "close_tag", pair="b")
            spans.append(span)
        context = {"scene": scene}
        if speaker:
            context["speaker"] = speaker
        units.append({"id": key, "source": source, "protection": spans, "context": context})
    doc = {"schema": "yakuori.generic-json", "version": 1, "source_language": "en",
           "target_language": "ja",
           "scope": {"game_namespace": "sample-game", "artifact_namespace": "dialogue"},
           "units": units}
    validate(doc)
    return doc


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("work", type=Path)
    parser.add_argument("--translated", type=Path)
    args = parser.parse_args()
    folder = args.work
    raw = (Path(__file__).resolve().parents[1] / "examples" / "dialogue.tsv").read_bytes()
    rows = records(raw)
    require(emit(rows) == raw, "lossy round trip")
    doc = extract(rows)
    manifest = {"format": "sample-tsv-v1", "sha256": hashlib.sha256(raw).hexdigest(),
                "ids": [row[0] for row in rows]}
    source = folder / "source.json"
    info = folder / "manifest.json"
    if not args.translated:
        folder.mkdir(mode=0o700)
        with source.open("x", encoding="utf-8") as f:
            json.dump(doc, f, ensure_ascii=False, separators=(",", ":"))
        read_document(source)
        with info.open("x", encoding="utf-8") as f:
            json.dump(manifest, f)
        print("OK TSV round trip and extraction")
        return
    require(info.read_bytes() == json.dumps(manifest).encode(), "stale manifest")
    require(read_document(source)[0] == doc, "extracted source changed")
    translated, _ = read_document(args.translated)
    compare(doc, translated)
    texts = {u["id"]: u["translation"] for u in translated["units"]}
    rebuilt = []
    for key, speaker, scene, _ in rows:
        text = texts[key]
        require(not any(c in text for c in "\t\r\n"), "invalid TSV cell")
        require(len(text.encode()) <= 96, "text exceeds sample field size")
        rebuilt.append([key, speaker, scene, text])
    data = emit(rebuilt)
    require(records(data) == rebuilt, "round trip failed")
    result = folder / "dialogue-ja.tsv"
    with result.open("xb") as f:
        f.write(data)
    require(records(result.read_bytes()) == rebuilt, "readback failed")
    print("OK rebuilt and verified sample")


if __name__ == "__main__":
    try:
        main()
    except (Invalid, ValueError, OSError, RecursionError) as exc:
        print(str(exc) if isinstance(exc, Invalid) else type(exc).__name__, file=sys.stderr)
        sys.exit(1)

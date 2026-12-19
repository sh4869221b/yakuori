"""Fixture-only Wesnoth 1.18.5 experiment. No game paths, installation or publication."""
import argparse
import gettext
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "skills/yakuori-jp-localization/scripts"))
import check_generic as generic

DOMAIN = "wesnoth-Yakuori_Trial"
PIN = "891c11a1bd4820dff8e6f7978896bb110cac3a9ec7409bb293ffc623439e3bc8"
MARKS = re.compile(rb"\$name\||<b>|</b>")
KINDS = {b"$name|": "placeholder", b"<b>": "open_tag", b"</b>": "close_tag"}


def digest(data):
    return hashlib.sha256(data).hexdigest()


def quoted(text):
    return json.dumps(text, ensure_ascii=False)


def split_po(data):
    """Only the pinned header and simple, single-line singular entries."""
    header, *parts = data.decode("utf-8").removesuffix("\n").split("\n\n")
    entries = {}
    for block in parts:
        *comments, original, translated = block.split("\n")
        if (not all(c.startswith(("#: ", "#. ")) for c in comments)
                or not original.startswith("msgid ") or not translated.startswith("msgstr ")):
            raise ValueError("unsupported PO record")
        key = json.loads(original[6:])
        value = json.loads(translated[7:])
        if (type(key) is not str or not key or key in entries or key.count("^") > 1
                or type(value) is not str or not key.isprintable() or not value.isprintable()):
            raise ValueError("invalid or duplicate message")
        entries[key] = (comments, value)
    return header, entries


def render(header, entries):
    parts = [header]
    for key, (comments, value) in entries.items():
        parts.append("\n".join([*comments, "msgid " + quoted(key), "msgstr " + quoted(value)]))
    return ("\n\n".join(parts) + "\n").encode()


def controls(text):
    raw = text.encode()
    if (not text.strip() or not text.isprintable() or re.search(r"<b>\s*</b>", text)
            or re.search(rb"[$|^<>&%]", MARKS.sub(b"", raw))):
        raise ValueError("unsupported display text")
    return [m.group() for m in MARKS.finditer(raw)]


def identity(key):
    # Keep the entire lookup key, including the display hint, in the ID.
    return digest(key.encode())


def extract(entries):
    units = []
    for key, (_, old) in entries.items():
        if old:
            continue
        text = key.split("^", 1)[-1]
        controls(text)
        unit = {"id": identity(key), "source": text}
        for match in MARKS.finditer(text.encode()):
            kind = KINDS[match.group()]
            span = {"start": match.start(), "end": match.end(), "kind": kind, "ordered": True}
            if kind != "placeholder":
                span["pair"] = "b"
            unit.setdefault("protection", []).append(span)
        units.append(unit)
    doc = {"schema": "yakuori.generic-json", "version": 1,
           "source_language": "en", "target_language": "ja",
           "scope": {"game_namespace": "wesnoth-1.18.5",
                     "artifact_namespace": f"{DOMAIN}/ja/po-v1/{PIN}"},
           "units": units}
    generic.validate(doc, batch=True)
    return doc


def apply(entries, translated):
    source = extract(entries)
    generic.validate(translated, batch=True)
    generic.compare(source, translated)
    by_id = {unit["id"]: unit["translation"] for unit in translated["units"]}
    result = {}
    for key, (comments, old) in entries.items():
        if old:
            result[key] = (comments, old)
            continue
        value = by_id[identity(key)]
        if controls(key.split("^", 1)[-1]) != controls(value):
            raise ValueError("changed WML controls")
        result[key] = (comments, value)
    return result


def check_mo(mo, entries):
    reader = gettext.GNUTranslations(io.BytesIO(mo))
    expected = {key: text for key, (_, text) in entries.items() if text}
    # A gettext lookup alone could silently fall back to the msgid.
    if (reader.info().get("language") != "ja" or reader.charset() != "UTF-8"
            or set(reader._catalog) != {"", *expected}
            or any(reader.gettext(key) != value for key, value in expected.items())):
        raise ValueError("compiled catalog mismatch")


def catalog(header, entries):
    po = render(header, entries)
    reread_header, reread = split_po(po)
    if reread_header != header or list(reread.items()) != list(entries.items()):
        raise ValueError("PO round trip failed")
    mo = subprocess.run(["msgfmt", "--check", "-o", "-", "-"], input=po,
                        capture_output=True, check=True).stdout
    check_mo(mo, entries)
    return po, mo


def write(path, data):
    with path.open("xb") as f:
        f.write(data)


def prepare(work):
    data = (HERE / "testdata/ja.po").read_bytes()
    if digest(data) != PIN:
        raise ValueError("fixture changed")
    header, entries = split_po(data)
    po, mo = catalog(header, entries)
    if data != po:
        raise ValueError("lossy no-op")
    source = json.dumps(extract(entries), ensure_ascii=False, separators=(",", ":")).encode()
    manifest = {"schema": "wesnoth-catalog-trial/v1", "domain": DOMAIN,
                "po_sha256": PIN, "source_sha256": digest(source),
                "header_sha256": digest(header.encode()),
                "entries": [{"key_sha256": identity(key), "keep": bool(old)}
                            for key, (_, old) in entries.items()]}
    work.mkdir(mode=0o700)
    write(work / "manifest.json", json.dumps(manifest, indent=2).encode())
    write(work / "noop.po", po)
    write(work / "noop.mo", mo)
    write(work / "source.json", source)
    print("no-op OK", len(entries), "records", len(po), "bytes")
    return header, entries, source, manifest


def translate(work, cli, backend, header, entries, source, manifest):
    def batch(mode, *flags):
        return subprocess.run([cli, "batch", mode, "--reserve-bytes", "128", *flags,
                               work / "source.json"], capture_output=True, check=True)

    output = work / "translated.json"
    raw_plan = batch("plan").stdout
    plan = json.loads(raw_plan)
    total = len(plan["batches"])
    if not total or plan["original_sha256"] != digest(source):
        raise ValueError("unexpected batch plan")
    write(work / "plan.json", raw_plan)
    args = ["--backend", backend, "--work-dir", work / "batches", "--output", output]
    for mode in ("run", "verify"):
        result = batch(mode, *args)
        expected = f"yakuori: batches={total}/{total} state=published".encode()
        if not any(line == expected or line.startswith(expected + b" ")
                   for line in result.stderr.splitlines()):
            raise ValueError("incomplete batch")
        doc, _ = generic.read_document(output, max_bytes=total * generic.MAX_BYTES, batch=True)
        if mode == "run":
            generated = doc
        elif generated != doc:
            raise ValueError("translated document changed during verification")
        print(mode, "OK", total, "batches")
    if ((work / "source.json").read_bytes() != source
            or json.loads((work / "manifest.json").read_bytes()) != manifest):
        raise ValueError("changed batch input or manifest")
    final = apply(entries, doc)
    po, mo = catalog(header, final)
    stage = work / "staged"
    stage.mkdir(mode=0o700)
    write(stage / "ja.po", po)
    write(stage / (DOMAIN + ".mo"), mo)
    if (stage / "ja.po").read_bytes() != po or (stage / (DOMAIN + ".mo")).read_bytes() != mo:
        raise ValueError("staged files changed")
    check_mo((stage / (DOMAIN + ".mo")).read_bytes(), final)
    print("staged OK", len(doc["units"]), "translations", digest(po), digest(mo))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("work", type=Path, help="new private directory on ext4 or Btrfs")
    parser.add_argument("--yakuori", type=Path, help="explicit local Yakuori CLI binary")
    parser.add_argument("--backend", choices=["cpu", "webgpu", "rocm"])
    args = parser.parse_args()
    if bool(args.yakuori) != bool(args.backend):
        parser.error("specify both --yakuori and --backend to run real inference")
    os.umask(0o077)
    try:
        initial = prepare(args.work)
        if args.yakuori:
            translate(args.work, args.yakuori.resolve(strict=True), args.backend, *initial)
    except subprocess.CalledProcessError as exc:
        print("failed:", exc.cmd[1], exc.returncode, file=sys.stderr)
        return 1
    except (ValueError, OSError, RecursionError, KeyError, TypeError) as exc:
        print("failed:", type(exc).__name__, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())

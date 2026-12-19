#!/usr/bin/env python3
"""Read-only structural preflight for Yakuori Generic JSON v1.
Run Yakuori's Go validator and a separate reader for the game format too.
"""
import argparse
import json
import os
import stat
import sys

MAX_BYTES = 1495
MAX_UNITS = 76
MAX_STRING = 980
MAX_SOURCE = 1036
MAX_SPANS = 64
PLAN_BYTES = 256 * 1024
PLAN_UNITS = 4096


class Invalid(ValueError):
    pass


def require(condition, message):
    if not condition:
        raise Invalid(message)


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, "duplicate JSON key")
        result[key] = value
    return result


def reject_constant(_):
    raise Invalid("non-standard JSON constant")


def read_document(path, *, max_bytes=MAX_BYTES, batch=False):
    flags = os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW
    with open(path, "rb", opener=lambda p, _: os.open(p, flags)) as stream:
        require(stat.S_ISREG(os.fstat(stream.fileno()).st_mode), "expected regular file")
        raw = stream.read(max_bytes + 1)
    require(len(raw) <= max_bytes, f"artifact exceeds {max_bytes}-byte limit")
    data = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_object,
                      parse_constant=reject_constant)
    validate(data, batch=batch)
    return data, len(raw)


def fields(value, required, optional=()):
    require(type(value) is dict, "expected JSON object")
    keys = set(value)
    require(set(required) <= keys <= set(required) | set(optional),
            "missing or unknown object field")


def string(value, nonempty=False):
    require(type(value) is str, "expected string")
    require("\x00" not in value, "NUL in string")
    raw = value.encode("utf-8", errors="strict")
    require(len(raw) <= MAX_STRING, "string exceeds 980-byte limit")
    require(not nonempty or bool(value), "empty required string")
    return raw


def depth(value, level=1):
    if isinstance(value, dict):
        return max([level] + [depth(x, level + 1) for x in value.values()
                              if isinstance(x, (dict, list))])
    if isinstance(value, list):
        return max([level] + [depth(x, level + 1) for x in value
                              if isinstance(x, (dict, list))])
    return 0


def occurrences(haystack, needle):
    at = 0
    while True:
        at = haystack.find(needle, at)
        if at < 0:
            return
        yield (at, at + len(needle))
        at += 1


def spans_check(spans, source):
    require(type(spans) is list and len(spans) <= MAX_SPANS,
            "invalid protection list or span limit exceeded")
    last_end = 0
    stack = []
    declared = {}
    for span in spans:
        fields(span, ("start", "end", "kind", "ordered"), ("pair",))
        start, end, kind, ordered = (span[k] for k in ("start", "end", "kind", "ordered"))
        require(type(start) is int and type(end) is int and
                last_end <= start < end <= len(source), "invalid or overlapping span")
        require(type(ordered) is bool, "ordered must be boolean")
        # Strict UTF-8 decoding proves both offsets are character boundaries.
        source[:start].decode("utf-8")
        literal = source[start:end]
        literal.decode("utf-8")
        require(kind in ("placeholder", "open_tag", "close_tag"), "unknown span kind")
        if kind == "placeholder":
            require("pair" not in span, "placeholder must not have pair")
        else:
            require("pair" in span and ordered, "tag requires pair and ordered=true")
            string(span["pair"], True)
            if kind == "open_tag":
                stack.append(span["pair"])
            else:
                require(bool(stack) and stack[-1] == span["pair"], "unbalanced tag pair")
                stack.pop()
        declared.setdefault(literal, set()).add((start, end))
        last_end = end
    require(not stack, "unclosed tag")
    for literal, positions in declared.items():
        require(set(occurrences(source, literal)) == positions,
                "protected literal has undeclared occurrences")


def validate(doc, *, batch=False):
    fields(doc, ("schema", "version", "source_language", "target_language", "scope", "units"))
    require(doc["schema"] == "yakuori.generic-json" and type(doc["version"]) is int
            and doc["version"] == 1, "unexpected schema or version")
    string(doc["source_language"], True)
    string(doc["target_language"], True)
    fields(doc["scope"], ("game_namespace", "artifact_namespace"))
    for v in doc["scope"].values():
        string(v, True)
    units = doc["units"]
    limit = PLAN_UNITS if batch else MAX_UNITS
    require(type(units) is list and 1 <= len(units) <= limit, "invalid unit count")
    require(depth(doc) <= 5, "JSON container depth exceeds five")
    ids = set()
    total = 0
    for u in units:
        fields(u, ("id", "source"), ("translation", "protection", "context"))
        string(u["id"], True)
        require(u["id"] not in ids, "duplicate unit ID")
        ids.add(u["id"])
        raw = string(u["source"])
        total += len(raw)
        if "translation" in u:
            string(u["translation"])
        if "context" in u:
            fields(u["context"], (), ("speaker", "scene"))
            for v in u["context"].values():
                string(v, True)
        if "protection" in u:
            spans_check(u["protection"], raw)
    source_limit = PLAN_BYTES if batch else MAX_SOURCE
    require(total <= source_limit, f"total source bytes exceed {source_limit}")


def without_translation(unit):
    return {k: v for k, v in unit.items() if k != "translation"}


def check_literals(unit, text):
    """Check counts and the relative order of declared ordered literals."""
    src = unit["source"].encode()
    dst = text.encode()
    expected = []
    positions = {}
    for span in unit.get("protection", []):
        literal = src[span["start"]:span["end"]]
        positions.setdefault(literal, []).append(span["ordered"])
        if span["ordered"]:
            expected.append(literal)
    ordered = []
    for literal, flags in positions.items():
        found = list(occurrences(dst, literal))
        require(len(found) == len(flags), "protected literal count changed")
        require(len(set(flags)) == 1, "ambiguous ordering for repeated literal")
        if flags[0]:
            ordered.extend((start, literal) for start, _ in found)
    require([v for _, v in sorted(ordered)] == expected, "protected order changed")


def compare(src, dst):
    require({k: v for k, v in src.items() if k != "units"} ==
            {k: v for k, v in dst.items() if k != "units"}, "root metadata changed")
    require(len(src["units"]) == len(dst["units"]), "unit count changed")
    for index, (a, b) in enumerate(zip(src["units"], dst["units"]), start=1):
        require(without_translation(a) == without_translation(b),
                f"unit {index}: ID/order/source/protection/context changed")
        require("translation" in b, f"unit {index}: missing translation field")
        require(bool(a["source"]) == bool(b["translation"]),
                f"unit {index}: empty text mismatch")
        check_literals(a, b["translation"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="mode", required=True)
    pre = sub.add_parser("preflight")
    pre.add_argument("input")
    for mode in ("compare", "compare-batch"):
        cmp = sub.add_parser(mode)
        cmp.add_argument("input")
        cmp.add_argument("output")
    args = parser.parse_args()
    try:
        batch = args.mode == "compare-batch"
        src, size = read_document(args.input, max_bytes=PLAN_BYTES if batch else MAX_BYTES,
                                  batch=batch)
        if args.mode != "preflight":
            if batch:
                require(all("translation" not in u for u in src["units"]),
                        "batch source must be untranslated")
            # The CLI also checks the tighter limit based on the actual plan.
            cap = MAX_BYTES * len(src["units"]) if batch else MAX_BYTES
            dst, dst_size = read_document(args.output, max_bytes=cap, batch=batch)
            compare(src, dst)
            print(f"OK structural comparison, {len(src['units'])} units, {size} -> {dst_size} bytes")
        else:
            print(f"OK structural preflight, {len(src['units'])} units, {size} bytes")
        return 0
    except (Invalid, OSError, ValueError, UnicodeError, RecursionError) as exc:
        # Avoid echoing source text, arbitrary parser input or sensitive paths.
        msg = str(exc) if isinstance(exc, Invalid) else type(exc).__name__
        print(f"FAIL {msg}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())

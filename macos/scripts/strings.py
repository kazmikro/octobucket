#!/usr/bin/env python3
"""The translations of the macOS client (Resources/*.lproj).

The keys are what the compiler finds in String(localized:), Text("…") and the
like: a build with -emit-localized-strings writes them with the right format
specifiers. A translation lives in Localizable.strings, or, when the key has a
count (an integer specifier), in Localizable.stringsdict with the plural forms
one/few/many/other: Foundation does not inflect Russian, so
^[…](inflect: true) alone would give "2 объект".

    python3 -I macos/scripts/strings.py --update   # add new keys, drop gone ones
    python3 -I macos/scripts/strings.py --check    # fail on what is missing

--update adds a new key to Localizable.strings with the English text and an
UNTRANSLATED marker, which --check reports until the marker is removed (or the
key moves to Localizable.stringsdict). --stringsdata DIR takes the keys from the
.stringsdata of an earlier build instead of building.
"""

import argparse
import json
import plistlib
import re
import subprocess
import sys
import tempfile
from pathlib import Path

MACOS = Path(__file__).resolve().parent.parent
RESOURCES = MACOS / "Resources"
LANGUAGES = ["ru"]
TABLE = "Localizable"
MARKER = "UNTRANSLATED"
PLURAL_FORMS = ("one", "few", "many", "other")

# A printf specifier as Foundation reads it; %% is a literal percent sign and
# %#@name@ a variable of a .stringsdict entry.
SPEC = re.compile(
    r"%(?:%|(?:(\d+)\$)?(#@[A-Za-z0-9_]+@|[-+ #0']*\d*(?:\.\d+)?"
    r"(?:hh|h|ll|l|q|L|z|t|j)?[@dDiuUxXoOfFeEgGaAcCsSp]))"
)
INTEGER = re.compile(r"(?:hh|h|ll|l|q|z|t|j)?[dDiuUxXoO]$")


class SpecError(Exception):
    pass


def args_of(text, bound=None):
    """The arguments a format uses: {position: type}.

    bound is the position a plain specifier refers to inside a form of a
    .stringsdict variable (there it means the variable's own number).
    """
    used = {}
    sequential = 0
    for m in SPEC.finditer(text):
        if m.group(0) == "%%":
            continue
        kind = m.group(2)
        if kind.startswith("#@"):
            raise SpecError(f"variable {kind} outside NSStringLocalizedFormatKey")
        kind = re.sub(r"^[-+ #0']*\d*(?:\.\d+)?", "", kind)
        if m.group(1):
            pos = int(m.group(1))
        elif bound is not None:
            pos = bound
        else:
            sequential += 1
            pos = sequential
        if used.get(pos, kind) != kind:
            raise SpecError(f"argument {pos} is both %{used[pos]} and %{kind}")
        used[pos] = kind
    return used


def has_count(key):
    return any(INTEGER.search(t) for t in args_of(key).values())


def only_specifiers(key):
    return SPEC.sub("", key).strip() == ""


def needs_translation(key):
    return not only_specifiers(key)


# --- keys ---------------------------------------------------------------------


def build_keys(stringsdata_dir=None):
    """{key: (source file, comment)} in the order of the sources."""
    if stringsdata_dir:
        return read_stringsdata(Path(stringsdata_dir))
    with tempfile.TemporaryDirectory() as tmp:
        out = Path(tmp) / "strings"
        out.mkdir()
        # A scratch path of its own: the flags would otherwise invalidate the
        # usual build.
        subprocess.run(
            [
                "swift", "build", "--product", "Octobucket",
                "--scratch-path", str(Path(tmp) / "build"),
                "-Xswiftc", "-emit-localized-strings",
                "-Xswiftc", "-emit-localized-strings-path", "-Xswiftc", str(out),
            ],
            cwd=MACOS, check=True, stdout=sys.stderr,
        )
        return read_stringsdata(out)


def read_stringsdata(path):
    found = []
    for f in sorted(path.glob("*.stringsdata")):
        data = json.loads(f.read_text(encoding="utf-8"))
        source = Path(data.get("source", f.stem)).name
        for e in data.get("tables", {}).get(TABLE, []):
            line = e.get("location", {}).get("startingLine", 0)
            found.append((source, line, e["key"], e.get("comment") or ""))
    keys = {}
    for source, _line, key, comment in sorted(found, key=lambda e: (e[0], e[1])):
        if key not in keys:
            keys[key] = (source, comment)
        elif comment and comment not in keys[key][1].split(" / "):
            src, old = keys[key]
            keys[key] = (src, f"{old} / {comment}" if old else comment)
    return keys


# --- Localizable.strings --------------------------------------------------------

STRINGS_ESCAPES = {'"': '"', "\\": "\\", "n": "\n", "t": "\t", "r": "\r", "0": "\0"}


def read_strings(path):
    """{key: (value, comment)} of an old-style .strings file."""
    if not path.exists():
        return {}
    text = path.read_text(encoding="utf-8")
    entries = {}
    i, comment = 0, ""

    def string_at(j):
        if text[j] != '"':
            raise ValueError(f"{path}: a quoted string expected at offset {j}")
        j += 1
        out = []
        while text[j] != '"':
            c = text[j]
            if c == "\\":
                n = text[j + 1]
                if n == "U":
                    out.append(chr(int(text[j + 2 : j + 6], 16)))
                    j += 6
                    continue
                out.append(STRINGS_ESCAPES.get(n, n))
                j += 2
                continue
            out.append(c)
            j += 1
        return "".join(out), j + 1

    while i < len(text):
        if text[i].isspace():
            i += 1
        elif text.startswith("/*", i):
            end = text.index("*/", i)
            comment = text[i + 2 : end].strip()
            i = end + 2
        elif text.startswith("//", i):
            end = text.find("\n", i)
            i = len(text) if end < 0 else end
        else:
            key, i = string_at(i)
            while text[i].isspace():
                i += 1
            if text[i] != "=":
                raise ValueError(f"{path}: '=' expected after {key!r}")
            i += 1
            while text[i].isspace():
                i += 1
            value, i = string_at(i)
            while text[i].isspace():
                i += 1
            if text[i] != ";":
                raise ValueError(f"{path}: ';' expected after {key!r}")
            i += 1
            entries[key] = (value, comment)
            comment = ""
    return entries


def quote(s):
    s = s.replace("\\", "\\\\").replace('"', '\\"')
    return '"' + s.replace("\n", "\\n").replace("\t", "\\t") + '"'


def write_strings(path, entries, keys):
    """entries: {key: (value, untranslated)}, written in the order of keys."""
    lines = []
    for key, (source, comment) in keys.items():
        if key not in entries:
            continue
        value, untranslated = entries[key]
        note = f"{source}: {comment}" if comment else source
        if untranslated:
            note = f"{MARKER} {note}"
        lines.append(f"/* {note.replace('*/', '* /')} */\n{quote(key)} = {quote(value)};\n")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("\n".join(lines), encoding="utf-8")


# --- Localizable.stringsdict ----------------------------------------------------


def read_stringsdict(path):
    if not path.exists():
        return {}
    with path.open("rb") as f:
        return plistlib.load(f)


def write_stringsdict(path, entries):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("wb") as f:
        plistlib.dump(entries, f, sort_keys=True)


VARIABLE = re.compile(r"%(?:(\d+)\$)?#@([A-Za-z0-9_]+)@")


def plural_problems(key, entry):
    """What is wrong with the .stringsdict entry of key (empty when nothing)."""
    if not isinstance(entry, dict):
        return ["not a dictionary"]
    fmt = entry.get("NSStringLocalizedFormatKey")
    if not isinstance(fmt, str):
        return ["no NSStringLocalizedFormatKey"]
    want = args_of(key)
    problems = []
    # The variables take positions like other specifiers; a plain specifier in
    # a form refers to its variable's position.
    rest, variables, sequential = [], [], 0
    last = 0
    for m in SPEC.finditer(fmt):
        if m.group(0) == "%%":
            continue
        if m.group(2).startswith("#@"):
            name = m.group(2)[2:-1]
            if m.group(1):
                pos = int(m.group(1))
            else:
                sequential += 1
                pos = sequential
            variables.append((name, pos))
            rest.append(fmt[last : m.start()])
            last = m.end()
        elif not m.group(1):
            sequential += 1
            rest.append(fmt[last : m.start()] + f"%{sequential}${m.group(2)}")
            last = m.end()
    rest.append(fmt[last:])
    try:
        got = args_of("".join(rest))
    except SpecError as e:
        return [str(e)]
    if not variables:
        problems.append("no plural variable (%#@name@) in NSStringLocalizedFormatKey")
    for name, pos in variables:
        var = entry.get(name)
        if not isinstance(var, dict):
            problems.append(f"no variable {name}")
            continue
        if var.get("NSStringFormatSpecTypeKey") != "NSStringPluralRuleType":
            problems.append(f"{name}: NSStringFormatSpecTypeKey is not NSStringPluralRuleType")
        vtype = var.get("NSStringFormatValueTypeKey", "")
        if want.get(pos) != vtype:
            problems.append(f"{name}: argument {pos} of the key is %{want.get(pos)}, not %{vtype}")
        if not INTEGER.search(vtype or "-"):
            problems.append(f"{name}: plural forms need an integer argument")
        missing = [f for f in PLURAL_FORMS if not isinstance(var.get(f), str)]
        if missing:
            problems.append(f"{name}: no form {', '.join(missing)}")
        for form in PLURAL_FORMS:
            text = var.get(form)
            if not isinstance(text, str):
                continue
            if VARIABLE.search(text):
                problems.append(f"{name}.{form}: nested variables are not supported")
                continue
            try:
                used = args_of(text, bound=pos)
            except SpecError as e:
                problems.append(f"{name}.{form}: {e}")
                continue
            for p, t in used.items():
                if got.get(p, t) != t:
                    problems.append(f"{name}.{form}: argument {p} is %{got[p]} and %{t}")
                got.setdefault(p, t)
        got.setdefault(pos, vtype)
    if not problems and got != want:
        problems.append(f"arguments {fmt_args(got)} instead of {fmt_args(want)}")
    return problems


def fmt_args(args):
    return " ".join(f"{p}:%{t}" for p, t in sorted(args.items())) or "none"


# --- commands -------------------------------------------------------------------


def paths(lang):
    d = RESOURCES / f"{lang}.lproj"
    return d / f"{TABLE}.strings", d / f"{TABLE}.stringsdict"


def update(keys):
    for lang in LANGUAGES:
        strings_path, dict_path = paths(lang)
        strings = read_strings(strings_path)
        plurals = read_stringsdict(dict_path)
        plurals = {k: v for k, v in plurals.items() if k in keys}
        entries = {}
        added = 0
        for key in keys:
            if not needs_translation(key) or key in plurals:
                continue
            if key in strings:
                value, comment = strings[key]
                entries[key] = (value, comment.startswith(MARKER))
            else:
                entries[key] = (key, True)
                added += 1
        write_strings(strings_path, entries, keys)
        write_stringsdict(dict_path, plurals)
        print(f"{lang}: {len(entries)} strings, {len(plurals)} plurals, {added} new")


def check(keys):
    failures = []
    for lang in LANGUAGES:
        strings_path, dict_path = paths(lang)
        strings = read_strings(strings_path)
        plurals = read_stringsdict(dict_path)

        def fail(key, what):
            failures.append(f"{lang}: {key!r}: {what}")

        for key in keys:
            if not needs_translation(key):
                continue
            if has_count(key):
                if key not in plurals:
                    fail(key, f"a count without plural forms in {dict_path.name}")
                if key in strings:
                    fail(key, f"in {strings_path.name} too (the plural forms win)")
            elif key not in strings:
                fail(key, "no translation")
        for key, (value, comment) in strings.items():
            if key not in keys:
                fail(key, "no longer in the code (run --update)")
                continue
            if comment.startswith(MARKER):
                fail(key, "not translated yet")
            try:
                want, got = args_of(key), args_of(value)
            except SpecError as e:
                fail(key, str(e))
                continue
            if want != got:
                fail(key, f"the translation has {fmt_args(got)}, the key {fmt_args(want)}")
        for key, entry in plurals.items():
            if key not in keys:
                fail(key, "no longer in the code (run --update)")
                continue
            for p in plural_problems(key, entry):
                fail(key, p)
    for f in failures:
        print(f, file=sys.stderr)
    total = sum(needs_translation(k) for k in keys)
    if failures:
        print(f"{len(failures)} problems ({total} keys)", file=sys.stderr)
        return 1
    print(f"translations complete: {total} keys, {', '.join(LANGUAGES)}")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--update", action="store_true")
    mode.add_argument("--check", action="store_true")
    parser.add_argument("--stringsdata", metavar="DIR")
    opts = parser.parse_args()
    keys = build_keys(opts.stringsdata)
    if opts.update:
        update(keys)
        return 0
    return check(keys)


if __name__ == "__main__":
    sys.exit(main())

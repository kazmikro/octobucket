#!/usr/bin/env bash
# Extracts translatable strings into octobucket.pot and merges them into every
# <lang>/octobucket.po. Run from anywhere: frontend/po/extract.sh
set -euo pipefail
cd "$(dirname "$0")/.."

KEYWORDS=(-ki18n:1 -ki18nc:1c,2 -ki18np:1,2 -ki18ncp:1c,2,3 -kI18N_NOOP:1 -kI18NC_NOOP:1c,2)
COMMON=(--from-code=UTF-8 --add-comments=TRANSLATORS: --package-name=octobucket --msgid-bugs-address= --no-wrap)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
find src -name '*.cpp' | sort > "$tmp/cpp"
find qml -name '*.qml' -o -name '*.js' | sort > "$tmp/qml"

xgettext "${COMMON[@]}" -C --kde "${KEYWORDS[@]}" -f "$tmp/cpp" -o "$tmp/cpp.pot"
xgettext "${COMMON[@]}" -L JavaScript "${KEYWORDS[@]}" -f "$tmp/qml" -o "$tmp/qml.pot"
msgcat --no-wrap --use-first "$tmp/cpp.pot" "$tmp/qml.pot" -o po/octobucket.pot

for po in po/*/octobucket.po; do
  msgmerge --quiet --update --backup=none --no-wrap --no-fuzzy-matching "$po" po/octobucket.pot
done
echo "po/octobucket.pot: $(grep -c '^msgid ' po/octobucket.pot) messages"

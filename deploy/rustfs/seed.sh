#!/usr/bin/env bash
# Seeds the RustFS test server with users, buckets and objects used by the test suites.
# Runs inside the octobucket/rustfs-seed image (has mc). Safe to re-run.
set -euo pipefail

M=octo
mc alias set "$M" http://rustfs:9000 "$ROOT_USER" "$ROOT_PASSWORD" >/dev/null

# The last object written below doubles as a "seed complete" marker: re-running
# on an already seeded server is a no-op (use `make rustfs-reset` for a clean slate).
if mc stat "$M/seed-locked/locked.txt" >/dev/null 2>&1; then
  echo "already seeded"
  exit 0
fi

echo "== users"
mc admin user add "$M" admin    admin-secret-0001    >/dev/null
mc admin user add "$M" readonly readonly-secret-0001 >/dev/null
mc admin user add "$M" noaccess noaccess-secret-0001 >/dev/null
mc admin user add "$M" scoped   scoped-secret-0001   >/dev/null
mc admin policy create "$M" itest-scoped   /seed/policies/itest-scoped.json   >/dev/null
# A built-in "readonly" lacks ListBucket; ours is a realistic read-only user.
mc admin policy create "$M" itest-readonly /seed/policies/itest-readonly.json >/dev/null
mc admin policy attach "$M" readwrite      --user admin    >/dev/null 2>&1 || true
mc admin policy attach "$M" itest-readonly --user readonly >/dev/null 2>&1 || true
mc admin policy attach "$M" itest-scoped --user scoped   >/dev/null 2>&1 || true

echo "== buckets"
mc mb --ignore-existing "$M/seed-plain" >/dev/null
mc mb --ignore-existing "$M/seed-versioned" >/dev/null
mc version enable "$M/seed-versioned" >/dev/null
mc mb --ignore-existing --with-lock "$M/seed-locked" >/dev/null

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "== seed-plain/many/ (2500 keys)"
mkdir -p "$work/many"
for i in $(seq -w 1 2500); do printf 'object %s\n' "$i" > "$work/many/obj-$i.txt"; done
mc cp --recursive --quiet "$work/many/" "$M/seed-plain/many/" >/dev/null

echo "== seed-plain/nested/ (depth 4)"
mkdir -p "$work/nested/a/b/c/d" "$work/nested/x"
echo deep  > "$work/nested/a/b/c/d/deep.txt"
echo mid   > "$work/nested/a/b/mid.txt"
echo top   > "$work/nested/a/top.txt"
echo other > "$work/nested/x/other.txt"
mc cp --recursive --quiet "$work/nested/" "$M/seed-plain/nested/" >/dev/null

echo "== seed-plain/weird/ (unicode & special characters)"
for k in "пробел и кириллица.txt" "a+b=c&d.txt" "emoji-🐧.txt" "percent%20literal.txt" "quote'and\"dq.txt"; do
  printf '%s\n' "$k" | mc pipe --quiet "$M/seed-plain/weird/$k" >/dev/null
done

# Raw signed PUT for keys mc refuses or normalises (trailing "/", "//").
s3put() { # s3put <bucket/key> [data]
  curl -fsS --aws-sigv4 "aws:amz:us-east-1:s3" --user "$ROOT_USER:$ROOT_PASSWORD" \
    -X PUT --data-binary "${2-}" "http://rustfs:9000/$1" >/dev/null
}

echo "== seed-plain edge objects"
mc pipe --quiet "$M/seed-plain/empty.bin" < /dev/null >/dev/null
s3put "seed-plain/folder/"
s3put "seed-plain/folder/inside.txt" "inside"
# NOTE: RustFS rejects keys with "//" (400), as MinIO did; that case is
# covered only by real-provider tests (AWS), see deploy/rustfs/README.md.
head -c $((64 * 1024 * 1024)) /dev/urandom > "$work/64mb.bin"
mc cp --quiet "$work/64mb.bin" "$M/seed-plain/big/64mb.bin" >/dev/null
sha256sum "$work/64mb.bin" | cut -d' ' -f1 | mc pipe --quiet "$M/seed-plain/big/64mb.bin.sha256" >/dev/null

echo "== seed-versioned (versions + delete marker)"
for v in 1 2 3; do printf 'version: %s\n' "$v" | mc pipe --quiet "$M/seed-versioned/config/app.yaml" >/dev/null; done
mc rm --quiet "$M/seed-versioned/config/app.yaml" >/dev/null
printf 'alive\n' | mc pipe --quiet "$M/seed-versioned/config/alive.yaml" >/dev/null

echo "== seed-locked (governance retention)"
mc retention set --default GOVERNANCE 1d "$M/seed-locked" >/dev/null
printf 'locked\n' | mc pipe --quiet "$M/seed-locked/locked.txt" >/dev/null

echo "== done"
mc ls --recursive --versions "$M/seed-versioned"
mc du "$M/seed-plain"

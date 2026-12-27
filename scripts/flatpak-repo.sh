#!/usr/bin/env bash
# Signs the apps of the given Flatpak repositories (one per architecture) and
# writes what a release publishes to <out>:
#   site/                      files for the website: flatpak/repo, *.flatpakref, *.flatpakrepo
#   octobucket-<version>-<arch>.flatpak
#
#   GPG_KEY=<fingerprint> scripts/flatpak-repo.sh <version> <out> <repo>...
#
# SITE_URL is where site/ is served. The key must work without a passphrase.
set -euo pipefail

version=${1:?version} out=${2:?output directory}
shift 2
: "${GPG_KEY:?fingerprint of the signing key}"

app=io.github.kazmikro.octobucket
branch=stable
site_url=${SITE_URL:-https://kazmikro.github.io/octobucket}
repo_url=$site_url/flatpak/repo/
runtime_repo=https://dl.flathub.org/repo/flathub.flatpakrepo

if [[ -e $out ]]; then
  echo "$out already exists" >&2
  exit 1
fi
repo=$out/site/flatpak/repo
mkdir -p "$out/site/flatpak"
ostree init --repo="$repo" --mode=archive

# Only the app itself: the .Debug extension would multiply the size of the site.
arches=()
for src in "$@"; do
  for ref in $(ostree refs --repo="$src" --list "app/$app"); do
    flatpak build-commit-from --no-update-summary --gpg-sign="$GPG_KEY" \
      --src-repo="$src" "$repo" "$ref"
    IFS=/ read -r _ _ arch ref_branch <<<"$ref"
    [[ $ref_branch == "$branch" ]] || { echo "unexpected branch: $ref" >&2; exit 1; }
    arches+=("$arch")
  done
done
[[ ${#arches[@]} -eq $# ]] || { echo "expected one app per repository" >&2; exit 1; }

flatpak build-update-repo --title=Octobucket --default-branch="$branch" \
  --gpg-sign="$GPG_KEY" --generate-static-deltas "$repo"

gpg --export "$GPG_KEY" >"$out/key.gpg"
key=$(base64 -w0 "$out/key.gpg")

cat >"$out/site/octobucket.flatpakref" <<EOF
[Flatpak Ref]
Title=Octobucket
Name=$app
Branch=$branch
Url=$repo_url
SuggestRemoteName=octobucket
Homepage=$site_url
RuntimeRepo=$runtime_repo
IsRuntime=false
GPGKey=$key
EOF

cat >"$out/site/octobucket.flatpakrepo" <<EOF
[Flatpak Repo]
Title=Octobucket
Url=$repo_url
Homepage=$site_url
Comment=Desktop manager for S3, FTP and SFTP storage
DefaultBranch=$branch
GPGKey=$key
EOF

for arch in "${arches[@]}"; do
  flatpak build-bundle --arch="$arch" --repo-url="$repo_url" --runtime-repo="$runtime_repo" \
    --gpg-keys="$out/key.gpg" "$repo" "$out/octobucket-$version-$arch.flatpak" "$app" "$branch"
done
rm -f "$out/key.gpg" "$repo/.lock"

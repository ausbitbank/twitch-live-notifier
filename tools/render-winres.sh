#!/usr/bin/env bash
# Render winres/winres.json for a release version. The JSON template keeps a
# __VERSION__ placeholder so product, file, and assembly identity versions never
# drift from the release tag.
set -euo pipefail

version="${1:?usage: render-winres.sh <version>}"
version="${version#v}"
version="${version%%-*}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

sed "s/__VERSION__/${version}/g" "$root/winres/winres.json"

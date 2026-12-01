#!/usr/bin/env bash
# Downloads the frontend vendor files at pinned versions. Run from the repo root.
# Each download must match its SHA-256 in VERSIONS, or the script fails and changes no file.
# --update writes the hashes of the new downloads to VERSIONS. Use it only to change a pin.
set -euo pipefail

update=false
case "${1:-}" in
  "") ;;
  --update) update=true ;;
  *) echo "usage: $0 [--update]" >&2; exit 2 ;;
esac

dir=internal/web/static/vendor
mkdir -p "$dir" tmp
work=$(mktemp -d tmp/vendor.XXXXXX)
trap 'rm -rf "$work"' EXIT

# file package@version path-in-package
files=(
  "preact.mjs preact@11.2.0 dist/preact.mjs"
  "hooks.mjs preact@11.2.0 hooks/dist/hooks.mjs"
  "htm.mjs htm@3.1.1 dist/htm.module.js"
)

for entry in "${files[@]}"; do
  read -r file pkg path <<< "$entry"
  curl -fsSL -o "$work/$file" "https://cdn.jsdelivr.net/npm/$pkg/$path"
  sum=$(shasum -a 256 "$work/$file" | cut -d' ' -f1)
  if ! $update; then
    want=$(awk -v f="$file" -v p="$pkg" '$1 == f && $2 == p { print $3 }' "$dir/VERSIONS" 2>/dev/null || true)
    if [[ "$sum" != "$want" ]]; then
      echo "hash mismatch for $file ($pkg): got $sum, want ${want:-no pinned hash}" >&2
      echo "run with --update only if you changed the pin on purpose" >&2
      exit 1
    fi
  fi
  echo "$file $pkg $sum" >> "$work/VERSIONS"
done

for entry in "${files[@]}"; do
  read -r file _ <<< "$entry"
  mv "$work/$file" "$dir/$file"
done
mv "$work/VERSIONS" "$dir/VERSIONS"

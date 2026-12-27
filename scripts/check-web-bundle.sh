#!/usr/bin/env bash
set -euo pipefail

DIST_DIR="${1:-web/workspace/dist}"
MAX_RAW_BYTES=$((3 * 1024 * 1024))
MAX_GZIP_BYTES=$((1200 * 1024))
MAX_ENTRY_GZIP_BYTES=$((420 * 1024))

if [ ! -d "$DIST_DIR" ]; then
  echo "ERROR: dist directory not found: $DIST_DIR" >&2
  exit 1
fi

if [ ! -f "$DIST_DIR/index.html" ]; then
  echo "ERROR: index.html missing in $DIST_DIR" >&2
  exit 1
fi

raw_total=0
gzip_total=0
entry_gzip_total=0

while IFS= read -r -d '' file; do
  size=$(wc -c < "$file")
  gz_size=$(gzip -c -9 "$file" | wc -c)
  raw_total=$((raw_total + size))
  gzip_total=$((gzip_total + gz_size))
done < <(find "$DIST_DIR" -type f -print0)

while IFS= read -r rel_asset; do
  asset_path="${DIST_DIR}/${rel_asset#/}"
  if [ ! -f "$asset_path" ]; then
    echo "ERROR: index.html references missing entry asset: $asset_path" >&2
    exit 1
  fi
  gz_size=$(gzip -c -9 "$asset_path" | wc -c)
  entry_gzip_total=$((entry_gzip_total + gz_size))
done < <(grep -Eo '(src|href)="/assets/[^"]+\.(js|css)"' "$DIST_DIR/index.html" | sed -E 's/^(src|href)="([^"]+)"$/\2/' | sort -u)

if [ "$entry_gzip_total" -eq 0 ]; then
  echo "ERROR: no entry JS/CSS assets discovered in $DIST_DIR/index.html" >&2
  exit 1
fi

echo "web/workspace/dist raw=${raw_total} bytes (limit ${MAX_RAW_BYTES}), gzip=${gzip_total} bytes (limit ${MAX_GZIP_BYTES}), entry_gzip=${entry_gzip_total} bytes (limit ${MAX_ENTRY_GZIP_BYTES})"

if [ "$raw_total" -gt "$MAX_RAW_BYTES" ]; then
  echo "ERROR: raw bundle size ${raw_total} exceeds ${MAX_RAW_BYTES} bytes (3.0 MiB)" >&2
  exit 1
fi

if [ "$gzip_total" -gt "$MAX_GZIP_BYTES" ]; then
  echo "ERROR: gzip bundle size ${gzip_total} exceeds ${MAX_GZIP_BYTES} bytes (1200 KiB)" >&2
  exit 1
fi

if [ "$entry_gzip_total" -gt "$MAX_ENTRY_GZIP_BYTES" ]; then
  echo "ERROR: initial entry JS+CSS gzip size ${entry_gzip_total} exceeds ${MAX_ENTRY_GZIP_BYTES} bytes (420 KiB); keep new routes lazy-loaded" >&2
  exit 1
fi

if grep -REin '(href|src)[[:space:]]*=[[:space:]]*["'\'']https?://|@import[[:space:]]+url\(["'\'']?https?://|url\(["'\'']?https?://' "$DIST_DIR" --include='*.html' --include='*.css' --include='*.js' >/dev/null; then
  echo "ERROR: external http(s):// asset or CDN link detected in $DIST_DIR" >&2
  grep -REin '(href|src)[[:space:]]*=[[:space:]]*["'\'']https?://|@import[[:space:]]+url\(["'\'']?https?://|url\(["'\'']?https?://' "$DIST_DIR" --include='*.html' --include='*.css' --include='*.js' >&2
  exit 1
fi

echo "PASS: web/workspace/dist meets size and self-hosted asset constraints."

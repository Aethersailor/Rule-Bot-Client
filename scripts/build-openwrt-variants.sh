#!/usr/bin/env bash
set -euo pipefail

SOURCE="$(realpath "${1:?source checkout is required}")"
OUTPUT="$(realpath -m "${2:?output directory is required}")"
SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release-group.sh
. "$SCRIPT_DIR/release-group.sh"
: "${COMMIT:?full source commit is required}"
: "${VERSION:?package version is required}"
BUILD_DATE="${BUILD_DATE:-1970-01-01T00:00:00Z}"
export COMMIT VERSION BUILD_DATE

mkdir -p "$OUTPUT"
python3 "$SCRIPT_DIR/openwrt-targets.py" variants > "$OUTPUT/variants.tsv"
while IFS=$'\t' read -r variant arch arm go386 gomips gomips64; do
  in_release_group "$arch" || continue
  mkdir -p "$OUTPUT/$variant"
  (
    cd "$SOURCE"
    export TARGET_ARCH="$arch" TARGET_ARM="${arm#-}" GO386="$go386" \
      TARGET_MIPS="$gomips" GOMIPS64="$gomips64" GOAMD64=v1
    # Rebuilding an older release still requires both standalone programs.
    if [ ! -f cmd/rule-bot-client-openwrt/collector.go ]; then
      OUTPUT="$OUTPUT/$variant/rule-bot-client" sh scripts/build-one.sh
    fi
    TARGET_LABEL="openwrt-$variant" OUTPUT="$OUTPUT/$variant/rule-bot-client-openwrt" sh scripts/build-openwrt-helper.sh
  )
done < "$OUTPUT/variants.tsv"

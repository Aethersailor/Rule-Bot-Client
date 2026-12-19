#!/usr/bin/env bash
set -euo pipefail

MANAGER="${1:?package manager is required}"
SOURCE="$(realpath "${2:?source checkout is required}")"
BINARIES="$(realpath "${3:?compiled variants are required}")"
OUTPUT="$(realpath -m "${4:?artifact output directory is required}")"
SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
: "${COMMIT:?full source commit is required}"
: "${VERSION:?package version is required}"
case "$MANAGER" in ipk|apk) ;; *) exit 2 ;; esac
mkdir -p "$OUTPUT"
WORK="$(mktemp -d "${RUNNER_TEMP:-/var/tmp}/codex-openwrt-batch-XXXXXX")"
cleanup() {
  local target
  target="$(realpath "$WORK")"
  if [ ! -L "$WORK" ] && [[ "$target" == "${RUNNER_TEMP:-/var/tmp}"/codex-openwrt-batch-* ]]; then
    rm -rf -- "$target"
  fi
}
trap cleanup EXIT

base="$(python3 "$SCRIPT_DIR/openwrt-targets.py" sdk "$MANAGER")"
curl --fail --location --retry 2 --max-time 60 "$base/sha256sums" -o "$WORK/sha256sums"
sdk="$(awk '{name=$2; sub(/^\*/, "", name); if (name ~ /^openwrt-sdk-.*\.Linux-x86_64\.tar\.zst$/) {print name; exit}}' "$WORK/sha256sums")"
test -n "$sdk"
sdk_sha256="$(awk -v name="$sdk" '{file=$2; sub(/^\*/, "", file); if (file == name) {print $1; exit}}' "$WORK/sha256sums")"
curl --fail --location --retry 2 --max-time 300 "$base/$sdk" -o "$WORK/sdk.tar.zst"
printf '%s  %s\n' "$sdk_sha256" "$WORK/sdk.tar.zst" | sha256sum -c -
tar --zstd -xf "$WORK/sdk.tar.zst" -C "$WORK"
SDK_DIR="$(find "$WORK" -maxdepth 1 -type d -name 'openwrt-sdk-*' -print -quit)"
test -n "$SDK_DIR"
# The SDK pins the LuCI revision. Only the translation compiler is needed,
# not a full feeds checkout and package-index generation.
luci_revision="$(awk '$1 == "src-git" && $2 == "luci" { sub(/^.*\^/, "", $3); print $3; exit }' "$SDK_DIR/feeds.conf.default")"
[[ "$luci_revision" =~ ^[a-f0-9]{40}$ ]]
git init -q "$WORK/luci"
git -C "$WORK/luci" fetch -q --no-tags --depth=1 https://github.com/openwrt/luci.git "$luci_revision"
git -C "$WORK/luci" checkout -q FETCH_HEAD -- modules/luci-base/src
make -C "$WORK/luci/modules/luci-base/src" po2lmo CC=cc
install -D -m 0755 "$WORK/luci/modules/luci-base/src/po2lmo" "$SDK_DIR/staging_dir/hostpkg/bin/po2lmo"

package=luci-app-rule-bot-client
cp -a "$SOURCE/openwrt/package/$package" "$SDK_DIR/package/$package"
printf '%s\n' "CONFIG_PACKAGE_$package=y" >> "$SDK_DIR/.config"
make -C "$SDK_DIR" defconfig RULE_BOT_CLIENT_VERSION="$VERSION"
python3 "$SCRIPT_DIR/openwrt-targets.py" packages "$MANAGER" > "$WORK/packages.tsv"

# Run only the native package target. Each invocation has its own source,
# stamps, .provides, temporary files and output (APK names omit the arch).
# The SDK's shared configuration, toolchain and host tools stay read-only.
package_architecture() {
  local architecture=$1 variant=$2 binary file
  local root="$WORK/$architecture" directory="$OUTPUT/$MANAGER-$architecture"
  local pkg="$root/package/$package"
  mkdir -p "$root/package" "$root/tmp" "$directory"
  cp -a "$SDK_DIR/package/$package" "$pkg"
  mkdir -p "$pkg/src"
  ln -s "$SDK_DIR/tmp/.packageauxvars" "$root/tmp/.packageauxvars"
  local binaries=(rule-bot-client-openwrt)
  if [ ! -f "$SOURCE/cmd/rule-bot-client-openwrt/collector.go" ]; then
    binaries+=(rule-bot-client)
  fi
  for binary in "${binaries[@]}"; do
    install -m 0755 "$BINARIES/$variant/$binary" "$pkg/src/$binary"
  done

  # Match the locale and package origin of a top-level SDK invocation.
  LC_ALL=C PATH="$SDK_DIR/staging_dir/host/bin:$SDK_DIR/staging_dir/hostpkg/bin:$PATH" \
    make -s -C "$pkg" prepare-package-install TOPDIR="$SDK_DIR" \
      SOURCE="feeds/base/$package" PKG_BUILD_DIR="$root/build" OUTPUT_DIR="$root/out" \
      STAMP_INSTALLED="$root/.installed" TMP_DIR="$root/tmp" PKG_INFO_DIR="$root/info" \
      RULE_BOT_CLIENT_VERSION="$VERSION" RULE_BOT_CLIENT_PACKAGE_ARCH="$architecture" \
      > "$root/build.log" 2>&1 || { cat "$root/build.log" >&2; return 1; }

  local files=()
  mapfile -t files < <(find "$root/out" -type f -name "$package*.$MANAGER")
  if [ "${#files[@]}" -ne 1 ]; then
    echo "Expected one $MANAGER package for $architecture, found ${#files[@]}" >&2
    return 1
  fi
  file="${files[0]}"
  cp "$file" "$directory/"
  local package_sha256
  package_sha256="$(sha256sum "$file" | awk '{print $1}')"
  jq -n --arg head_sha "$COMMIT" --arg workflow_run "${GITHUB_RUN_ID:-local}" \
    --arg manager "$MANAGER" --arg package_arch "$architecture" --arg variant "$variant" \
    --arg package "${file##*/}" --arg sha256 "$package_sha256" --argjson size "$(stat -c %s "$file")" \
    --arg sdk_url "$base/$sdk" --arg sdk_sha256 "$sdk_sha256" \
    '{head_sha:$head_sha,workflow_run:$workflow_run,manager:$manager,package_arch:$package_arch,variant:$variant,package:$package,sha256:$sha256,size:$size,sdk_url:$sdk_url,sdk_sha256:$sdk_sha256}' \
    > "$directory/manifest.json"
  echo "Packaged $MANAGER $architecture ($variant)"
}

export -f package_architecture
export MANAGER SOURCE BINARIES OUTPUT WORK SDK_DIR package base sdk sdk_sha256
workers=$(nproc)
if (( workers > 4 )); then workers=4; fi
xargs -r -n 2 -P "$workers" bash -euo pipefail -c 'package_architecture "$@"' _ < "$WORK/packages.tsv"

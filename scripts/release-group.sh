#!/bin/sh

# Keep matching standalone and OpenWrt targets on the same runner. Their
# link flags differ, but Go can reuse the same compiled dependency graph.
in_release_group() {
  case "${RELEASE_GROUP:-all}:$1" in
    all:* | x86:amd64 | x86:386 | arm:arm | arm:arm64 | \
    mips:mips | mips:mipsle | mips64:mips64 | mips64:mips64le | \
    other:loong64 | other:riscv64 | other:windows) return 0 ;;
    *) return 1 ;;
  esac
}

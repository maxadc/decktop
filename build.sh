#!/usr/bin/env bash
# decktop 一键编译脚本
#
#   ./build.sh            构建 -> bin/decktop (Linux) + bin/decktop.exe (Windows)
#   ./build.sh win        只构建 Windows 版 -> bin/decktop.exe
#   ./build.sh test       单元测试
#   ./build.sh smoke      真 PTY 集成冒烟 (缩放/输入/鼠标/退出)
#   ./build.sh install    构建并安装到 /usr/local/bin/decktop (原子替换, 运行中也可装;
#                         并保留 /usr/local/bin/gpumon 软链兼容旧命令名)
#   ./build.sh clean      清理产物
#
# 依赖按 Go 默认行为拉取（可设 GOPROXY 覆盖）；离线环境可:
#   GOPROXY=off ./build.sh
set -euo pipefail
cd "$(dirname "$0")"

GO="${GO:-}"
if [[ -z "$GO" ]]; then
  if [[ -x /usr/local/go/bin/go ]]; then GO=/usr/local/go/bin/go
  elif command -v go >/dev/null 2>&1; then GO=go
  else
    echo "找不到 Go 工具链 (可指定: GO=/path/to/go ./build.sh)" >&2
    exit 1
  fi
fi

LDFLAGS="-s -w"

# bump_version: 读 version.yml(前两段手工维护), patch 自动 +1 写回, 并拼出
# VERSION=vM.m.p 注入 ldflags。任何打包入口(build/win/install/smoke)都先调它。
bump_version() {
  local f="version.yml"
  [[ -f "$f" ]] || printf 'major: 0\nminor: 0\npatch: 0\n' > "$f"
  local maj min pat
  maj=$(sed -n 's/^major:[[:space:]]*\([0-9]\+\).*/\1/p' "$f")
  min=$(sed -n 's/^minor:[[:space:]]*\([0-9]\+\).*/\1/p' "$f")
  pat=$(sed -n 's/^patch:[[:space:]]*\([0-9]\+\).*/\1/p' "$f")
  : "${maj:=0}" "${min:=0}" "${pat:=0}"
  pat=$((pat + 1))
  sed -i "s/^patch:.*/patch: $pat/" "$f"
  VERSION="v${maj}.${min}.${pat}"
  # 构建信息: commit(短哈希, 有未提交改动加 -dirty)+UTC 日期; 非 git 环境回落 dev。
  COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo dev)
  if [[ "$COMMIT" != "dev" ]] && ! git diff --quiet 2>/dev/null; then
    COMMIT="${COMMIT}-dirty"
  fi
  BUILD_DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  LDFLAGS="-s -w -X main.appVersion=${VERSION} -X main.buildCommit=${COMMIT} -X main.buildDate=${BUILD_DATE}"
  BUILD_INFO="decktop ${VERSION} commit ${COMMIT} date ${BUILD_DATE}"
}

build() {
  "$GO" build -trimpath -ldflags "$LDFLAGS" -o bin/decktop ./cmd/decktop
  echo "构建完成: $(pwd)/bin/decktop ($("${GO}" version | awk '{print $3}'))"
  echo "${BUILD_INFO:-decktop dev}"
}

# Windows 版: 无 cgo, ConPTY 走 Win32 API(见 pane_start_windows.go)。
build_win() {
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 "$GO" build -trimpath -ldflags "$LDFLAGS" -o bin/decktop.exe ./cmd/decktop
  echo "构建完成: $(pwd)/bin/decktop.exe (windows/amd64)"
  echo "${BUILD_INFO:-decktop dev}"
}

case "${1:-build}" in
  build)
    bump_version
    build
    build_win
    ;;
  win)
    bump_version
    build_win
    ;;
  test)
    "$GO" test ./...
    ;;
  smoke)
    bump_version
    build
    python3 scripts/smoke_test.py "$(pwd)/bin/decktop"
    ;;
  vet)
    "$GO" vet ./...
    ;;
  install)
    bump_version
    build
    install -m 0755 bin/decktop bin/decktop.$$
    mv -f "bin/decktop.$$" /usr/local/bin/decktop   # mv 原子替换, ETXTBSY 也不怕
    ln -sfn decktop /usr/local/bin/gpumon            # 旧命令名软链, 照顾肌肉记忆
    echo "安装完成: /usr/local/bin/decktop (gpumon -> decktop)"
    ;;
  clean)
    rm -rf bin
    echo "已清理 bin/"
    ;;
  *)
    sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'
    exit 1
    ;;
esac

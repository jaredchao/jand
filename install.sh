#!/bin/sh
# Install the matching macOS or Linux archive and verify its SHA-256.
# JAND_INSTALL_DIR changes the destination. JAND_NO_SETUP=1 skips setup.
# The repository installer supports JAND_VERSION for older GitHub releases.
# Site installers pin an edition and version on the site that serves them.
set -eu

site_base=''
site_version=''
edition='cn'
repo='jaredchao/jand'
fallback_version='v0.6.0'
dir="${JAND_INSTALL_DIR:-${HOME}/.local/bin}"

message() {
  if [ "$edition" = global ]; then printf '%s\n' "$2"; else printf '%s\n' "$1"; fi
}
fail() { message "安装失败：$1" "Installation failed: $2" >&2; exit 1; }

case "$(uname -s)" in
  Darwin) os=macos ;;
  Linux) os=linux ;;
  *) fail "不支持的系统 $(uname -s)。Windows 请用 install.ps1。" "Unsupported OS $(uname -s). On Windows, use install.ps1." ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "不支持的处理器架构 $(uname -m)" "Unsupported processor architecture $(uname -m)." ;;
esac
command -v curl >/dev/null 2>&1 || fail "需要 curl" "curl is required."
command -v tar >/dev/null 2>&1 || fail "需要 tar" "tar is required."
if command -v sha256sum >/dev/null 2>&1; then
  sha() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  fail "需要 sha256sum 或 shasum" "Install sha256sum or shasum to verify the download."
fi

if [ -n "$site_base" ]; then
  version=$site_version
  base=$site_base
else
  tag="${JAND_VERSION:-}"
  if [ -z "$tag" ]; then
    # The latest-release endpoint skips prereleases.
    tag="$(curl -fsSL "https://api.github.com/repos/${repo}/releases?per_page=1" |
      sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
    if [ -z "$tag" ]; then
      tag=$fallback_version
      message "无法查询最新版本，使用已发布的 ${tag}。可用 JAND_VERSION 指定版本。" "Version lookup failed. Using ${tag}. Set JAND_VERSION to select a release." >&2
    fi
  fi
  version="${tag#v}"
  base="https://github.com/${repo}/releases/download/${tag}"
fi
name="jand-${version}-${os}-${arch}"
tmp="$(mktemp -d)"
stage=''
cleanup() {
  rm -rf "$tmp"
  if [ -n "$stage" ]; then rm -f "$stage"; fi
}
trap cleanup EXIT
trap 'exit 1' INT TERM
message "下载 jand ${version}（${os}-${arch}）……" "Downloading jand ${version} for ${os}-${arch}..."
curl -fsSL -o "${tmp}/${name}.tar.gz" "${base}/${name}.tar.gz" || fail "下载 ${name}.tar.gz 失败" "Could not download ${name}.tar.gz."
curl -fsSL -o "${tmp}/SHA256SUMS.txt" "${base}/SHA256SUMS.txt" || fail "下载校验清单失败" "Could not download the checksum list."
want="$(awk -v f="${name}.tar.gz" '$2 == f { print $1 }' "${tmp}/SHA256SUMS.txt")"
[ -n "$want" ] || fail "校验清单缺少 ${name}.tar.gz" "The checksum list has no entry for ${name}.tar.gz."
got="$(sha "${tmp}/${name}.tar.gz")"
[ "$want" = "$got" ] || fail "校验不一致（期望 ${want}，实际 ${got}）" "Checksum mismatch (expected ${want}, got ${got})."
message "校验通过（SHA-256 ${got}）" "Verified SHA-256 ${got}."

tar -xzf "${tmp}/${name}.tar.gz" -C "$tmp"
[ -f "${tmp}/${name}/jand" ] || fail "压缩包里没有 jand" "The archive does not contain jand."
mkdir -p "$dir"
stage="$(mktemp "${dir}/.jand-install.XXXXXXXX")"
cp "${tmp}/${name}/jand" "$stage"
chmod 755 "$stage"
mv -f "$stage" "${dir}/jand"
stage=''
actual="$("${dir}/jand" --version)"
message "已安装到 ${dir}/jand（${actual}）" "Installed ${dir}/jand, version ${actual}."

case ":${PATH}:" in
  *":${dir}:"*) cmd=jand ;;
  *)
    cmd="${dir}/jand"
    case "${SHELL:-}" in
      */zsh) rc="${HOME}/.zshrc" ;;
      */bash) rc="${HOME}/.bashrc" ;;
      *) rc="$(message '你的 shell 配置文件' 'your shell profile')" ;;
    esac
    message "将下面这行加进 ${rc}，然后重新打开终端：" "Add this line to ${rc}, then open a new terminal:"
    printf '%s\n' "  export PATH=\"${dir}:\${PATH}\""
    ;;
esac

if [ "${JAND_NO_SETUP:-}" != 1 ] && (: </dev/tty) 2>/dev/null && "${dir}/jand" help 2>/dev/null | grep -q "jand setup"; then
  # With curl | sh the script consumes stdin; read answers from the terminal.
  "${dir}/jand" setup </dev/tty
else
  message "接下来运行：${cmd} setup" "Next, run: ${cmd} setup"
fi

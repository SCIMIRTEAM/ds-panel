#!/usr/bin/env bash
# 离线签发测试 Release；路径、服务管理器和 HTTP 均在本地模拟。
# shellcheck disable=SC2034,SC2317,SC2329
set -euo pipefail
cd "$(dirname "$0")/.."
root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT
export DS_INSTALL_LIB_ONLY=true
openssl genpkey -algorithm Ed25519 -out "$root/key"
public="$(openssl pkey -in "$root/key" -pubout -outform DER | tail -c 32 | openssl base64 -A)"
asset=ds-panel_0.1.1_linux_amd64.tar.gz
cat >"$root/ds-panel" <<'EOF'
#!/bin/sh
test "$1" = version || exit 1
echo ds-panel v0.1.1
EOF
tar -czf "$root/$asset" -C "$root" ds-panel
(cd "$root" && sha256sum "$asset" >checksums.txt)
openssl pkeyutl -sign -rawin -inkey "$root/key" -in "$root/checksums.txt" | openssl base64 -A >"$root/checksums.txt.sig"

exercise() (
  scenario="$1"
  dir="$root/$scenario"
  mkdir -p "$dir/app/bin" "$dir/data/state"
  # shellcheck disable=SC1090
  source <(sed -e "s|/opt/ds-panel|$dir/app|g" -e "s|/etc/ds-panel|$dir|g" \
    -e "s|/etc/systemd/system|$dir|g" -e "s|/dev/tty|$dir/tty|g" \
    -e "s|^readonly RELEASE_PUBLIC_KEY=.*|readonly RELEASE_PUBLIC_KEY='$public'|" scripts/install.sh)
  TOOLCHAIN_DIR=""
  touch "$SYSTEMD_UNIT" "$dir/data/state/bootstrap.guard" "$dir/active"
  printf 'DS_DATA_DIR=%s/data\nDS_KEY_FILE=%s/root.key\nDS_LISTEN=0.0.0.0:9123\n' "$dir" "$dir" >"$ENV_FILE"
  echo secret >"$dir/root.key"
  echo bootstrap >"$dir/data/state/bootstrap.json"
  sed 's/v0.1.1/v0.1.0/' "$root/ds-panel" >"$BIN_PATH"
  chmod +x "$BIN_PATH"
  ln "$BIN_PATH" "$dir/original"
  sha256sum "$ENV_FILE" "$dir/root.key" "$dir/data/state/bootstrap.json" >"$dir/saved"
  case "$scenario" in
    missing) rm "$dir/data/state/bootstrap.guard" ;;
    completed) touch "$dir/data/state/install.lock" ;;
    legacy) touch "$dir/data/install.lock" ;;
    pending) touch "$dir/data/state/install.pending" ;;
    runtime) touch "$dir/data/state/runtime.enc" ;;
    stopped) rm "$dir/active" ;;
    mirror) DS_INSTALL_RELEASES_BASE_URL=https://example.invalid ;;
    unsupported) openssl() { return 1; } ;;
  esac
  detect_os_and_arch() { ARCH=amd64; }
  require_root_or_sudo() { :; }
  run_root() {
    case "$1" in
      chown) return 0 ;;
      systemctl)
        case "$2" in
          is-active) test -f "$dir/active" ;;
          stop)
            echo stop >>"$dir/actions"
            rm -f "$dir/active"
            if [ "$scenario" = race ]; then touch "$dir/data/state/install.pending"; fi ;;
          start)
            echo start >>"$dir/actions"
            if [ "$scenario" = start-failure ] && [ ! "$BIN_PATH" -ef "$dir/original" ]; then return 1; fi
            if [ "$scenario" = interrupt ] && [ ! "$BIN_PATH" -ef "$dir/original" ]; then
              kill -TERM "$BASHPID"
            fi
            touch "$dir/active" ;;
        esac ;;
      *) "$@" ;;
    esac
  }
  run_as_user() { shift; "$@"; }
  is_systemd_running() { return 0; }
  resolve_latest_release_tag() {
    case "$scenario" in
      prerelease) echo v0.1.1-rc1 ;;
      current) echo v0.1.0 ;;
      *) echo v0.1.1 ;;
    esac
  }
  http_download() {
    echo "$1" >>"$dir/downloads"
    if [ "$scenario" = unsigned ] && [[ "$1" = *.sig ]]; then return 1; fi
    cp "$root/${1##*/}" "$2"
    case "$scenario:${1##*/}" in
      signature:checksums.txt|checksum:"$asset") echo corrupt >>"$2" ;;
    esac
  }
  sleep() { :; }
  curl() {
    case "${*: -1}" in
      http://127.0.0.1:9123/healthz) printf 200 ;;
      http://127.0.0.1:9123/readyz)
        if [ "$scenario" = health ] && [ ! "$BIN_PATH" -ef "$dir/original" ]; then
          printf '{"reason":"database_unavailable"}503'
        else
          printf '{"reason":"not_installed"}503'
        fi ;;
      *) return 1 ;;
    esac
  }
  if [ "$scenario" = menu ]; then
    has_tty() { return 0; }
    prompt_read() { echo 3; }
    main
  else
    main upgrade-wizard --yes
  fi
)

for name in success menu stopped current missing completed legacy pending runtime mirror prerelease unsigned unsupported signature checksum race interrupt start-failure health; do
  path="$root/$name"
  result=0
  # 用独立 Bash 保留脚本的 errexit 和 EXIT 回滚语义。
  export root asset public
  export -f exercise
  bash -c 'exercise "$1"' bash "$name" >"$root/$name.log" 2>&1 || result=$?
  binary="$path/app/bin/ds-panel"
  sha256sum --quiet -c "$path/saved"
  test ! -e "$path/app/.wizard-upgrade"
  case "$name" in
    current)
      test "$result" = 0
      test "$binary" -ef "$path/original"
      test ! -e "$path/downloads"
      test ! -e "$path/actions" ;;
    success|menu|stopped)
      if [ "$result" != 0 ]; then cat "$root/$name.log"; exit 1; fi
      cmp "$binary" "$root/ds-panel"
      if [ "$name" = stopped ]; then
        test ! -e "$path/actions"
        test ! -e "$path/active"
      else
        test "$(cat "$path/actions")" = $'stop\nstart'
      fi ;;
    *)
      test "$result" != 0
      test "$binary" -ef "$path/original"
      test -e "$path/active"
      case "$name" in
        health|start-failure|interrupt) test "$(cat "$path/actions")" = $'stop\nstart\nstop\nstart' ;;
        race) test "$(cat "$path/actions")" = $'stop\nstart' ;;
        signature|checksum|unsupported|unsigned) test ! -e "$path/actions"; test -s "$path/downloads" ;;
        *) test ! -e "$path/downloads" ;;
      esac ;;
  esac
  echo "PASS: $name"
done

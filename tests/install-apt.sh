#!/usr/bin/env bash
# 离线运行，所有文件和软件源均在临时目录中，不需要 root。
# 变量和替身函数由动态加载的安装脚本使用。
# shellcheck disable=SC2034,SC2317,SC2329
set -euo pipefail
cd "$(dirname "$0")/.."
root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT
export DS_INSTALL_LIB_ONLY=true

run_case() (
  scenario="$1"
  dir="$root/$scenario"
  mkdir -p "$dir/etc/apt/sources.list.d" "$dir/usr/share/keyrings"
  touch "$dir/usr/share/keyrings/debian-archive-keyring.gpg"
  # shellcheck disable=SC1090
  source <(sed -e "s|/etc/apt/|$dir/etc/apt/|g" -e "s|/usr/share/keyrings/|$dir/usr/share/keyrings/|g" \
    -e "s|/tmp/ds-panel-apt|$dir/ds-panel-apt|g" scripts/install.sh)
  TOOLCHAIN_DIR=""
  OS_ID=debian OS_VERSION_ID=13 OS_VERSION_CODENAME=trixie PKG_MGR=apt
  printf 'deb http://mirror.invalid/debian/ trixie main non-free-firmware\n' >"$dir/etc/apt/sources.list"
  cp "$dir/etc/apt/sources.list" "$dir/original"

  # 从实际参数判断使用了哪个源，避免只验证脚本内部的状态变量。
  fake_apt() {
    local mode=system operation="" arg source="" parts="" lists=""
    for arg in "$@"; do
      case "$arg" in
        update|install|show) operation="$arg" ;;
        Acquire::ForceIPv4=true) mode=ipv4 ;;
        Dir::Etc::sourcelist=*) source="${arg#*=}" ;;
        Dir::Etc::sourceparts=*) parts="${arg#*=}" ;;
        Dir::State::lists=*) lists="${arg#*=}" ;;
        *AllowInsecure*|*allow-unauthenticated*|*Check-Valid-Until*) return 99 ;;
      esac
    done
    if [ -n "$source" ]; then
      [[ "$source" == "$dir"/ds-panel-apt.*/sources.list ]] || return 99
      [ "$parts" = "${source%/*}/sources.list.d" ] && [ -d "$parts" ] || return 99
      [ "$lists" = "${source%/*}/lists" ] && [ -d "$lists" ] || return 99
      [ "$(stat -c %a "$source")" = 644 ] || return 99
      [ "$(wc -l <"$source")" -eq 3 ] || return 99
      mode=https
      if grep -q ' http://' "$source"; then mode=http; fi
      local prefix="deb [signed-by=$dir/usr/share/keyrings/debian-archive-keyring.gpg] $mode://deb.debian.org"
      grep -Fxq "$prefix/debian trixie main" "$source" || return 99
      grep -Fxq "$prefix/debian trixie-updates main" "$source" || return 99
      grep -Fxq "$prefix/debian-security trixie-security main" "$source" || return 99
      if [ -f "$dir/etc/apt/sources.list.d/pgdg.list" ]; then
        cmp "$dir/etc/apt/sources.list.d/pgdg.list" "$parts/pgdg.list" || return 99
      fi
    fi
    echo "$operation-$mode" >>"$dir/calls"
    case "$scenario/$operation/$mode" in
      ipv4/install/system|download/install/system|download/install/ipv4|exhaust/install/*)
        echo 'E: Failed to fetch http://mirror.invalid/debian/pool/pkg.deb Cannot initiate the connection (101: Network is unreachable)' >&2
        return 100 ;;
      stale/update/system|stale/update/ipv4)
        echo 'W: Failed to fetch http://mirror.invalid/debian/dists/trixie/InRelease' >&2
        echo 'W: Some index files failed to download. They have been ignored, or old ones used instead.' >&2
        return 0 ;;
      http/update/system|http/update/ipv4)
        echo 'E: The repository does not have a Release file.' >&2
        return 100 ;;
      http/update/https|offline/update/*|ubuntu/update/*|archive/update/*)
        echo 'E: Failed to fetch InRelease Connection timed out' >&2
        return 100 ;;
      signature/update/*)
        echo 'E: Failed to fetch InRelease The following signatures were invalid: NO_PUBKEY' >&2
        return 100 ;;
      dpkg/install/*)
        echo 'E: Sub-process /usr/bin/dpkg returned an error code (1)' >&2
        return 100 ;;
      hash/install/*)
        echo 'E: Failed to fetch pkg.deb Hash Sum mismatch' >&2
        return 100 ;;
    esac
    if [ "$operation" = show ]; then [ "${!#}" = postgresql-17 ] || return 100; fi
    if [ "$operation" = install ]; then touch "$dir/installed"; fi
  }
  apt-cache() { fake_apt "$@"; }
  run_root() {
    case "$1" in
      env) fake_apt "$@" ;;
      tee)
        [ "$#" -eq 2 ] && [ "$2" = "$APT_TMP_DIR/sources.list" ] && [[ "$2" == "$dir"/ds-panel-apt.* ]] || return 99
        "$@" ;;
      mktemp|chmod|mkdir|ln|rm)
        [[ "${!#}" == "$dir"/ds-panel-apt.* ]] || return 99
        "$@" ;;
      *) echo "意外的提权命令 $1" >&2; return 99 ;;
    esac
  }
  find_installed_pg_ge15() { LOCAL_PG_VER=17; [ -e "$dir/installed" ]; }
  switch_debian_apt_to_archive() { echo archive >>"$dir/calls"; DEBIAN_ARCHIVE_SWITCHED=true; }

  case "$scenario" in
    healthy|ipv4|download|stale|http)
      install_local_postgresql
      [ -f "$dir/installed" ]
      if [ "$scenario" = stale ]; then
        # 新增 PGDG 后重新更新，后续选包和安装仍需使用临时源。
        echo 'deb [signed-by=/etc/apt/keyrings/postgresql.gpg] https://apt.postgresql.org/pub/repos/apt trixie-pgdg main' >"$dir/etc/apt/sources.list.d/pgdg.list"
        APT_UPDATED=false
        apt_update_once
        [ "$(apt_pick_pg_pkg_ge15)" = postgresql-17 ]
        apt_install --no-install-recommends git
      fi ;;
    *)
      case "$scenario" in
        ubuntu) OS_ID=ubuntu OS_VERSION_ID=24.04 OS_VERSION_CODENAME=noble ;;
        archive) OS_VERSION_ID=11 OS_VERSION_CODENAME=bullseye ;;
      esac
      rc=0
      apt_install postgresql-17 2>"$dir/error" || rc=$?
      case "$scenario" in
        dpkg|hash|exhaust) [ "$rc" = 100 ] ;;
        *) [ "$rc" != 0 ] ;;
      esac
      grep -q '^E:' "$dir/error"
      [ ! -e "$dir/installed" ] ;;
  esac
  cmp "$dir/original" "$dir/etc/apt/sources.list"
  [ "$(paste -sd ' ' "$dir/calls")" = "$2" ] || { cat "$dir/calls" >&2; exit 1; }
)

check() {
  run_case "$@"
  if compgen -G "$root/$1/ds-panel-apt.*" >/dev/null; then
    echo "临时 APT 目录未清理" >&2
    exit 1
  fi
  echo "PASS $1"
}

check healthy 'update-system show-system install-system'
check ipv4 'update-system show-system install-system update-ipv4 install-ipv4'
check download 'update-system show-system install-system update-ipv4 install-ipv4 update-https install-https'
check stale 'update-system update-ipv4 update-https show-https install-https update-https show-https install-https'
check http 'update-system update-ipv4 update-https update-http show-http install-http'
check offline 'update-system update-ipv4 update-https update-http'
check exhaust 'update-system install-system update-ipv4 install-ipv4 update-https install-https update-http install-http'
check signature 'update-system'
check dpkg 'update-system install-system'
check hash 'update-system install-system'
check ubuntu 'update-system'
check archive 'archive update-system'

# 旧脚本在写入 install.meta 之前就可能留下程序和系统账号。只记录卸载指令，
# 不调用系统服务，也不对宿主机执行删除操作。
(
  # shellcheck source=/dev/null
  source scripts/install.sh
  TOOLCHAIN_DIR=""
  require_root_or_sudo() { :; }
  is_systemd_running() { return 1; }
  is_openrc_running() { return 1; }
  stop_running_ds_panel_processes() { :; }
  id() { [ "$*" = "-u ds-panel" ]; }
  getent() { [ "$*" = "group ds-panel" ]; }
  drop_local_provisioned_db() { exit 1; }
  run_root() {
    case "$1" in
      test) return 1 ;;
      rm|userdel|groupdel|deluser|delgroup|rc-update) echo "$*" >>"$root/cleanup" ;;
      *) exit 1 ;;
    esac
  }
  parse_args uninstall --yes
  do_uninstall
  grep -Fxq "rm -rf $INSTALL_DIR" "$root/cleanup"
  if grep -Eq "$DATA_DIR|$CONFIG_DIR|userdel|deluser" "$root/cleanup"; then exit 1; fi
  parse_args uninstall --yes --purge
  do_uninstall
  grep -Fq "$DATA_DIR" "$root/cleanup"
  grep -Fq "$CONFIG_DIR" "$root/cleanup"
  grep -Eq '^(userdel|deluser) ds-panel$' "$root/cleanup"
  grep -Eq '^(groupdel|delgroup) ds-panel$' "$root/cleanup"
  echo "PASS uninstall"
)

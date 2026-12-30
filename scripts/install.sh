#!/usr/bin/env bash
# DS-Panel Linux 一键引导安装脚本。
#
# 支持：
#   - 交互引导安装与非交互参数/环境变量安装（DS_INSTALL_*）
#   - 原生安装（systemd / OpenRC / --no-systemd）与 Docker Compose 安装
#   - 本机自动安装 PostgreSQL 15+（含 PGDG 源与无 systemd 容器启动回退）或外部 PostgreSQL
#   - Release 二进制下载、官方清单验签与 SHA256 校验，无可用 Release 时可自动回退源码构建
#   - 幂等检测、修复（repair）与卸载（uninstall / --keep-data / --purge）
#
# 兼容 bash 3.2+ / 4+（不使用关联数组等 bash 4 专有特性）。
# 安全原则：绝不打印、记录或重定向任何口令、私钥或一次性安装码。
set -euo pipefail

# 普通用户的 PATH 常缺少 sbin 目录（groupadd/useradd/runuser/ss/ip/setcap/semanage 等位于其中），在此补齐
for _ds_sbin_dir in /usr/local/sbin /usr/sbin /sbin; do
  case ":${PATH:-}:" in
    *":${_ds_sbin_dir}:"*) ;;
    *) PATH="${PATH:+$PATH:}${_ds_sbin_dir}" ;;
  esac
done
export PATH
unset _ds_sbin_dir

# ---------------------------------------------------------------- 常量与默认路径

readonly DEFAULT_REPO="SCIMIRTEAM/ds-panel"
readonly RELEASE_PUBLIC_KEY="RG9H+UCyJD2IPcw2pQbwG6mOY0UJFxdPJt9gwNbVSC4="
readonly INSTALL_DIR="/opt/ds-panel"
readonly BIN_DIR="/opt/ds-panel/bin"
readonly BIN_PATH="/opt/ds-panel/bin/ds-panel"
readonly LEGACY_BIN_PATH="/opt/ds-panel/ds-panel"
readonly RUN_SCRIPT="/opt/ds-panel/run.sh"
readonly CONFIG_DIR="/etc/ds-panel"
readonly ENV_FILE="/etc/ds-panel/ds-panel.env"
readonly META_FILE="/etc/ds-panel/install.meta"
readonly KEY_DIR="/etc/ds-panel/keys"
readonly KEY_FILE="/etc/ds-panel/keys/root.key"
readonly BACKUP_KEY_FILE="/etc/ds-panel/keys/backup.key"
readonly UPGRADE_BACKUP_DIR="/var/lib/ds-panel-backups"
readonly DB_MIG_PASS_FILE="/etc/ds-panel/db-migration.pass"
readonly DB_RUN_PASS_FILE="/etc/ds-panel/db-runtime.pass"
readonly DATA_DIR="/var/lib/ds-panel"
readonly LOG_DIR="/var/log/ds-panel"
readonly SERVICE_USER="ds-panel"
readonly SERVICE_GROUP="ds-panel"
readonly SYSTEMD_UNIT="/etc/systemd/system/ds-panel.service"
readonly OPENRC_SCRIPT="/etc/init.d/ds-panel"
readonly DOCKER_PROJECT_NAME="ds-panel"
readonly DOCKER_IMAGE="ds-panel:local"
readonly CODE_TTL_MINUTES="15"

# ---------------------------------------------------------------- 运行时配置变量

SUBCOMMAND="install"
ASSUME_YES="${DS_INSTALL_YES:-false}"
REPO="${DS_INSTALL_REPO:-$DEFAULT_REPO}"

METHOD="${DS_INSTALL_METHOD:-}"
DB_MODE="${DS_INSTALL_DB:-}"
DB_URL="${DS_INSTALL_DB_URL:-}"
DB_HOST="${DS_INSTALL_DB_HOST:-}"
DB_PORT="${DS_INSTALL_DB_PORT:-}"
DB_NAME="${DS_INSTALL_DB_NAME:-}"
DB_SCHEMA="${DS_INSTALL_DB_SCHEMA:-}"
DB_ADMIN_USER="${DS_INSTALL_DB_ADMIN_USER:-}"
DB_ADMIN_PASSWORD="${DS_INSTALL_DB_ADMIN_PASSWORD:-}"

APP_PORT="${DS_INSTALL_PORT:-}"
LISTEN_ADDR="${DS_INSTALL_LISTEN_ADDR:-}"
DOMAIN="${DS_INSTALL_DOMAIN:-}"
TLS_MODE="${DS_INSTALL_TLS:-${DS_TLS_MODE:-}}"
ACME_EMAIL="${DS_INSTALL_ACME_EMAIL:-${DS_ACME_EMAIL:-}}"
HTTP_LISTEN="${DS_INSTALL_HTTP_LISTEN:-${DS_HTTP_LISTEN:-}}"
HTTPS_LISTEN="${DS_INSTALL_HTTPS_LISTEN:-${DS_HTTPS_LISTEN:-}}"
TRUSTED_PROXY="${DS_INSTALL_TRUSTED_PROXY:-${DS_TRUSTED_PROXY:-}}"

PG_PORT="${DS_INSTALL_PG_PORT:-}"
DEPLOY_DIR="${DS_INSTALL_DEPLOY_DIR:-}"
WORK_DIR="${DS_INSTALL_WORK_DIR:-}"
SKIP_BUILD="${DS_INSTALL_SKIP_BUILD:-false}"

VERSION="${DS_INSTALL_VERSION:-latest}"
FROM_SOURCE="${DS_INSTALL_FROM_SOURCE:-false}"
NO_SOURCE_FALLBACK="${DS_INSTALL_NO_SOURCE_FALLBACK:-false}"
CLEANUP_TOOLCHAIN="${DS_INSTALL_CLEANUP_TOOLCHAIN:-auto}"
TOOLCHAIN_DIR="${DS_INSTALL_TOOLCHAIN_DIR:-/opt/ds-panel/toolchain}"
FORCE_FRONTEND_BUILD="${DS_INSTALL_REBUILD_FRONTEND:-false}"
SOURCE_DIR="${DS_INSTALL_SOURCE_DIR:-}"
NO_SYSTEMD="${DS_INSTALL_NO_SYSTEMD:-false}"
START_SERVICE="${DS_INSTALL_START:-auto}"
OPEN_FIREWALL="${DS_INSTALL_OPEN_FIREWALL:-auto}"
PURGE_MODE="${DS_INSTALL_PURGE:-unset}"

# 标记哪些关键选项已由命令行或环境变量显式指定（交互模式下跳过重复询问）
METHOD_EXPLICIT="false"
DB_MODE_EXPLICIT="false"
PORT_EXPLICIT="false"
LISTEN_EXPLICIT="false"
DOMAIN_EXPLICIT="false"
TLS_EXPLICIT="false"
FIREWALL_EXPLICIT="false"
VERSION_EXPLICIT="false"
SOURCE_FALLBACK_CONFIRMED="false"
FETCHED_SRC_DIR=""
GO_BIN=""
NODE_BIN_DIR=""
RELEASE_CHECK_TAG=""

# 检测到的系统与运行状态
OS_ID=""
OS_ID_LIKE=""
OS_VERSION_ID=""
OS_VERSION_CODENAME=""
OS_PRETTY_NAME=""
PKG_MGR=""
ARCH=""
RPM_ARCH=""
TMP_DIR=""
APT_TMP_DIR=""

# 数据库解析结果
DB_IP=""
DB_TLS_HOST=""
DB_EFFECTIVE_MODE="" # bundled | external
DB_MIGRATION_USER="ds_migration"
DB_RUNTIME_USER="ds_runtime"
LOCAL_PG_BIN=""
LOCAL_PG_DATA=""
LOCAL_PG_VER=""
LOCAL_PG_SERVICE=""
LOCAL_PG_PORT="5432"
LOCAL_PG_CLUSTER=""
LOCAL_DB_PROVISIONED="false"
INIT_EXECUTED="false"
SERVICE_MANAGER="none"

# ---------------------------------------------------------------- 颜色与日志工具

C_RESET=""
C_BOLD=""
C_RED=""
C_GREEN=""
C_YELLOW=""
C_CYAN=""

init_colors() {
  if [ -z "${NO_COLOR:-}" ] && [ -t 1 ] && [ -n "${TERM:-}" ] && [ "${TERM:-}" != "dumb" ]; then
    C_RESET=$'\033[0m'
    C_BOLD=$'\033[1m'
    C_RED=$'\033[31m'
    C_GREEN=$'\033[32m'
    C_YELLOW=$'\033[33m'
    C_CYAN=$'\033[36m'
  fi
}

log()  { printf '%s[ds-panel]%s %s\n' "$C_CYAN" "$C_RESET" "$*"; }
ok()   { printf '%s[  完成  ]%s %s\n' "$C_GREEN" "$C_RESET" "$*"; }
warn() { printf '%s[  警告  ]%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2; }
step() { printf '\n%s==> %s%s\n' "$C_BOLD$C_CYAN" "$*" "$C_RESET"; }

die() {
  printf '%s[  错误  ]%s %s\n' "$C_RED" "$C_RESET" "$1" >&2
  shift || true
  local line
  for line in "$@"; do
    printf '          %s\n' "$line" >&2
  done
  exit 1
}

# ---------------------------------------------------------------- 清理与临时目录

ensure_tmp_dir() {
  if [ -z "$TMP_DIR" ]; then
    TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ds-panel-install.XXXXXX")"
    chmod 0700 "$TMP_DIR"
  elif [ ! -d "$TMP_DIR" ]; then
    mkdir -p "$TMP_DIR"
  fi
}

cleanup() {
  if [ -n "${APT_TMP_DIR:-}" ]; then
    run_root rm -rf "$APT_TMP_DIR" || warn "清理临时 APT 目录失败：$APT_TMP_DIR"
  fi
  if [ -n "${TMP_DIR:-}" ] && [ -d "${TMP_DIR:-}" ]; then
    # Go 模块缓存含只读目录/文件，先恢复属主写权限再删除，确保退出清理可靠
    chmod -R u+rwX "$TMP_DIR" 2>/dev/null || true
    rm -rf "$TMP_DIR" 2>/dev/null || true
  fi
  if [ -n "${TOOLCHAIN_DIR:-}" ] && [ -d "$TOOLCHAIN_DIR" ]; then
    if [ "$(id -u)" -eq 0 ]; then
      rm -rf "$TOOLCHAIN_DIR"/.tmp-* 2>/dev/null || true
    elif command -v sudo >/dev/null 2>&1; then
      sudo -n rm -rf "$TOOLCHAIN_DIR"/.tmp-* 2>/dev/null || true
    fi
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# ---------------------------------------------------------------- 基础通用函数

to_lower() {
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

is_true() {
  local v
  v="$(to_lower "${1:-}")"
  [ "$v" = "true" ] || [ "$v" = "1" ] || [ "$v" = "yes" ] || [ "$v" = "y" ]
}

has_tty() {
  [ -e /dev/tty ] && [ -r /dev/tty ] && ( : </dev/tty ) 2>/dev/null
}

shell_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

run_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

run_as_user() {
  local target_user="$1"
  shift
  if [ "$(id -un)" = "$target_user" ]; then
    "$@"
    return $?
  fi
  local runuser_bin=""
  if command -v runuser >/dev/null 2>&1; then
    runuser_bin="$(command -v runuser)"
  elif [ -x /usr/sbin/runuser ]; then
    runuser_bin="/usr/sbin/runuser"
  elif [ -x /sbin/runuser ]; then
    runuser_bin="/sbin/runuser"
  fi

  if [ -n "$runuser_bin" ]; then
    run_root "$runuser_bin" -u "$target_user" -- "$@"
  elif command -v su-exec >/dev/null 2>&1; then
    run_root su-exec "$target_user" "$@"
  elif command -v sudo >/dev/null 2>&1; then
    run_root sudo -u "$target_user" -- "$@"
  else
    local cmd="" arg
    for arg in "$@"; do
      cmd="${cmd:+$cmd }$(shell_quote "$arg")"
    done
    run_root su -s /bin/sh "$target_user" -c "$cmd"
  fi
}

require_root_or_sudo() {
  if [ "$(id -u)" -eq 0 ]; then
    return 0
  fi
  if ! command -v sudo >/dev/null 2>&1; then
    die "此操作需要 root 权限，且当前系统未安装 sudo。" \
      "请切换为 root 用户后重新运行本脚本。"
  fi
  if has_tty && ! is_true "$ASSUME_YES"; then
    log "检测到非 root 用户，正在验证 sudo 权限……"
    sudo -v || die "sudo 权限验证失败。"
  else
    sudo -n true 2>/dev/null || die "当前非 root 用户且无法免密使用 sudo。" \
      "请使用 root 运行，或通过 sudo bash 运行本脚本。"
  fi
}

valid_port() {
  case "${1:-}" in
    '' | *[!0-9]*) return 1 ;;
  esac
  [ "$1" -ge 1 ] && [ "$1" -le 65535 ]
}

valid_pg_ident() {
  # PostgreSQL 标识符规则（与 internal/install/target.go 一致）
  printf '%s' "${1:-}" | grep -Eq '^[a-z_][a-z0-9_]{0,62}$'
}

no_ctrl_or_space() {
  case "${1:-}" in
    *[[:space:]]*) return 1 ;;
  esac
  return 0
}

is_ipv4() {
  local ip="${1:-}"
  printf '%s' "$ip" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$' || return 1
  local o1 o2 o3 o4 IFS='.'
  # shellcheck disable=SC2086
  set -- $ip
  o1="$1"; o2="$2"; o3="$3"; o4="$4"
  [ "$o1" -le 255 ] && [ "$o2" -le 255 ] && [ "$o3" -le 255 ] && [ "$o4" -le 255 ]
}

is_ipv6() {
  local ip="${1:-}"
  ip="${ip#[}"
  ip="${ip%]}"
  case "$ip" in
    *:*)
      printf '%s' "$ip" | grep -Eq '^[0-9a-fA-F:]+$'
      ;;
    *) return 1 ;;
  esac
}

is_loopback_addr() {
  local h="${1:-}"
  h="${h#[}"
  h="${h%]}"
  case "$h" in
    127.* | ::1 | localhost) return 0 ;;
    *) return 1 ;;
  esac
}

format_host_port() {
  local host="$1" port="$2"
  host="${host#[}"
  host="${host%]}"
  if is_ipv6 "$host"; then
    printf '[%s]:%s' "$host" "$port"
  else
    printf '%s:%s' "$host" "$port"
  fi
}

extract_port_from_listen() {
  local addr="$1"
  printf '%s' "${addr##*:}"
}

port_in_use() {
  local port="$1"
  if command -v ss >/dev/null 2>&1; then
    if ss -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "(^|:)${port}$"; then
      return 0
    fi
    return 1
  fi
  if command -v netstat >/dev/null 2>&1; then
    if netstat -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "(^|:)${port}$"; then
      return 0
    fi
    return 1
  fi
  if (exec 3<>"/dev/tcp/127.0.0.1/${port}") 2>/dev/null; then
    exec 3>&- 2>/dev/null || true
    return 0
  fi
  return 1
}

tcp_probe() {
  local host="$1" port="$2"
  host="${host#[}"
  host="${host%]}"
  if command -v timeout >/dev/null 2>&1; then
    timeout 5 bash -c "exec 3<>\"/dev/tcp/${host}/${port}\"" >/dev/null 2>&1 && return 0
  else
    (exec 3<>"/dev/tcp/${host}/${port}") >/dev/null 2>&1 && return 0
  fi
  if command -v nc >/dev/null 2>&1; then
    nc -z -w 5 "$host" "$port" >/dev/null 2>&1 && return 0
  fi
  return 1
}

http_download() {
  local url="$1" dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --connect-timeout 15 --max-time 300 -o "$dest" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --timeout=30 -O "$dest" "$url"
  else
    die "未找到 curl 或 wget，无法下载文件。"
  fi
}

http_url_exists() {
  local url="$1"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSLI --connect-timeout 10 --max-time 20 "$url" >/dev/null 2>&1
  elif command -v wget >/dev/null 2>&1; then
    wget -q --spider --timeout=15 "$url" >/dev/null 2>&1
  else
    return 1
  fi
}

http_status_code() {
  local url="$1"
  if command -v curl >/dev/null 2>&1; then
    curl -s -o /dev/null -w '%{http_code}' --connect-timeout 2 --max-time 4 "$url" 2>/dev/null || printf '000'
  elif command -v wget >/dev/null 2>&1; then
    local out code
    out="$(wget -qS -O /dev/null --timeout=4 "$url" 2>&1 || true)"
    code="$(printf '%s\n' "$out" | awk '/^  HTTP\//{c=$2} END{print c}')"
    printf '%s' "${code:-000}"
  else
    printf '000'
  fi
}

sha256_file() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$path" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$path" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$path" | awk '{print $NF}'
  else
    die "未找到 sha256sum、shasum 或 openssl，无法校验文件哈希。"
  fi
}

gen_hex_secret() {
  local secret=""
  if command -v openssl >/dev/null 2>&1; then
    secret="$(openssl rand -hex 32)"
  else
    secret="$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')"
  fi
  [ "${#secret}" -eq 64 ] || die "生成随机密钥失败。"
  printf '%s' "$secret"
}

read_env_value() {
  # 只做纯文本读取，不执行目标文件；无直接读权限时通过 run_root 读取。
  local file="$1" key="$2" line=""
  if [ -r "$file" ]; then
    line="$(grep -E "^[[:space:]]*${key}=" "$file" 2>/dev/null | tr -d '\r' | tail -n 1 || true)"
  elif [ "$(id -u)" -ne 0 ] && command -v sudo >/dev/null 2>&1 && run_root test -f "$file" 2>/dev/null; then
    line="$(run_root grep -E "^[[:space:]]*${key}=" "$file" 2>/dev/null | tr -d '\r' | tail -n 1 || true)"
  fi
  [ -n "$line" ] || return 0
  printf '%s' "${line#*=}"
}

detect_local_ip() {
  local ip=""
  if command -v ip >/dev/null 2>&1; then
    ip="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src"){print $(i+1); exit}}' || true)"
  fi
  if [ -z "$ip" ] && command -v hostname >/dev/null 2>&1; then
    ip="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
  fi
  if [ -n "$ip" ] && is_ipv4 "$ip"; then
    printf '%s' "$ip"
  else
    printf '%s' '<服务器IP>'
  fi
}

is_systemd_running() {
  [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1
}

is_openrc_running() {
  [ -d /run/openrc ] && command -v rc-service >/dev/null 2>&1
}

detect_firewall() {
  if command -v firewall-cmd >/dev/null 2>&1 && run_root firewall-cmd --state >/dev/null 2>&1; then
    printf 'firewalld'
  elif command -v ufw >/dev/null 2>&1 && run_root ufw status 2>/dev/null | grep -qi 'Status: active'; then
    printf 'ufw'
  else
    printf 'none'
  fi
}

version_ge() {
  # 比较 semver/Go 版本号：$1 >= $2 返回 0
  local v1="$1" v2="$2"
  local a1 a2 a3 b1 b2 b3
  IFS='.' read -r a1 a2 a3 <<EOF
${v1}
EOF
  IFS='.' read -r b1 b2 b3 <<EOF
${v2}
EOF
  a1="${a1:-0}"; a2="${a2:-0}"; a3="${a3:-0}"
  b1="${b1:-0}"; b2="${b2:-0}"; b3="${b3:-0}"
  a1="${a1%%[!0-9]*}"; a2="${a2%%[!0-9]*}"; a3="${a3%%[!0-9]*}"
  b1="${b1%%[!0-9]*}"; b2="${b2%%[!0-9]*}"; b3="${b3%%[!0-9]*}"
  a1="${a1:-0}"; a2="${a2:-0}"; a3="${a3:-0}"
  b1="${b1:-0}"; b2="${b2:-0}"; b3="${b3:-0}"
  if [ "$a1" -ne "$b1" ]; then [ "$a1" -gt "$b1" ]; return $?; fi
  if [ "$a2" -ne "$b2" ]; then [ "$a2" -gt "$b2" ]; return $?; fi
  [ "$a3" -ge "$b3" ]
}

# ---------------------------------------------------------------- 帮助与参数解析

usage() {
  cat <<'EOF'
用法：
  install.sh [install|upgrade-wizard|repair|uninstall] [选项]

一键命令（在线）：
  bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)
  bash <(wget -qO- https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)
  注：本脚本需通过 bash 运行；Alpine 最小系统请先执行 apk add --no-cache bash。

子命令：
  install                  安装 DS-Panel（默认）
  upgrade-wizard --yes     未完成向导的原生安装升级到最新正式 Release（非交互）
  repair                   修复已有安装（重写服务文件、修正权限并重启，不覆盖数据）
  uninstall                卸载 DS-Panel（默认保留数据，传 --purge 删除全部含本机建库）

常用选项：
  -y, --yes                非交互模式，按默认值或传入参数执行
  --method native|docker   安装方式：native（原生 systemd/OpenRC，推荐）或 docker
  --db local|external      数据库方式：local（自动安装本机 PostgreSQL 15+）或 external
  --db-url URL             外部数据库 URL（postgres://[user:pass@]host[:port]/dbname）
  --db-host HOST           外部数据库 IP 或域名
  --db-port PORT           外部数据库端口（默认 5432）
  --db-name NAME           数据库名（默认 ds_panel）
  --db-schema NAME         Schema 名称（默认 ds_panel）
  --db-admin-user USER     外部库管理员账号（提供时由脚本代建库与角色，走随包模式）
  --db-admin-password PWD  外部库管理员口令（建议改用环境变量 DS_INSTALL_DB_ADMIN_PASSWORD）
  --port, --app-port PORT  应用监听端口（默认 8080）
  --listen-addr ADDR       监听地址：0.0.0.0（默认）或 127.0.0.1
  --domain DOMAIN          站点域名（可选）
  --tls, --tls-mode MODE   TLS 模式：off（默认）或 auto（自动 HTTPS，占用 80/443）
  --acme-email EMAIL       ACME 联系邮箱（自动 HTTPS 模式建议填写）
  --http-listen ADDR       自动 HTTPS 的 HTTP 监听地址（默认 :80）
  --https-listen ADDR      自动 HTTPS 的 HTTPS 监听地址（默认 :443）
  --trusted-proxy CIDR     反向代理可信 IP/CIDR（--tls off 且配置域名时默认 127.0.0.1）
  --version VER            安装版本/标签（默认 latest；指定后不回退其他版本或源码）
  --from-source            使用 Go 从源码构建（跳过 GitHub Release 下载）
  --no-source-fallback     Release 不存在或下载/校验失败时不回退源码构建（默认自动回退）
  --source-fallback        允许 Release 不可用时自动回退源码构建（默认开启）
  --source-dir DIR         指定本地源码目录（配合 --from-source 或源码回退）
  --rebuild-frontend       强制重新构建前端（默认仅在缺少 web/dist 时自动构建）
  --cleanup-toolchain      源码构建完成后清理工具链目录（交互模式默认询问，非交互默认保留）
  --keep-toolchain         源码构建完成后保留工具链目录（默认：/opt/ds-panel/toolchain）
  --no-systemd             不创建 systemd/OpenRC 服务，仅生成配置与 /opt/ds-panel/run.sh
  --start / --no-start     安装后启动 / 不启动服务
  --open-firewall          自动放行检测到的 firewalld / ufw 端口
  --no-firewall            不修改防火墙规则
  --keep-data              卸载时保留数据目录、配置与数据库（--yes 默认）
  --purge                  卸载时删除全部数据、配置与脚本创建的本机数据库/角色（不卸载 PostgreSQL）
  -h, --help               显示本帮助并退出

Docker 模式兼容选项：
  --pg-port PORT           Compose 主机数据库端口（默认 55432）
  --deploy-dir DIR         指定已存在的 deploy/ 目录
  --work-dir DIR           下载源码的工作目录
  --skip-build             复用已存在的 ds-panel:local 镜像

环境变量：
  以上参数均支持 DS_INSTALL_ 前缀环境变量，例如：
  DS_INSTALL_YES, DS_INSTALL_METHOD, DS_INSTALL_DB, DS_INSTALL_DB_URL,
  DS_INSTALL_DB_HOST, DS_INSTALL_DB_PORT, DS_INSTALL_DB_NAME, DS_INSTALL_DB_SCHEMA,
  DS_INSTALL_DB_ADMIN_USER, DS_INSTALL_DB_ADMIN_PASSWORD, DS_INSTALL_PORT,
  DS_INSTALL_LISTEN_ADDR, DS_INSTALL_DOMAIN, DS_INSTALL_TLS, DS_INSTALL_ACME_EMAIL,
  DS_INSTALL_VERSION, DS_INSTALL_FROM_SOURCE, DS_INSTALL_NO_SOURCE_FALLBACK,
  DS_INSTALL_CLEANUP_TOOLCHAIN, DS_INSTALL_TOOLCHAIN_DIR, DS_INSTALL_REBUILD_FRONTEND,
  DS_INSTALL_SOURCE_DIR,
  DS_INSTALL_NO_SYSTEMD, DS_INSTALL_START, DS_INSTALL_OPEN_FIREWALL, DS_INSTALL_PURGE
EOF
}

parse_db_url() {
  local raw="$1"
  local rest scheme authority path_part userinfo hostport
  case "$raw" in
    postgres://*)  scheme="postgres"; rest="${raw#postgres://}" ;;
    postgresql://*) scheme="postgresql"; rest="${raw#postgresql://}" ;;
    *) die "--db-url 必须以 postgres:// 或 postgresql:// 开头。" ;;
  esac
  [ -n "$scheme" ] || die "无效的 --db-url。"

  # 去掉查询参数与片段
  rest="${rest%%\?*}"
  rest="${rest%%#*}"

  # 拆分 authority 与 /dbname
  case "$rest" in
    */*)
      authority="${rest%%/*}"
      path_part="${rest#*/}"
      path_part="${path_part%%/*}"
      ;;
    *)
      authority="$rest"
      path_part=""
      ;;
  esac

  # 拆分可选 user[:pass]@
  case "$authority" in
    *@*)
      userinfo="${authority%@*}"
      hostport="${authority##*@}"
      if [ -z "$DB_ADMIN_USER" ]; then
        case "$userinfo" in
          *:*)
            DB_ADMIN_USER="${userinfo%%:*}"
            if [ -z "$DB_ADMIN_PASSWORD" ]; then
              DB_ADMIN_PASSWORD="${userinfo#*:}"
            fi
            ;;
          *)
            DB_ADMIN_USER="$userinfo"
            ;;
        esac
      fi
      ;;
    *)
      hostport="$authority"
      ;;
  esac

  # 拆分 host[:port]，支持 [ipv6]:port
  local parsed_host="" parsed_port=""
  case "$hostport" in
    \[*\]*:*)
      parsed_host="${hostport#\[}"
      parsed_host="${parsed_host%%\]*}"
      parsed_port="${hostport##*\]:}"
      ;;
    \[*\])
      parsed_host="${hostport#\[}"
      parsed_host="${parsed_host%\]}"
      ;;
    *:*)
      parsed_host="${hostport%%:*}"
      parsed_port="${hostport##*:}"
      ;;
    *)
      parsed_host="$hostport"
      ;;
  esac

  [ -n "$parsed_host" ] || die "无法从 --db-url 解析数据库主机地址。"
  if [ -z "$DB_HOST" ]; then DB_HOST="$parsed_host"; fi
  if [ -z "$DB_PORT" ] && [ -n "$parsed_port" ]; then DB_PORT="$parsed_port"; fi
  if [ -z "$DB_NAME" ] && [ -n "$path_part" ]; then DB_NAME="$path_part"; fi
  if [ -z "$DB_MODE" ]; then
    DB_MODE="external"
    DB_MODE_EXPLICIT="true"
  fi
}

parse_args() {
  # 检查环境变量是否已显式设置
  [ -n "$METHOD" ] && METHOD_EXPLICIT="true"
  [ -n "$DB_MODE" ] && DB_MODE_EXPLICIT="true"
  [ -n "$APP_PORT" ] && PORT_EXPLICIT="true"
  [ -n "$LISTEN_ADDR" ] && LISTEN_EXPLICIT="true"
  [ -n "$DOMAIN" ] && DOMAIN_EXPLICIT="true"
  [ -n "$TLS_MODE" ] && TLS_EXPLICIT="true"
  [ "$OPEN_FIREWALL" != "auto" ] && FIREWALL_EXPLICIT="true"
  if [ -n "${DS_INSTALL_VERSION:-}" ]; then VERSION_EXPLICIT="true"; fi

  # 首个非选项参数作为子命令
  if [ "$#" -gt 0 ]; then
    case "$1" in
      install | upgrade-wizard | repair | uninstall)
        SUBCOMMAND="$1"
        shift
        ;;
      help)
        usage
        exit 0
        ;;
    esac
  fi

  local opt val
  while [ "$#" -gt 0 ]; do
    opt="$1"
    val=""
    case "$opt" in
      --*=*)
        val="${opt#*=}"
        opt="${opt%%=*}"
        if [ "$#" -gt 1 ]; then
          shift
          set -- "$opt" "$val" "$@"
        else
          set -- "$opt" "$val"
        fi
        ;;
    esac

    case "$1" in
      -y | --yes)
        ASSUME_YES="true"
        shift
        ;;
      --method)
        [ "$#" -ge 2 ] || die "--method 需要值：native 或 docker"
        METHOD="$(to_lower "$2")"
        METHOD_EXPLICIT="true"
        shift 2
        ;;
      --db)
        [ "$#" -ge 2 ] || die "--db 需要值：local 或 external"
        DB_MODE="$(to_lower "$2")"
        DB_MODE_EXPLICIT="true"
        shift 2
        ;;
      --db-url)
        [ "$#" -ge 2 ] || die "--db-url 需要一个数据库连接 URL"
        DB_URL="$2"
        DB_MODE_EXPLICIT="true"
        shift 2
        ;;
      --db-host)
        [ "$#" -ge 2 ] || die "--db-host 需要一个 IP 或域名"
        DB_HOST="$2"
        shift 2
        ;;
      --db-port)
        [ "$#" -ge 2 ] || die "--db-port 需要一个端口号"
        DB_PORT="$2"
        shift 2
        ;;
      --db-name)
        [ "$#" -ge 2 ] || die "--db-name 需要一个数据库名"
        DB_NAME="$2"
        shift 2
        ;;
      --db-schema)
        [ "$#" -ge 2 ] || die "--db-schema 需要一个 schema 名"
        DB_SCHEMA="$2"
        shift 2
        ;;
      --db-admin-user)
        [ "$#" -ge 2 ] || die "--db-admin-user 需要一个用户名"
        DB_ADMIN_USER="$2"
        shift 2
        ;;
      --db-admin-password)
        [ "$#" -ge 2 ] || die "--db-admin-password 需要一个口令"
        DB_ADMIN_PASSWORD="$2"
        shift 2
        ;;
      --port | --app-port)
        [ "$#" -ge 2 ] || die "$1 需要一个端口号"
        APP_PORT="$2"
        PORT_EXPLICIT="true"
        shift 2
        ;;
      --pg-port)
        [ "$#" -ge 2 ] || die "--pg-port 需要一个端口号"
        PG_PORT="$2"
        shift 2
        ;;
      --listen-addr)
        [ "$#" -ge 2 ] || die "--listen-addr 需要一个监听地址（如 0.0.0.0 或 127.0.0.1）"
        LISTEN_ADDR="$2"
        LISTEN_EXPLICIT="true"
        shift 2
        ;;
      --domain)
        [ "$#" -ge 2 ] || die "--domain 需要一个域名"
        DOMAIN="$2"
        DOMAIN_EXPLICIT="true"
        shift 2
        ;;
      --tls | --tls-mode)
        [ "$#" -ge 2 ] || die "$1 需要值：off 或 auto"
        TLS_MODE="$(to_lower "$2")"
        TLS_EXPLICIT="true"
        shift 2
        ;;
      --acme-email)
        [ "$#" -ge 2 ] || die "--acme-email 需要一个邮箱地址"
        ACME_EMAIL="$2"
        shift 2
        ;;
      --http-listen)
        [ "$#" -ge 2 ] || die "--http-listen 需要一个监听地址（如 :80）"
        HTTP_LISTEN="$2"
        shift 2
        ;;
      --https-listen)
        [ "$#" -ge 2 ] || die "--https-listen 需要一个监听地址（如 :443）"
        HTTPS_LISTEN="$2"
        shift 2
        ;;
      --trusted-proxy)
        [ "$#" -ge 2 ] || die "--trusted-proxy 需要一个 IP 或 CIDR"
        TRUSTED_PROXY="$2"
        shift 2
        ;;
      --version)
        [ "$#" -ge 2 ] || die "--version 需要一个版本号或标签"
        VERSION="$2"
        VERSION_EXPLICIT="true"
        shift 2
        ;;
      --from-source)
        FROM_SOURCE="true"
        shift
        ;;
      --no-source-fallback)
        NO_SOURCE_FALLBACK="true"
        shift
        ;;
      --source-fallback)
        NO_SOURCE_FALLBACK="false"
        shift
        ;;
      --rebuild-frontend)
        FORCE_FRONTEND_BUILD="true"
        shift
        ;;
      --cleanup-toolchain)
        CLEANUP_TOOLCHAIN="true"
        shift
        ;;
      --keep-toolchain | --no-cleanup-toolchain)
        CLEANUP_TOOLCHAIN="false"
        shift
        ;;
      --source-dir)
        [ "$#" -ge 2 ] || die "--source-dir 需要一个目录路径"
        SOURCE_DIR="$2"
        shift 2
        ;;
      --deploy-dir)
        [ "$#" -ge 2 ] || die "--deploy-dir 需要一个目录路径"
        DEPLOY_DIR="$2"
        shift 2
        ;;
      --work-dir)
        [ "$#" -ge 2 ] || die "--work-dir 需要一个目录路径"
        WORK_DIR="$2"
        shift 2
        ;;
      --skip-build)
        SKIP_BUILD="true"
        shift
        ;;
      --no-systemd)
        NO_SYSTEMD="true"
        shift
        ;;
      --start)
        START_SERVICE="true"
        shift
        ;;
      --no-start)
        START_SERVICE="false"
        shift
        ;;
      --open-firewall)
        OPEN_FIREWALL="true"
        FIREWALL_EXPLICIT="true"
        shift
        ;;
      --no-firewall)
        OPEN_FIREWALL="false"
        FIREWALL_EXPLICIT="true"
        shift
        ;;
      --keep-data)
        PURGE_MODE="false"
        shift
        ;;
      --purge)
        PURGE_MODE="true"
        shift
        ;;
      -h | --help)
        usage
        exit 0
        ;;
      *)
        die "未知参数：$1" "使用 --help 查看支持的选项。"
        ;;
    esac
  done

  if [ -n "$DB_URL" ]; then
    parse_db_url "$DB_URL"
  fi

  # 若提供了 --db-host 但未显式指定 --db，默认外部模式
  if [ -z "$DB_MODE" ] && [ -n "$DB_HOST" ]; then
    DB_MODE="external"
    DB_MODE_EXPLICIT="true"
  fi

  # 基础参数校验
  if [ -n "$METHOD" ] && [ "$METHOD" != "native" ] && [ "$METHOD" != "docker" ]; then
    die "--method 仅支持 native 或 docker，收到：$METHOD"
  fi
  if [ -n "$DB_MODE" ] && [ "$DB_MODE" != "local" ] && [ "$DB_MODE" != "external" ]; then
    die "--db 仅支持 local 或 external，收到：$DB_MODE"
  fi
  if [ -n "$APP_PORT" ] && ! valid_port "$APP_PORT"; then
    die "--port 必须是 1-65535 之间的整数，收到：$APP_PORT"
  fi
  if [ -n "$PG_PORT" ] && ! valid_port "$PG_PORT"; then
    die "--pg-port 必须是 1-65535 之间的整数，收到：$PG_PORT"
  fi
  if [ -n "$DB_PORT" ] && ! valid_port "$DB_PORT"; then
    die "--db-port 必须是 1-65535 之间的整数，收到：$DB_PORT"
  fi
  if [ -n "$TLS_MODE" ] && [ "$TLS_MODE" != "off" ] && [ "$TLS_MODE" != "auto" ]; then
    die "--tls 仅支持 off 或 auto，收到：$TLS_MODE"
  fi
  if [ -n "$DB_NAME" ] && ! valid_pg_ident "$DB_NAME"; then
    die "--db-name 只能使用小写字母、数字和下划线且不能以数字开头，收到：$DB_NAME"
  fi
  if [ -n "$DB_SCHEMA" ] && ! valid_pg_ident "$DB_SCHEMA"; then
    die "--db-schema 只能使用小写字母、数字和下划线且不能以数字开头，收到：$DB_SCHEMA"
  fi
  if [ -n "$DOMAIN" ] && ! no_ctrl_or_space "$DOMAIN"; then
    die "--domain 不能包含空白字符。"
  fi
  if [ -n "$ACME_EMAIL" ] && ! no_ctrl_or_space "$ACME_EMAIL"; then
    die "--acme-email 不能包含空白字符。"
  fi
  if [ -n "$LISTEN_ADDR" ] && ! no_ctrl_or_space "$LISTEN_ADDR"; then
    die "--listen-addr 不能包含空白字符。"
  fi

  case "$(to_lower "$CLEANUP_TOOLCHAIN")" in
    auto)        CLEANUP_TOOLCHAIN="auto" ;;
    true | 1 | yes)  CLEANUP_TOOLCHAIN="true" ;;
    false | 0 | no)  CLEANUP_TOOLCHAIN="false" ;;
    *) die "DS_INSTALL_CLEANUP_TOOLCHAIN 仅支持 auto、true 或 false。" ;;
  esac
}

apply_defaults() {
  METHOD="${METHOD:-native}"
  DB_MODE="${DB_MODE:-local}"
  DB_PORT="${DB_PORT:-5432}"
  DB_NAME="${DB_NAME:-ds_panel}"
  DB_SCHEMA="${DB_SCHEMA:-ds_panel}"
  APP_PORT="${APP_PORT:-8080}"
  PG_PORT="${PG_PORT:-55432}"
  if [ -z "$LISTEN_ADDR" ]; then
    if [ "$METHOD" = "docker" ]; then
      LISTEN_ADDR="127.0.0.1"
    else
      LISTEN_ADDR="0.0.0.0"
    fi
  fi
  TLS_MODE="${TLS_MODE:-off}"
  HTTP_LISTEN="${HTTP_LISTEN:-:80}"
  HTTPS_LISTEN="${HTTPS_LISTEN:-:443}"

  if [ "$TLS_MODE" = "auto" ]; then
    local hp sp
    hp="$(extract_port_from_listen "$HTTP_LISTEN")"
    sp="$(extract_port_from_listen "$HTTPS_LISTEN")"
    valid_port "$hp" || die "--http-listen 端口无效：$HTTP_LISTEN"
    valid_port "$sp" || die "--https-listen 端口无效：$HTTPS_LISTEN"
  fi

  if [ "$START_SERVICE" = "auto" ]; then
    if is_true "$NO_SYSTEMD"; then
      START_SERVICE="false"
    else
      START_SERVICE="true"
    fi
  fi
}

# ---------------------------------------------------------------- 系统与架构检测

detect_os_and_arch() {
  local kernel machine
  kernel="$(uname -s)"
  [ "$kernel" = "Linux" ] || die "本脚本仅支持 Linux（当前：$kernel）。" \
    "Windows 请使用 scripts/install.ps1；其它系统请参考 deploy/README.md。"

  machine="$(uname -m)"
  case "$machine" in
    x86_64 | amd64)
      ARCH="amd64"
      RPM_ARCH="x86_64"
      ;;
    aarch64 | arm64)
      ARCH="arm64"
      RPM_ARCH="aarch64"
      ;;
    *)
      die "不支持的 CPU 架构：$machine（目前仅支持 amd64/x86_64 与 arm64/aarch64）。"
      ;;
  esac

  if [ -r /etc/os-release ]; then
    # 安全读取 /etc/os-release 的键值（不直接 source 不可信内容）
    OS_ID="$(awk -F= '/^ID=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release)"
    OS_ID_LIKE="$(awk -F= '/^ID_LIKE=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release)"
    OS_VERSION_ID="$(awk -F= '/^VERSION_ID=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release)"
    OS_VERSION_CODENAME="$(awk -F= '/^VERSION_CODENAME=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release)"
    OS_PRETTY_NAME="$(awk -F= '/^PRETTY_NAME=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release)"
  fi
  OS_ID="$(to_lower "${OS_ID:-unknown}")"
  OS_ID_LIKE="$(to_lower "${OS_ID_LIKE:-}")"
  OS_VERSION_CODENAME="$(to_lower "${OS_VERSION_CODENAME:-}")"

  if [ -z "$OS_VERSION_CODENAME" ] && [ -r /etc/os-release ]; then
    OS_VERSION_CODENAME="$(awk -F= '/^UBUNTU_CODENAME=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release)"
    OS_VERSION_CODENAME="$(to_lower "${OS_VERSION_CODENAME:-}")"
  fi

  if command -v apt-get >/dev/null 2>&1; then
    PKG_MGR="apt"
  elif command -v dnf >/dev/null 2>&1; then
    PKG_MGR="dnf"
  elif command -v yum >/dev/null 2>&1; then
    PKG_MGR="yum"
  elif command -v zypper >/dev/null 2>&1; then
    PKG_MGR="zypper"
  elif command -v pacman >/dev/null 2>&1; then
    PKG_MGR="pacman"
  elif command -v apk >/dev/null 2>&1; then
    PKG_MGR="apk"
  else
    die "未检测到受支持的包管理器（当前系统：${OS_PRETTY_NAME:-$OS_ID}）。" \
      "本脚本支持 Debian/Ubuntu (apt)、RHEL/CentOS/Rocky/Alma/Fedora (dnf/yum)、openSUSE (zypper)、Arch (pacman)、Alpine (apk)。"
  fi

  # 校验主流支持发行版，未知但兼容包管理器的系统给出提示继续
  case "$OS_ID" in
    ubuntu | debian | rhel | centos | rocky | almalinux | fedora | opensuse-leap | opensuse-tumbleweed | sles | arch | alpine)
      ;;
    *)
      case "$OS_ID_LIKE" in
        *debian* | *ubuntu* | *rhel* | *fedora* | *centos* | *suse* | *arch*)
          warn "当前发行版（${OS_PRETTY_NAME:-$OS_ID}）并非主测列表，将按 ${PKG_MGR} 兼容模式继续。"
          ;;
        *)
          die "不受支持的 Linux 发行版：${OS_PRETTY_NAME:-$OS_ID}。" \
            "支持的系统：Ubuntu 20.04+/Debian 11+/RHEL/CentOS Stream/Rocky/Alma/Fedora/openSUSE Leap/Arch/Alpine。"
          ;;
      esac
      ;;
  esac
}

# ---------------------------------------------------------------- 交互提示封装

prompt_read() {
  local prompt="$1" default="$2" reply=""
  if [ -n "$default" ]; then
    printf '%s [%s]: ' "$prompt" "$default" >/dev/tty
  else
    printf '%s: ' "$prompt" >/dev/tty
  fi
  IFS= read -r reply </dev/tty || true
  if [ -z "$reply" ]; then
    printf '%s' "$default"
  else
    printf '%s' "$reply"
  fi
}

prompt_secret() {
  local prompt="$1" reply=""
  printf '%s: ' "$prompt" >/dev/tty
  IFS= read -rs reply </dev/tty || true
  printf '\n' >/dev/tty
  printf '%s' "$reply"
}

prompt_yes_no() {
  local prompt="$1" default="$2" hint reply lower
  if [ "$default" = "y" ]; then
    hint="Y/n"
  else
    hint="y/N"
  fi
  while true; do
    printf '%s [%s]: ' "$prompt" "$hint" >/dev/tty
    IFS= read -r reply </dev/tty || true
    if [ -z "$reply" ]; then
      [ "$default" = "y" ]
      return $?
    fi
    lower="$(to_lower "$reply")"
    case "$lower" in
      y | yes) return 0 ;;
      n | no)  return 1 ;;
      *) printf '请输入 y 或 n。\n' >/dev/tty ;;
    esac
  done
}

# ---------------------------------------------------------------- 依赖安装

APT_UPDATED="false"
APT_SOURCE="system"
DEBIAN_ARCHIVE_SWITCHED="false"

is_archived_debian_release() {
  case "$OS_VERSION_CODENAME" in
    buzz | rex | bo | hamm | slink | potato | woody | sarge | etch | lenny | squeeze | wheezy | jessie | stretch | buster | bullseye)
      return 0
      ;;
  esac
  case "$OS_VERSION_ID" in
    '' | *[!0-9]*) ;;
    *) [ "$OS_VERSION_ID" -le 11 ] && return 0 ;;
  esac
  return 1
}

switch_debian_apt_to_archive() {
  [ "$OS_ID" = "debian" ] || return 1
  [ "$DEBIAN_ARCHIVE_SWITCHED" = "true" ] && return 0

  ensure_tmp_dir
  local f tmp conf_tmp
  for f in /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
    [ -f "$f" ] || continue
    if ! run_root test -f "${f}.ds-panel.bak"; then
      run_root cp -a "$f" "${f}.ds-panel.bak"
    fi
    tmp="${TMP_DIR}/apt-source-$(basename "$f").$$"
    run_root cat "$f" | sed \
      -e 's/deb\.debian\.org/archive.debian.org/g' \
      -e 's/security\.debian\.org/archive.debian.org/g' >"$tmp"
    run_root tee "$f" <"$tmp" >/dev/null
    rm -f "$tmp"
  done

  conf_tmp="${TMP_DIR}/apt-archive-valid-until.conf"
  printf 'Acquire::Check-Valid-Until "false";\n' >"$conf_tmp"
  run_root mkdir -p /etc/apt/apt.conf.d
  run_root install -m 0644 -o root -g root "$conf_tmp" /etc/apt/apt.conf.d/99-ds-panel-archive
  rm -f "$conf_tmp"

  DEBIAN_ARCHIVE_SWITCHED="true"
  APT_UPDATED="false"
  warn "已将 Debian APT 源切换至 archive.debian.org，原文件备份为 *.ds-panel.bak。"
}

# 仅在下载失败后使用临时 Debian 官方源。独立的 lists 避免 apt-get update
# 清理用户其他源的索引。_apt 需要能穿过此目录，不能放宽安装暂存目录的 0700 权限。
prepare_debian_apt_sources() {
  local scheme="$1" suite="$OS_VERSION_CODENAME"
  local keyring="/usr/share/keyrings/debian-archive-keyring.gpg"
  if ! [[ "$suite" =~ ^[a-z][a-z0-9-]*$ ]] || [ ! -r "$keyring" ]; then
    warn "缺少有效的 Debian 发行代号或官方签名密钥，无法启用临时源。"
    return 1
  fi
  if [ -z "$APT_TMP_DIR" ]; then
    APT_TMP_DIR="$(run_root mktemp -d /tmp/ds-panel-apt.XXXXXX)" || return 1
    run_root chmod 0711 "$APT_TMP_DIR" || return 1
    run_root mkdir -m 0755 "$APT_TMP_DIR/lists" "$APT_TMP_DIR/sources.list.d" || return 1
  fi
  # HTTPS 回退到 HTTP 时需覆盖已有文件，避免 install 重新打开管道的 /dev/stdin。
  {
    printf 'deb [signed-by=%s] %s://deb.debian.org/debian %s main\n' "$keyring" "$scheme" "$suite"
    printf 'deb [signed-by=%s] %s://deb.debian.org/debian %s-updates main\n' "$keyring" "$scheme" "$suite"
    printf 'deb [signed-by=%s] %s://deb.debian.org/debian-security %s-security main\n' "$keyring" "$scheme" "$suite"
  } | (umask 077; run_root tee "$APT_TMP_DIR/sources.list" >/dev/null) || return 1
  run_root chmod 0644 "$APT_TMP_DIR/sources.list"
}

# update、选包和 install 必须使用同一组源和索引。
apt_command() {
  local cmd="$1"
  shift
  if [ "$APT_SOURCE" != "system" ]; then
    set -- -o Acquire::ForceIPv4=true -o Acquire::Retries=0 \
      -o Acquire::http::Timeout=15 -o Acquire::https::Timeout=15 "$@"
  fi
  if [ -n "$APT_TMP_DIR" ]; then
    set -- -o "Dir::Etc::sourcelist=$APT_TMP_DIR/sources.list" \
      -o "Dir::Etc::sourceparts=$APT_TMP_DIR/sources.list.d" \
      -o "Dir::State::lists=$APT_TMP_DIR/lists" \
      -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= "$@"
  fi
  if [ "$cmd" = "apt-cache" ]; then
    apt-cache "$@"
  elif [ "$OS_ID" = "debian" ] && ! is_archived_debian_release; then
    # 固定诊断消息语言，保留 PostgreSQL 初始化时的系统区域设置。
    run_root env DEBIAN_FRONTEND=noninteractive TZ=UTC LANGUAGE=C apt-get "$@"
  else
    run_root env DEBIAN_FRONTEND=noninteractive TZ=UTC apt-get "$@"
  fi
}

apt_retry_fetch() {
  local out="$1"
  [ "$OS_ID" = "debian" ] && ! is_archived_debian_release || return 1
  # 不能把验签、完整性校验、软件包冲突或 dpkg 故障当作网络错误。
  if grep -Eiq 'GPG error|NO_PUBKEY|signature|not signed|unauthenticated|Hash Sum mismatch|unexpected size|dpkg.*error' <<<"$out"; then
    return 1
  fi
  grep -Eq \
    -e 'Failed to fetch|Unable to fetch some archives|Some (index )?files failed to download' \
    -e 'Could not connect|Cannot initiate the connection|Network is unreachable|Connection timed out|Temporary failure resolving' \
    -e '404 +Not Found|does (not|no longer) have a Release file' <<<"$out" || return 1

  case "$APT_SOURCE" in
    system)
      warn "APT 下载失败，正在通过 IPv4 重试原软件源……"
      APT_SOURCE="ipv4"
      ;;
    ipv4)
      prepare_debian_apt_sources https || return 1
      warn "原软件源仍不可用，本次安装临时使用 Debian 官方 HTTPS 源……"
      APT_SOURCE="https"
      ;;
    https)
      prepare_debian_apt_sources http || return 1
      warn "官方 HTTPS 源下载失败，尝试 Debian 官方 HTTP 源，仍校验签名……"
      APT_SOURCE="http"
      ;;
    *) return 1 ;;
  esac
  APT_UPDATED="false"
}

apt_update_once() {
  [ "$APT_UPDATED" = "true" ] && return 0
  if [ "$OS_ID" = "debian" ] && is_archived_debian_release; then
    switch_debian_apt_to_archive || return 1
  fi

  local out f
  set -- update -qq
  if [ "$OS_ID" = "debian" ] && ! is_archived_debian_release; then
    set -- "$@" -o APT::Update::Error-Mode=any
  fi
  while :; do
    # PGDG 可能在首次更新索引之后才由 setup_pgdg_apt_repo 添加。
    if [ -n "$APT_TMP_DIR" ]; then
      for f in /etc/apt/sources.list.d/pgdg.list /etc/apt/sources.list.d/pgdg.sources; do
        [ -f "$f" ] || continue
        run_root ln -sf "$f" "$APT_TMP_DIR/sources.list.d/" || return 1
      done
    fi
    if out="$(apt_command apt-get "$@" 2>&1)"; then
      # 部分 APT 版本下载失败时只给出警告，继续沿用旧索引并返回 0。
      if [ "$OS_ID" != "debian" ] || is_archived_debian_release \
        || ! grep -Eq 'Failed to fetch|Some index files failed to download' <<<"$out"; then
        APT_UPDATED="true"
        return 0
      fi
    fi
    apt_retry_fetch "$out" || { printf '%s\n' "$out" >&2; return 1; }
  done
}

apt_install() {
  local err rc
  while :; do
    apt_update_once || return 1
    # 保持安装进度实时输出，仅截取 stderr 判断是否需要重新更新索引并重试。
    if err="$(apt_command apt-get install -y -qq "$@" 2>&1 >&3)"; then
      [ -z "$err" ] || printf '%s\n' "$err" >&2
      return 0
    else
      rc=$?
    fi
    apt_retry_fetch "$err" || { printf '%s\n' "$err" >&2; return "$rc"; }
  done
} 3>&1

is_gnu_wget() {
  command -v wget >/dev/null 2>&1 && wget --version 2>/dev/null | grep -qi 'GNU Wget'
}

install_base_deps() {
  step "检查并安装基础依赖"
  local need_curl="false" need_tar="false" need_openssl="false" need_find="false"
  # BusyBox wget 缺少部分参数支持，仅在已有 curl 或 GNU wget 时跳过安装 curl
  if ! command -v curl >/dev/null 2>&1 && ! is_gnu_wget; then
    need_curl="true"
  fi
  command -v tar >/dev/null 2>&1 || need_tar="true"
  command -v openssl >/dev/null 2>&1 || need_openssl="true"
  # 最小化镜像（如 rockylinux:8）可能不含 findutils，而源码包/二进制查找依赖 find
  command -v find >/dev/null 2>&1 || need_find="true"

  case "$PKG_MGR" in
    apt)
      local pkgs=""
      [ -s /etc/ssl/certs/ca-certificates.crt ] || pkgs="$pkgs ca-certificates"
      [ "$need_curl" = "true" ] && pkgs="$pkgs curl"
      [ "$need_tar" = "true" ] && pkgs="$pkgs tar"
      [ "$need_openssl" = "true" ] && pkgs="$pkgs openssl"
      [ "$need_find" = "true" ] && pkgs="$pkgs findutils"
      if [ -n "$pkgs" ]; then
        # shellcheck disable=SC2086
        apt_install --no-install-recommends $pkgs
      fi
      ;;
    dnf | yum)
      local pkgs=""
      [ -f /etc/pki/tls/certs/ca-bundle.crt ] || pkgs="$pkgs ca-certificates"
      # 注意：Rocky/CentOS/Fedora 容器通常自带 curl-minimal，已有 curl 时不要再装 curl 避免冲突
      [ "$need_curl" = "true" ] && pkgs="$pkgs curl"
      [ "$need_tar" = "true" ] && pkgs="$pkgs tar"
      [ "$need_openssl" = "true" ] && pkgs="$pkgs openssl"
      [ "$need_find" = "true" ] && pkgs="$pkgs findutils"
      command -v useradd >/dev/null 2>&1 || pkgs="$pkgs shadow-utils"
      if [ -n "$pkgs" ]; then
        # shellcheck disable=SC2086
        run_root "$PKG_MGR" install -y -q $pkgs
      fi
      ;;
    zypper)
      local pkgs=""
      [ -f /var/lib/ca-certificates/ca-bundle.pem ] || pkgs="$pkgs ca-certificates ca-certificates-mozilla"
      [ "$need_curl" = "true" ] && pkgs="$pkgs curl"
      [ "$need_tar" = "true" ] && pkgs="$pkgs tar"
      [ "$need_openssl" = "true" ] && pkgs="$pkgs openssl"
      [ "$need_find" = "true" ] && pkgs="$pkgs findutils"
      command -v useradd >/dev/null 2>&1 || pkgs="$pkgs shadow"
      if [ -n "$pkgs" ]; then
        run_root zypper --non-interactive --quiet --gpg-auto-import-keys refresh || true
        # shellcheck disable=SC2086
        run_root zypper --non-interactive install --no-recommends $pkgs
      fi
      ;;
    pacman)
      local pkgs=""
      [ -d /etc/ssl/certs ] || pkgs="$pkgs ca-certificates"
      [ "$need_curl" = "true" ] && pkgs="$pkgs curl"
      [ "$need_tar" = "true" ] && pkgs="$pkgs tar"
      [ "$need_openssl" = "true" ] && pkgs="$pkgs openssl"
      [ "$need_find" = "true" ] && pkgs="$pkgs findutils"
      if [ -n "$pkgs" ]; then
        # shellcheck disable=SC2086
        run_root pacman -Sy --noconfirm --needed $pkgs
      fi
      ;;
    apk)
      local pkgs=""
      [ -f /etc/ssl/certs/ca-certificates.crt ] || pkgs="$pkgs ca-certificates"
      [ "$need_curl" = "true" ] && pkgs="$pkgs curl"
      [ "$need_tar" = "true" ] && pkgs="$pkgs tar"
      [ "$need_openssl" = "true" ] && pkgs="$pkgs openssl"
      [ "$need_find" = "true" ] && pkgs="$pkgs findutils"
      command -v su-exec >/dev/null 2>&1 || pkgs="$pkgs su-exec"
      if [ -n "$pkgs" ]; then
        # shellcheck disable=SC2086
        run_root apk add --no-cache $pkgs
      fi
      ;;
  esac
  ok "基础依赖已就绪。"
}

install_pg_client() {
  if command -v psql >/dev/null 2>&1; then
    return 0
  fi
  log "正在安装 PostgreSQL 客户端（psql）……"
  case "$PKG_MGR" in
    apt)
      apt_install --no-install-recommends postgresql-client
      ;;
    dnf | yum)
      run_root "$PKG_MGR" install -y -q postgresql
      ;;
    zypper)
      run_root zypper --non-interactive install --no-recommends postgresql
      ;;
    pacman)
      run_root pacman -Sy --noconfirm --needed postgresql-libs postgresql
      ;;
    apk)
      run_root apk add --no-cache postgresql16-client || run_root apk add --no-cache postgresql-client
      ;;
  esac
}

# ---------------------------------------------------------------- PostgreSQL 15+ 安装与发现

find_installed_pg_ge15() {
  # 查找已安装的 >= 15 的 PostgreSQL 服务端目录与版本
  LOCAL_PG_BIN=""
  LOCAL_PG_VER=""
  LOCAL_PG_DATA=""
  LOCAL_PG_SERVICE=""
  LOCAL_PG_CLUSTER=""

  local v cand
  # 1. Debian / Ubuntu (/usr/lib/postgresql/<ver>/bin)
  for v in 18 17 16 15; do
    if [ -x "/usr/lib/postgresql/${v}/bin/postgres" ]; then
      LOCAL_PG_BIN="/usr/lib/postgresql/${v}/bin"
      LOCAL_PG_VER="$v"
      LOCAL_PG_SERVICE="postgresql"
      return 0
    fi
  done

  # 2. RHEL / Rocky / Alma / CentOS PGDG (/usr/pgsql-<ver>/bin)
  for v in 18 17 16 15; do
    if [ -x "/usr/pgsql-${v}/bin/postgres" ]; then
      LOCAL_PG_BIN="/usr/pgsql-${v}/bin"
      LOCAL_PG_VER="$v"
      LOCAL_PG_DATA="/var/lib/pgsql/${v}/data"
      LOCAL_PG_SERVICE="postgresql-${v}"
      return 0
    fi
  done

  # 3. openSUSE (/usr/lib/postgresql<ver>/bin)
  for v in 18 17 16 15; do
    if [ -x "/usr/lib/postgresql${v}/bin/postgres" ]; then
      LOCAL_PG_BIN="/usr/lib/postgresql${v}/bin"
      LOCAL_PG_VER="$v"
      LOCAL_PG_DATA="/var/lib/pgsql/data"
      LOCAL_PG_SERVICE="postgresql"
      return 0
    fi
  done

  # 4. Alpine (/usr/libexec/postgresql<ver>)
  for v in 18 17 16 15; do
    if [ -x "/usr/libexec/postgresql${v}/postgres" ]; then
      LOCAL_PG_BIN="/usr/libexec/postgresql${v}"
      LOCAL_PG_VER="$v"
      LOCAL_PG_DATA="/var/lib/postgresql/${v}/data"
      LOCAL_PG_SERVICE="postgresql"
      return 0
    fi
  done

  # 5. 通用 /usr/bin/postgres（Fedora / Arch / RHEL AppStream / Alpine symlink）
  if command -v postgres >/dev/null 2>&1; then
    cand="$(command -v postgres)"
    local ver_out major
    ver_out="$("$cand" --version 2>/dev/null || true)"
    major="$(printf '%s' "$ver_out" | awk '{print $NF}' | cut -d. -f1)"
    case "$major" in
      '' | *[!0-9]*) major=0 ;;
    esac
    if [ "$major" -ge 15 ]; then
      LOCAL_PG_BIN="$(dirname "$cand")"
      LOCAL_PG_VER="$major"
      if [ "$PKG_MGR" = "pacman" ]; then
        LOCAL_PG_DATA="/var/lib/postgres/data"
      elif [ "$PKG_MGR" = "apk" ]; then
        LOCAL_PG_DATA="/var/lib/postgresql/${major}/data"
      else
        LOCAL_PG_DATA="/var/lib/pgsql/data"
      fi
      LOCAL_PG_SERVICE="postgresql"
      return 0
    fi
  fi

  return 1
}

apt_pick_pg_pkg_ge15() {
  local v
  for v in 17 16 15; do
    if apt_command apt-cache show "postgresql-${v}" >/dev/null 2>&1; then
      printf 'postgresql-%s' "$v"
      return 0
    fi
  done
  return 1
}

setup_pgdg_apt_repo() {
  local codename="$OS_VERSION_CODENAME"
  [ -n "$codename" ] || die "无法确定当前 Debian/Ubuntu 发行代号，无法配置 PGDG 源。"

  log "发行版自带 PostgreSQL 低于 15，正在添加官方 PGDG APT 源（${codename}-pgdg）……"
  apt_install --no-install-recommends ca-certificates curl gnupg

  local base_url="https://apt.postgresql.org/pub/repos/apt"
  if ! http_url_exists "${base_url}/dists/${codename}-pgdg/Release"; then
    local archive_url="https://apt-archive.postgresql.org/pub/repos/apt"
    if http_url_exists "${archive_url}/dists/${codename}-pgdg/Release"; then
      warn "${codename}-pgdg 已归档，自动切换至 apt-archive.postgresql.org。"
      base_url="$archive_url"
    else
      die "无法访问 PGDG APT 源（${codename}-pgdg）。" \
        "请检查网络连接或手动安装 PostgreSQL 15+ 后使用 --db external。"
    fi
  fi

  ensure_tmp_dir
  local key_asc="${TMP_DIR}/pgdg.asc"
  local key_gpg="${TMP_DIR}/pgdg.gpg"
  http_download "https://www.postgresql.org/media/keys/ACCC4CF8.asc" "$key_asc" \
    || die "下载 PostgreSQL PGDG 签名密钥失败。"
  gpg --dearmor <"$key_asc" >"$key_gpg"
  run_root mkdir -p /etc/apt/keyrings
  run_root install -m 0644 -o root -g root "$key_gpg" /etc/apt/keyrings/postgresql.gpg

  local list_tmp="${TMP_DIR}/pgdg.list"
  printf 'deb [signed-by=/etc/apt/keyrings/postgresql.gpg] %s %s-pgdg main\n' "$base_url" "$codename" >"$list_tmp"
  run_root install -m 0644 -o root -g root "$list_tmp" /etc/apt/sources.list.d/pgdg.list

  APT_UPDATED="false"
  apt_update_once
}

setup_pgdg_rpm_repo() {
  local el_major="${OS_VERSION_ID%%.*}"
  case "$el_major" in
    '' | *[!0-9]*) die "无法解析 RHEL 系主版本号（VERSION_ID=${OS_VERSION_ID}）。" ;;
  esac
  local rpm_url="https://download.postgresql.org/pub/repos/yum/reporpms/EL-${el_major}-${RPM_ARCH}/pgdg-redhat-repo-latest.noarch.rpm"
  local gpg_url="https://download.postgresql.org/pub/repos/yum/keys/PGDG-RPM-GPG-KEY-RHEL"
  log "正在添加官方 PGDG RPM 仓库（EL-${el_major}-${RPM_ARCH}）……"
  ensure_tmp_dir
  local key_file="${TMP_DIR}/pgdg-rhel.gpg"
  if http_download "$gpg_url" "$key_file" 2>/dev/null; then
    run_root rpm --import "$key_file" 2>/dev/null || true
  fi
  if run_root "$PKG_MGR" install -y -q "$rpm_url"; then
    # pgdg-redhat-repo >= 42.0-69 使用 $releasever_major.$releasever_minor；
    # CentOS Stream 等无 minor releasever 的系统会展开为 rhel-9.- 导致 404，改用主版本目录 rhel-<major>
    local repo_file="/etc/yum.repos.d/pgdg-redhat-all.repo"
    if [ -f "$repo_file" ] && grep -q 'releasever_major' "$repo_file"; then
      if [ "$OS_ID" = "centos" ] || ! rpm -q --whatprovides 'system-release(releasever_minor)' >/dev/null 2>&1; then
        run_root sed -i "s/\\\$releasever_major\\.\\\$releasever_minor/${el_major}/g" "$repo_file" \
          || warn "调整 PGDG 仓库 baseurl 失败。"
      fi
    fi
    if [ "$PKG_MGR" = "dnf" ]; then
      run_root dnf -qy module disable postgresql 2>/dev/null || true
    fi
    return 0
  fi
  return 1
}

install_local_postgresql() {
  step "安装并准备本机 PostgreSQL 15+"

  if find_installed_pg_ge15; then
    ok "检测到本机已安装 PostgreSQL ${LOCAL_PG_VER}（${LOCAL_PG_BIN}）。"
    return 0
  fi

  case "$PKG_MGR" in
    apt)
      apt_update_once
      local pkg=""
      pkg="$(apt_pick_pg_pkg_ge15 || true)"
      if [ -z "$pkg" ]; then
        setup_pgdg_apt_repo
        pkg="$(apt_pick_pg_pkg_ge15 || true)"
      fi
      [ -n "$pkg" ] || die "未能从 APT 源找到 PostgreSQL 15+ 软件包。"
      log "正在安装 ${pkg} ……"
      apt_install "$pkg"
      ;;

    dnf | yum)
      if [ "$OS_ID" = "fedora" ]; then
        log "正在安装发行版自带 postgresql-server ……"
        run_root "$PKG_MGR" install -y -q postgresql-server postgresql
      else
        # RHEL / Rocky / Alma / CentOS Stream：优先添加 PGDG 源安装 15+，失败回退 dnf module
        local installed="false"
        if setup_pgdg_rpm_repo; then
          local v
          for v in 16 17 15; do
            log "正在安装 postgresql${v}-server ……"
            if run_root "$PKG_MGR" install -y -q \
              --enablerepo="pgdg${v}" --enablerepo="pgdg-common" \
              "postgresql${v}-server" "postgresql${v}"; then
              installed="true"
              break
            fi
            warn "安装 postgresql${v}-server 未完成（详见上方 dnf 输出），尝试其他版本。"
          done
        fi
        if [ "$installed" != "true" ] && [ "$PKG_MGR" = "dnf" ]; then
          warn "PGDG 仓库安装未完成，尝试使用系统 AppStream 模块流安装 PostgreSQL 15+ ……"
          local stream
          for stream in 16 15; do
            if run_root dnf -qy --disablerepo='pgdg*' module reset postgresql \
              && run_root dnf -qy --disablerepo='pgdg*' module enable "postgresql:${stream}" \
              && run_root dnf install -y -q --disablerepo='pgdg*' postgresql-server postgresql; then
              installed="true"
              break
            fi
          done
        fi
        [ "$installed" = "true" ] || die "安装 PostgreSQL 15+ 失败，请检查软件源或网络。"
      fi
      ;;

    zypper)
      run_root zypper --non-interactive --quiet --gpg-auto-import-keys refresh || true
      local v installed="false"
      for v in 16 17 15; do
        if run_root zypper --non-interactive search -x "postgresql${v}-server" >/dev/null 2>&1; then
          log "正在安装 postgresql${v}-server ……"
          run_root zypper --non-interactive install --no-recommends "postgresql${v}-server" "postgresql${v}"
          installed="true"
          break
        fi
      done
      if [ "$installed" != "true" ]; then
        run_root zypper --non-interactive install --no-recommends postgresql-server postgresql
      fi
      ;;

    pacman)
      log "正在同步软件源并安装 postgresql ……"
      # 同步基础库，避免容器内基础镜像旧版 ICU 与新装 postgresql 不匹配
      run_root pacman -Syu --noconfirm --needed postgresql
      ;;

    apk)
      run_root apk update -q
      local v installed="false"
      for v in 16 17 15; do
        if apk search -e "postgresql${v}" 2>/dev/null | grep -q "^postgresql${v}-"; then
          log "正在安装 postgresql${v} ……"
          run_root apk add --no-cache "postgresql${v}" "postgresql${v}-client" "postgresql${v}-openrc"
          installed="true"
          break
        fi
      done
      if [ "$installed" != "true" ]; then
        run_root apk add --no-cache postgresql postgresql-client postgresql-openrc
      fi
      ;;
  esac

  find_installed_pg_ge15 || die "PostgreSQL 安装后未找到 15+ 版本可执行文件，请检查系统软件源。"
  ok "已安装 PostgreSQL ${LOCAL_PG_VER}。"
}

pg_psql_as_postgres() {
  local psql_bin="${LOCAL_PG_BIN}/psql"
  [ -x "$psql_bin" ] || psql_bin="$(command -v psql)"
  local port_args=""
  if [ -n "$LOCAL_PG_PORT" ]; then
    port_args="$LOCAL_PG_PORT"
  else
    port_args="5432"
  fi
  (cd /tmp && run_as_user postgres "$psql_bin" -v ON_ERROR_STOP=1 -p "$port_args" "$@")
}

ensure_local_pg_running() {
  log "正在启动本机 PostgreSQL 服务……"
  run_root mkdir -p /run/postgresql
  run_root chown postgres:postgres /run/postgresql
  run_root chmod 0755 /run/postgresql

  if [ "$PKG_MGR" = "apt" ] && command -v pg_lsclusters >/dev/null 2>&1; then
    local line ver cluster port status
    line="$(pg_lsclusters -h 2>/dev/null | awk -v min=15 '$1+0 >= min {print $1, $2, $3, $4}' | sort -k1,1nr | head -n 1 || true)"
    if [ -z "$line" ]; then
      log "初始化 PostgreSQL ${LOCAL_PG_VER} main 集群……"
      run_root env LC_ALL=C pg_createcluster --encoding=UTF8 --locale=C "$LOCAL_PG_VER" main
      line="$(pg_lsclusters -h 2>/dev/null | awk -v v="$LOCAL_PG_VER" '$1==v {print $1, $2, $3, $4}' | head -n 1 || true)"
    fi
    [ -n "$line" ] || die "未能找到或创建 PostgreSQL ${LOCAL_PG_VER} 集群。"
    ver="$(printf '%s' "$line" | awk '{print $1}')"
    cluster="$(printf '%s' "$line" | awk '{print $2}')"
    port="$(printf '%s' "$line" | awk '{print $3}')"
    status="$(printf '%s' "$line" | awk '{print $4}')"
    LOCAL_PG_VER="$ver"
    LOCAL_PG_CLUSTER="$cluster"
    LOCAL_PG_PORT="${port:-5432}"
    LOCAL_PG_BIN="/usr/lib/postgresql/${ver}/bin"

    if is_systemd_running; then
      run_root systemctl enable postgresql >/dev/null 2>&1 || true
      run_root systemctl enable "postgresql@${ver}-${cluster}" >/dev/null 2>&1 || true
      if [ "$status" != "online" ]; then
        run_root systemctl start "postgresql@${ver}-${cluster}" || run_root systemctl start postgresql
      fi
    else
      if [ "$status" != "online" ]; then
        run_root pg_ctlcluster "$ver" "$cluster" start </dev/null >/dev/null 2>&1 \
          || run_root pg_ctlcluster "$ver" "$cluster" start
      fi
    fi
  else
    # RHEL/Rocky/Alma/CentOS/Fedora/openSUSE/Arch/Alpine
    local pgdata="$LOCAL_PG_DATA"
    if [ ! -f "${pgdata}/PG_VERSION" ]; then
      log "正在初始化 PostgreSQL 数据目录（${pgdata}）……"
      run_root mkdir -p "$pgdata"
      run_root chown postgres:postgres "$pgdata"
      run_root chmod 0700 "$pgdata"
      (cd /tmp && run_as_user postgres env LC_ALL=C "${LOCAL_PG_BIN}/initdb" \
        -D "$pgdata" --encoding=UTF8 --locale=C --auth-local=peer --auth-host=scram-sha-256) >/dev/null
    fi

    if is_systemd_running; then
      run_root systemctl enable "$LOCAL_PG_SERVICE" >/dev/null 2>&1 || true
      run_root systemctl start "$LOCAL_PG_SERVICE"
    elif is_openrc_running; then
      run_root rc-update add postgresql default >/dev/null 2>&1 || true
      run_root rc-service postgresql start
    else
      # 无 systemd / OpenRC 环境（例如容器）：使用 pg_ctl 直接启动
      local pg_log="/run/postgresql/ds-panel-pg.log"
      if ! (cd /tmp && run_as_user postgres "${LOCAL_PG_BIN}/pg_ctl" -D "$pgdata" status >/dev/null 2>&1); then
        local start_err="${TMP_DIR:-/tmp}/pg-start.$$.err"
        if ! (cd /tmp && run_as_user postgres "${LOCAL_PG_BIN}/pg_ctl" -D "$pgdata" -l "$pg_log" -w start </dev/null >"$start_err" 2>&1); then
          cat "$start_err" >&2 || true
          cat "$pg_log" >&2 || true
          rm -f "$start_err"
          die "启动本机 PostgreSQL 失败，请检查日志：${pg_log}"
        fi
        rm -f "$start_err"
      fi
    fi
  fi

  # 等待 PostgreSQL 就绪并校验版本 >= 15
  local attempt=0 ver_num=""
  while [ "$attempt" -lt 20 ]; do
    ver_num="$(pg_psql_as_postgres -d postgres -Atc "SHOW server_version_num;" 2>/dev/null || true)"
    if [ -n "$ver_num" ]; then
      break
    fi
    attempt=$((attempt + 1))
    sleep 1
  done
  [ -n "$ver_num" ] || die "本机 PostgreSQL 启动后无法连接，请检查 PostgreSQL 服务状态与日志。"
  if [ "$ver_num" -lt 150000 ]; then
    die "当前连接的 PostgreSQL 版本低于 15（server_version_num=${ver_num}），DS-Panel 需要 PostgreSQL 15+。"
  fi
  LOCAL_PG_PORT="$(pg_psql_as_postgres -d postgres -Atc "SHOW port;" 2>/dev/null || printf '%s' "$LOCAL_PG_PORT")"
  ok "本机 PostgreSQL 已就绪（端口：${LOCAL_PG_PORT}，版本编号：${ver_num}）。"
}

restart_local_pg() {
  if [ "$PKG_MGR" = "apt" ] && [ -n "$LOCAL_PG_CLUSTER" ]; then
    if is_systemd_running; then
      run_root systemctl restart "postgresql@${LOCAL_PG_VER}-${LOCAL_PG_CLUSTER}" || run_root systemctl restart postgresql
    else
      run_root pg_ctlcluster "$LOCAL_PG_VER" "$LOCAL_PG_CLUSTER" restart </dev/null >/dev/null 2>&1
    fi
  elif is_systemd_running; then
    run_root systemctl restart "$LOCAL_PG_SERVICE"
  elif is_openrc_running; then
    run_root rc-service postgresql restart
  else
    local pg_log="/run/postgresql/ds-panel-pg.log"
    (cd /tmp && run_as_user postgres "${LOCAL_PG_BIN}/pg_ctl" -D "$LOCAL_PG_DATA" -l "$pg_log" -w restart </dev/null >/dev/null 2>&1)
  fi
}

update_pg_hba_rules() {
  local hba_file
  hba_file="$(pg_psql_as_postgres -d postgres -Atc "SHOW hba_file;" 2>/dev/null || true)"
  [ -n "$hba_file" ] && run_root test -f "$hba_file" || return 0

  ensure_tmp_dir
  local orig="${TMP_DIR}/pg_hba.orig"
  local cleaned="${TMP_DIR}/pg_hba.cleaned"
  local updated="${TMP_DIR}/pg_hba.updated"

  run_root cat "$hba_file" >"$orig"
  # 移除已有 ds-panel 托管块（幂等）
  awk '
    /^# BEGIN ds-panel$/ { skip=1; next }
    /^# END ds-panel$/ { skip=0; next }
    !skip { print }
  ' "$orig" >"$cleaned"

  # 置顶插入针对 ds-panel 账号的本机 scram-sha-256 规则（避免 RHEL/openSUSE 默认 ident 阻断连接）
  {
    printf '# BEGIN ds-panel\n'
    printf 'host    %s    %s    127.0.0.1/32    scram-sha-256\n' "$DB_NAME" "$DB_MIGRATION_USER"
    printf 'host    %s    %s    127.0.0.1/32    scram-sha-256\n' "$DB_NAME" "$DB_RUNTIME_USER"
    printf 'host    %s    %s    ::1/128         scram-sha-256\n' "$DB_NAME" "$DB_MIGRATION_USER"
    printf 'host    %s    %s    ::1/128         scram-sha-256\n' "$DB_NAME" "$DB_RUNTIME_USER"
    printf '# END ds-panel\n'
    cat "$cleaned"
  } >"$updated"

  # 原地覆写以保留 postgres 属主、权限与 SELinux 标签
  run_root tee "$hba_file" <"$updated" >/dev/null
  pg_psql_as_postgres -d postgres -c "SELECT pg_reload_conf();" >/dev/null
}

remove_pg_hba_rules() {
  find_installed_pg_ge15 || return 0
  local hba_file
  hba_file="$(pg_psql_as_postgres -d postgres -Atc "SHOW hba_file;" 2>/dev/null || true)"
  [ -n "$hba_file" ] && run_root test -f "$hba_file" || return 0

  ensure_tmp_dir
  local orig="${TMP_DIR}/pg_hba.rm.orig"
  local cleaned="${TMP_DIR}/pg_hba.rm.cleaned"
  run_root cat "$hba_file" >"$orig"
  if grep -q '^# BEGIN ds-panel$' "$orig"; then
    awk '
      /^# BEGIN ds-panel$/ { skip=1; next }
      /^# END ds-panel$/ { skip=0; next }
      !skip { print }
    ' "$orig" >"$cleaned"
    run_root tee "$hba_file" <"$cleaned" >/dev/null
    pg_psql_as_postgres -d postgres -c "SELECT pg_reload_conf();" >/dev/null 2>&1 || true
  fi
}

ensure_local_pg_listen() {
  local listen_addrs
  listen_addrs="$(pg_psql_as_postgres -d postgres -Atc "SHOW listen_addresses;" 2>/dev/null || true)"
  case "$listen_addrs" in
    *localhost* | *\** | *127.0.0.1*)
      return 0
      ;;
  esac
  log "配置本机 PostgreSQL 监听 127.0.0.1 ……"
  pg_psql_as_postgres -d postgres -c "ALTER SYSTEM SET listen_addresses = 'localhost';" >/dev/null
  restart_local_pg
}

write_secret_file() {
  local content="$1" dest="$2"
  ensure_tmp_dir
  local tmp_sec="${TMP_DIR}/sec.$$"
  (
    umask 077
    printf '%s\n' "$content" >"$tmp_sec"
  )
  run_root install -m 0600 -o "$SERVICE_USER" -g "$SERVICE_GROUP" "$tmp_sec" "$dest"
  rm -f "$tmp_sec"
}

provision_local_database() {
  step "初始化本机 PostgreSQL 数据库与隔离角色"
  ensure_local_pg_running
  ensure_local_pg_listen

  valid_pg_ident "$DB_NAME" || die "无效的数据库名：$DB_NAME"
  valid_pg_ident "$DB_SCHEMA" || die "无效的 schema 名：$DB_SCHEMA"
  valid_pg_ident "$DB_MIGRATION_USER" || die "无效的迁移账号名：$DB_MIGRATION_USER"
  valid_pg_ident "$DB_RUNTIME_USER" || die "无效的运行账号名：$DB_RUNTIME_USER"

  local db_exists
  db_exists="$(pg_psql_as_postgres -d postgres -Atc "SELECT 1 FROM pg_database WHERE datname = '${DB_NAME}';" 2>/dev/null || true)"
  if [ "$db_exists" = "1" ]; then
    die "本机 PostgreSQL 中已存在数据库 ${DB_NAME}。" \
      "为避免覆盖已有数据，拒绝自动重建。请先备份/清理旧库，或通过 --db-name 指定新库名。"
  fi

  local mig_pass run_pass
  mig_pass="$(gen_hex_secret)"
  run_pass="$(gen_hex_secret)"
  while [ "$mig_pass" = "$run_pass" ]; do
    run_pass="$(gen_hex_secret)"
  done

  # 通过 stdin 传入 SQL，并在事务内关闭语句日志，口令不出现在命令行或日志中
  pg_psql_as_postgres -d postgres >/dev/null <<EOF
BEGIN;
SET LOCAL log_statement = 'none';
SET LOCAL log_min_duration_statement = -1;
SET LOCAL password_encryption = 'scram-sha-256';
DO \$roles\$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_MIGRATION_USER}') THEN
    EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_MIGRATION_USER}', '${mig_pass}');
  ELSE
    EXECUTE format('ALTER ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_MIGRATION_USER}', '${mig_pass}');
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_RUNTIME_USER}') THEN
    EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_RUNTIME_USER}', '${run_pass}');
  ELSE
    EXECUTE format('ALTER ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_RUNTIME_USER}', '${run_pass}');
  END IF;
END;
\$roles\$;
COMMIT;
EOF

  pg_psql_as_postgres -d postgres >/dev/null <<EOF
CREATE DATABASE ${DB_NAME} WITH ENCODING 'UTF8' TEMPLATE template0 LC_COLLATE 'C' LC_CTYPE 'C';
EOF

  pg_psql_as_postgres -d "$DB_NAME" >/dev/null <<EOF
BEGIN;
REVOKE CREATE, TEMPORARY ON DATABASE ${DB_NAME} FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA ${DB_SCHEMA} AUTHORIZATION ${DB_MIGRATION_USER};
COMMIT;
EOF

  update_pg_hba_rules

  # 保存凭据文件（0600，属主 ds-panel）
  write_secret_file "$mig_pass" "$DB_MIG_PASS_FILE"
  write_secret_file "$run_pass" "$DB_RUN_PASS_FILE"

  # 校验通过 127.0.0.1 TCP 登录
  local psql_bin="${LOCAL_PG_BIN}/psql"
  [ -x "$psql_bin" ] || psql_bin="$(command -v psql)"
  PGPASSWORD="$mig_pass" PGSSLMODE="disable" "$psql_bin" -h 127.0.0.1 -p "$LOCAL_PG_PORT" -U "$DB_MIGRATION_USER" -d "$DB_NAME" -Atc "SELECT 1;" >/dev/null \
    || die "校验迁移账号本机 TCP 连接失败，请检查 pg_hba.conf 与 PostgreSQL 监听配置。"
  PGPASSWORD="$run_pass" PGSSLMODE="disable" "$psql_bin" -h 127.0.0.1 -p "$LOCAL_PG_PORT" -U "$DB_RUNTIME_USER" -d "$DB_NAME" -Atc "SELECT 1;" >/dev/null \
    || die "校验运行账号本机 TCP 连接失败，请检查 pg_hba.conf 与 PostgreSQL 监听配置。"

  unset mig_pass run_pass

  DB_IP="127.0.0.1"
  DB_PORT="$LOCAL_PG_PORT"
  DB_TLS_HOST=""
  DB_EFFECTIVE_MODE="bundled"
  LOCAL_DB_PROVISIONED="true"
  ok "本机数据库 ${DB_NAME}（schema: ${DB_SCHEMA}）与隔离角色创建完成。"
}

resolve_external_db_target() {
  [ -n "$DB_HOST" ] || die "外部数据库模式需要指定 --db-host 或 --db-url。"
  valid_port "$DB_PORT" || die "无效的数据库端口：$DB_PORT"

  local raw_host="${DB_HOST#[}"
  raw_host="${raw_host%]}"
  DB_TLS_HOST=""

  if is_ipv4 "$raw_host" || is_ipv6 "$raw_host"; then
    DB_IP="$raw_host"
  elif [ "$raw_host" = "localhost" ]; then
    DB_IP="127.0.0.1"
  else
    DB_TLS_HOST="$raw_host"
    local resolved=""
    if command -v getent >/dev/null 2>&1; then
      resolved="$(getent ahostsv4 "$raw_host" 2>/dev/null | awk '{print $1; exit}' || true)"
      [ -n "$resolved" ] || resolved="$(getent hosts "$raw_host" 2>/dev/null | awk '{print $1; exit}' || true)"
    fi
    if [ -z "$resolved" ] && command -v dig >/dev/null 2>&1; then
      resolved="$(dig +short A "$raw_host" 2>/dev/null | grep -E '^[0-9]+\.' | head -n 1 || true)"
    fi
    [ -n "$resolved" ] || die "无法将数据库域名 ${raw_host} 解析为 IP 地址。" \
      "DS-Panel 要求数据库地址为固定 IP:端口，请直接通过 --db-host 提供 IP 地址。"
    DB_IP="$resolved"
    log "已将数据库域名 ${raw_host} 解析为 ${DB_IP}（TLS 证书名：${DB_TLS_HOST}）。"
  fi
}

provision_external_database_with_admin() {
  step "通过管理员凭据初始化外部 PostgreSQL 数据库"
  install_pg_client

  local sslmode="require"
  if is_loopback_addr "$DB_IP" && [ -z "$DB_TLS_HOST" ]; then
    sslmode="disable"
  fi
  local connect_host="$DB_IP"
  [ -n "$DB_TLS_HOST" ] && connect_host="$DB_TLS_HOST"

  local ver_num
  ver_num="$(PGPASSWORD="$DB_ADMIN_PASSWORD" PGSSLMODE="$sslmode" psql -v ON_ERROR_STOP=1 \
    -h "$connect_host" -p "$DB_PORT" -U "$DB_ADMIN_USER" -d postgres -Atc "SHOW server_version_num;" 2>/dev/null || true)"
  [ -n "$ver_num" ] || die "使用管理员账号连接外部 PostgreSQL 失败（${connect_host}:${DB_PORT}）。"
  if [ "$ver_num" -lt 150000 ]; then
    die "外部 PostgreSQL 版本低于 15（server_version_num=${ver_num}），DS-Panel 需要 PostgreSQL 15+。"
  fi

  local db_exists
  db_exists="$(PGPASSWORD="$DB_ADMIN_PASSWORD" PGSSLMODE="$sslmode" psql -v ON_ERROR_STOP=1 \
    -h "$connect_host" -p "$DB_PORT" -U "$DB_ADMIN_USER" -d postgres -Atc "SELECT 1 FROM pg_database WHERE datname = '${DB_NAME}';" 2>/dev/null || true)"
  if [ "$db_exists" = "1" ]; then
    die "外部 PostgreSQL 中已存在数据库 ${DB_NAME}，为避免覆盖已有数据拒绝自动建库。"
  fi

  local mig_pass run_pass
  mig_pass="$(gen_hex_secret)"
  run_pass="$(gen_hex_secret)"
  while [ "$mig_pass" = "$run_pass" ]; do
    run_pass="$(gen_hex_secret)"
  done

  PGPASSWORD="$DB_ADMIN_PASSWORD" PGSSLMODE="$sslmode" psql -v ON_ERROR_STOP=1 \
    -h "$connect_host" -p "$DB_PORT" -U "$DB_ADMIN_USER" -d postgres >/dev/null <<EOF
BEGIN;
SET LOCAL log_statement = 'none';
SET LOCAL log_min_duration_statement = -1;
SET LOCAL password_encryption = 'scram-sha-256';
DO \$roles\$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_MIGRATION_USER}') THEN
    EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_MIGRATION_USER}', '${mig_pass}');
  ELSE
    EXECUTE format('ALTER ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_MIGRATION_USER}', '${mig_pass}');
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_RUNTIME_USER}') THEN
    EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_RUNTIME_USER}', '${run_pass}');
  ELSE
    EXECUTE format('ALTER ROLE %I WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD %L', '${DB_RUNTIME_USER}', '${run_pass}');
  END IF;
END;
\$roles\$;
COMMIT;
EOF

  PGPASSWORD="$DB_ADMIN_PASSWORD" PGSSLMODE="$sslmode" psql -v ON_ERROR_STOP=1 \
    -h "$connect_host" -p "$DB_PORT" -U "$DB_ADMIN_USER" -d postgres >/dev/null <<EOF
CREATE DATABASE ${DB_NAME} WITH ENCODING 'UTF8' TEMPLATE template0 LC_COLLATE 'C' LC_CTYPE 'C';
EOF

  PGPASSWORD="$DB_ADMIN_PASSWORD" PGSSLMODE="$sslmode" psql -v ON_ERROR_STOP=1 \
    -h "$connect_host" -p "$DB_PORT" -U "$DB_ADMIN_USER" -d "$DB_NAME" >/dev/null <<EOF
BEGIN;
REVOKE CREATE, TEMPORARY ON DATABASE ${DB_NAME} FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA ${DB_SCHEMA} AUTHORIZATION ${DB_MIGRATION_USER};
COMMIT;
EOF

  write_secret_file "$mig_pass" "$DB_MIG_PASS_FILE"
  write_secret_file "$run_pass" "$DB_RUN_PASS_FILE"
  unset mig_pass run_pass
  DB_ADMIN_PASSWORD=""

  DB_EFFECTIVE_MODE="bundled"
  ok "外部数据库 ${DB_NAME} 与隔离角色初始化完成（将走随包数据库模式）。"
}

check_external_database_only() {
  step "检查外部 PostgreSQL 连通性"
  local addr
  addr="$(format_host_port "$DB_IP" "$DB_PORT")"
  if tcp_probe "$DB_IP" "$DB_PORT"; then
    ok "外部数据库端口连通正常（${addr}）。"
  else
    warn "当前无法连接到外部数据库 ${addr}。"
    if ! is_true "$ASSUME_YES" && has_tty; then
      if ! prompt_yes_no "仍要继续写入配置（稍后在安装向导中连接数据库）？" "n"; then
        die "已取消安装，请确认数据库网络与端口后重试。"
      fi
    else
      warn "继续写入外部数据库配置；请确保在打开安装向导前 ${addr} 可达。"
    fi
  fi
  if ! is_loopback_addr "$DB_IP"; then
    log "提示：非回环地址数据库必须使用 TLS verify-full，请在安装向导中核对证书名称或上传 CA。"
  fi
  DB_EFFECTIVE_MODE="external"
}

# ---------------------------------------------------------------- 二进制获取（Release / 源码构建）

release_base_url() {
  if [ -n "${DS_INSTALL_RELEASES_BASE_URL:-}" ]; then
    printf '%s' "${DS_INSTALL_RELEASES_BASE_URL%/}"
  else
    printf 'https://github.com/%s/releases' "$REPO"
  fi
}

resolve_latest_release_tag() {
  local base final_url="" tag=""
  base="$(release_base_url)"
  if command -v curl >/dev/null 2>&1; then
    final_url="$(curl -fsSL --connect-timeout 10 --max-time 25 -o /dev/null -w '%{url_effective}' "${base}/latest" 2>/dev/null || true)"
  elif command -v wget >/dev/null 2>&1; then
    final_url="$(wget --spider --max-redirect=5 --timeout=15 "${base}/latest" 2>&1 | awk '/^Location:/{u=$2} END{print u}' | tr -d '\r' || true)"
  fi

  case "$final_url" in
    */releases/tag/*)
      tag="${final_url##*/releases/tag/}"
      tag="${tag%%\?*}"
      tag="${tag%%#*}"
      ;;
  esac

  # 仅在默认 GitHub Releases 地址时回退查询 GitHub API（自定义镜像/测试地址不查询官方 API）
  if [ -z "$tag" ] && [ -z "${DS_INSTALL_RELEASES_BASE_URL:-}" ]; then
    local api_json=""
    if command -v curl >/dev/null 2>&1; then
      api_json="$(curl -fsSL --connect-timeout 10 --max-time 25 "https://api.github.com/repos/${REPO}/releases/latest" 2>/dev/null || true)"
    elif command -v wget >/dev/null 2>&1; then
      api_json="$(wget -qO- --timeout=15 "https://api.github.com/repos/${REPO}/releases/latest" 2>/dev/null || true)"
    fi
    if [ -n "$api_json" ]; then
      tag="$(printf '%s' "$api_json" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
    fi
  fi

  printf '%s' "$tag"
}

resolve_release_tag() {
  if [ -n "$VERSION" ] && [ "$VERSION" != "latest" ]; then
    printf '%s' "$VERSION"
  else
    resolve_latest_release_tag
  fi
}

check_release_available() {
  RELEASE_CHECK_TAG=""
  local tag base
  tag="$(resolve_release_tag)"
  [ -n "$tag" ] || return 1
  base="$(release_base_url)"
  ensure_tmp_dir
  local probe_file="${TMP_DIR}/checksums-probe.txt"
  if http_download "${base}/download/${tag}/checksums.txt" "$probe_file" 2>/dev/null; then
    rm -f "$probe_file"
    RELEASE_CHECK_TAG="$tag"
    return 0
  fi
  rm -f "$probe_file"
  return 1
}

find_local_repo_root() {
  local cand
  if [ -n "$SOURCE_DIR" ]; then
    if [ -f "${SOURCE_DIR}/go.mod" ] && [ -d "${SOURCE_DIR}/cmd/ds-panel" ]; then
      (cd "$SOURCE_DIR" && pwd)
      return 0
    fi
    die "指定的 --source-dir 不是有效的 DS-Panel 源码目录：${SOURCE_DIR}"
  fi

  # 仅当脚本是真实路径（非 /dev/fd/* 或进程替换）时尝试相对路径定位
  local src_path="${BASH_SOURCE[0]:-}"
  case "$src_path" in
    '' | /dev/fd/* | /proc/self/fd/* | /dev/stdin)
      ;;
    *)
      if [ -f "$src_path" ]; then
        cand="$(cd "$(dirname "$src_path")/.." 2>/dev/null && pwd)" || cand=""
        if [ -n "$cand" ] && [ -f "${cand}/go.mod" ] && [ -d "${cand}/cmd/ds-panel" ]; then
          printf '%s' "$cand"
          return 0
        fi
      fi
      ;;
  esac

  if [ -f "${PWD}/go.mod" ] && [ -d "${PWD}/cmd/ds-panel" ]; then
    printf '%s' "$PWD"
    return 0
  fi
  return 1
}

download_source_archive() {
  local dest_parent="$1"
  ensure_tmp_dir
  local tarball="${TMP_DIR}/source-$$.tar.gz"
  local url=""

  if [ -z "$VERSION" ] || [ "$VERSION" = "latest" ]; then
    url="https://github.com/${REPO}/archive/refs/heads/main.tar.gz"
    log "正在下载源码 tarball（main 分支）……" >&2
    if ! http_download "$url" "$tarball"; then
      warn "下载源码 tarball 失败：${url}"
      rm -f "$tarball"
      return 1
    fi
  else
    log "正在下载源码 tarball（${VERSION}）……" >&2
    url="https://github.com/${REPO}/archive/refs/tags/${VERSION}.tar.gz"
    if ! http_download "$url" "$tarball" 2>/dev/null; then
      url="https://github.com/${REPO}/archive/refs/heads/${VERSION}.tar.gz"
      if ! http_download "$url" "$tarball" 2>/dev/null; then
        warn "下载源码 tarball 失败（已尝试标签与分支 ${VERSION}）。"
        rm -f "$tarball"
        return 1
      fi
    fi
  fi

  mkdir -p "$dest_parent"
  if ! tar -xzf "$tarball" -C "$dest_parent" >&2; then
    warn "解压源码 tarball 失败。"
    rm -f "$tarball"
    return 1
  fi
  rm -f "$tarball"

  local extracted
  extracted="$(find "$dest_parent" -mindepth 1 -maxdepth 2 -name go.mod 2>/dev/null | head -n 1 || true)"
  if [ -z "$extracted" ]; then
    warn "解压源码 tarball 后未找到 go.mod。"
    return 1
  fi
  dirname "$extracted"
}

ensure_git_package() {
  log "尝试通过系统包管理器安装 git……"
  case "$PKG_MGR" in
    apt)
      apt_install --no-install-recommends git
      ;;
    dnf | yum)
      run_root "$PKG_MGR" install -y -q git
      ;;
    zypper)
      run_root zypper --non-interactive install --no-recommends git
      ;;
    pacman)
      run_root pacman -Sy --noconfirm --needed git
      ;;
    apk)
      run_root apk add --no-cache git
      ;;
    *)
      return 1
      ;;
  esac
}

try_git_clone_source() {
  local dest_parent="$1" ref="$2"
  local git_dir="${dest_parent}/git-repo"
  rm -rf "$git_dir"
  local clone_args=(clone --depth 1)
  if [ "$ref" != "main" ]; then
    clone_args+=(--branch "$ref")
  fi
  if git "${clone_args[@]}" "https://github.com/${REPO}.git" "$git_dir" >&2 \
    && [ -f "${git_dir}/go.mod" ] && [ -d "${git_dir}/cmd/ds-panel" ]; then
    printf '%s' "$git_dir"
    return 0
  fi
  rm -rf "$git_dir"
  return 1
}

acquire_remote_source() {
  FETCHED_SRC_DIR=""
  ensure_tmp_dir
  local src_root="${TMP_DIR}/src-remote"
  mkdir -p "$src_root"
  local ref="main"
  if [ -n "$VERSION" ] && [ "$VERSION" != "latest" ]; then
    ref="$VERSION"
  fi

  # 方式一：git 浅克隆（已有 git 时优先尝试）
  if command -v git >/dev/null 2>&1; then
    log "正在通过 git 获取源码（引用：${ref}）……"
    FETCHED_SRC_DIR="$(try_git_clone_source "${src_root}/git1" "$ref" || true)"
    if [ -n "$FETCHED_SRC_DIR" ]; then
      return 0
    fi
    warn "git 克隆失败，改用源码 tarball。"
  else
    log "未检测到 git，优先下载源码 tarball（同时支持 git 与 tarball 两种方式获取源码）。"
  fi

  # 方式二：GitHub 源码 tarball
  local extracted=""
  extracted="$(download_source_archive "${src_root}/tarball" || true)"
  if [ -n "$extracted" ] && [ -f "${extracted}/go.mod" ] && [ -d "${extracted}/cmd/ds-panel" ]; then
    FETCHED_SRC_DIR="$extracted"
    return 0
  fi

  # 兜底：若此前无 git 且 tarball 也失败，安装 git 后再试一次浅克隆
  if ! command -v git >/dev/null 2>&1 && ensure_git_package; then
    log "git 安装完成，重试浅克隆源码……"
    FETCHED_SRC_DIR="$(try_git_clone_source "${src_root}/git2" "$ref" || true)"
    if [ -n "$FETCHED_SRC_DIR" ]; then
      return 0
    fi
  fi

  FETCHED_SRC_DIR=""
  return 1
}

verify_release_signature() {
  local base_url="$1" dir="$2"
  # 自定义仓库和镜像沿用原有 SHA256 校验。
  if [ "$(release_base_url)" != "https://github.com/${DEFAULT_REPO}/releases" ]; then
    [ "$SUBCOMMAND" != upgrade-wizard ] || die "向导升级仅支持官方 Release。"
    return 0
  fi
  if ! command -v openssl >/dev/null 2>&1 ||
     ! openssl pkeyutl -help 2>&1 | grep -w rawin >/dev/null ||
     ! openssl list -signature-algorithms 2>/dev/null | grep -iw ED25519 >/dev/null; then
    [ "$SUBCOMMAND" != upgrade-wizard ] || die "向导升级必须使用支持 Ed25519 验签的 OpenSSL。"
    warn "本机 OpenSSL 不支持 Ed25519 验签，仅通过 HTTPS 下载并校验 SHA256。"
    return 0
  fi

  # 支持验签时，缺失或无效的签名必须中止安装，不能自动回退源码构建。
  http_download "${base_url}/checksums.txt.sig" "$dir/checksums.txt.sig" ||
    die "下载官方 Release 签名 checksums.txt.sig 失败。"
  # Ed25519 SubjectPublicKeyInfo 的 12 字节固定头，后接 32 字节公钥。
  printf '%s\n' '-----BEGIN PUBLIC KEY-----' "MCowBQYDK2VwAyEA${RELEASE_PUBLIC_KEY}" '-----END PUBLIC KEY-----' >"$dir/release.pem" ||
    die "写入发布公钥失败。"
  local signature
  signature="$(tr -d '\r\n' <"$dir/checksums.txt.sig")" || die "读取 Release 签名失败。"
  if ! [[ "$signature" =~ ^[A-Za-z0-9+/]{86}==$ ]] ||
     ! printf '%s' "$signature" | openssl base64 -d -A -out "$dir/signature.bin" ||
     ! openssl pkeyutl -verify -rawin -pubin -inkey "$dir/release.pem" \
         -in "$dir/checksums.txt" -sigfile "$dir/signature.bin" >/dev/null 2>&1; then
    die "官方 Release 的 checksums.txt 未通过 Ed25519 签名校验，已中止安装。"
  fi
  ok "官方 Release 的 checksums.txt 签名校验通过。"
}

acquire_binary_from_release() {
  local out_dir="$1"
  step "下载并校验 DS-Panel Release 二进制"

  local tag ver
  tag="$(resolve_release_tag)"
  if [ -z "$tag" ]; then
    warn "未在 GitHub Releases 找到可用的预编译发行版。"
    return 1
  fi
  ver="${tag#v}"

  ensure_tmp_dir
  local dl_dir="${TMP_DIR}/release"
  rm -rf "$dl_dir"
  mkdir -p "$dl_dir"

  local base_url
  base_url="$(release_base_url)/download/${tag}"
  local checksums_file="${dl_dir}/checksums.txt"
  log "目标版本：${tag}（linux/${ARCH}）"
  if ! http_download "${base_url}/checksums.txt" "$checksums_file"; then
    warn "下载校验文件失败：${base_url}/checksums.txt"
    rm -rf "$dl_dir"
    return 1
  fi

  verify_release_signature "$base_url" "$dl_dir"

  local tarball_name="ds-panel_${ver}_linux_${ARCH}.tar.gz"
  local expected_sha=""
  expected_sha="$(awk -v f="$tarball_name" '
    {
      name=$2
      sub(/^\*/, "", name)
      sub(/^\.\//, "", name)
      if (name == f) { print $1; exit }
    }
  ' "$checksums_file")"

  # 兼容标签带 v 的命名
  if [ -z "$expected_sha" ] && [ "$ver" != "$tag" ]; then
    tarball_name="ds-panel_${tag}_linux_${ARCH}.tar.gz"
    expected_sha="$(awk -v f="$tarball_name" '
      {
        name=$2
        sub(/^\*/, "", name)
        sub(/^\.\//, "", name)
        if (name == f) { print $1; exit }
      }
    ' "$checksums_file")"
  fi

  if [ -z "$expected_sha" ]; then
    warn "checksums.txt 中未找到 ${tarball_name} 的 SHA256 校验条目。"
    rm -rf "$dl_dir"
    return 1
  fi

  local tarball_path="${dl_dir}/${tarball_name}"
  log "正在下载 ${tarball_name} ……"
  if ! http_download "${base_url}/${tarball_name}" "$tarball_path"; then
    warn "下载发行包失败：${base_url}/${tarball_name}"
    rm -rf "$dl_dir"
    return 1
  fi

  local actual_sha
  actual_sha="$(sha256_file "$tarball_path")"
  if [ "$(to_lower "$actual_sha")" != "$(to_lower "$expected_sha")" ]; then
    warn "Release 二进制 SHA256 校验失败（文件：${tarball_name}，期望：${expected_sha}，实际：${actual_sha}）。"
    rm -rf "$dl_dir"
    return 1
  fi
  ok "Release 二进制 SHA256 校验通过。"

  local extract_dir="${dl_dir}/extracted"
  mkdir -p "$extract_dir"
  if ! tar -xzf "$tarball_path" -C "$extract_dir"; then
    warn "解压发行包失败。"
    rm -rf "$dl_dir"
    return 1
  fi

  local found_bin
  found_bin="$(find "$extract_dir" -maxdepth 3 -type f -name 'ds-panel' 2>/dev/null | head -n 1 || true)"
  if [ -z "$found_bin" ]; then
    warn "发行包中未找到 ds-panel 可执行文件。"
    rm -rf "$dl_dir"
    return 1
  fi

  mkdir -p "$out_dir"
  cp "$found_bin" "${out_dir}/ds-panel" || return 1
  chmod 0755 "${out_dir}/ds-panel"

  local lic doc_path
  for lic in LICENSE NOTICE THIRD_PARTY_LICENSES; do
    doc_path="$(find "$extract_dir" -maxdepth 3 -type f -name "$lic" 2>/dev/null | head -n 1 || true)"
    if [ -n "$doc_path" ]; then
      cp "$doc_path" "${out_dir}/${lic}"
    fi
  done
  rm -rf "$dl_dir"
  return 0
}

# ---------------------------------------------------------------- 源码构建工具链（Go / Node.js）

is_musl_system() {
  [ -f /etc/alpine-release ] && return 0
  [ "${OS_ID:-}" = "alpine" ] && return 0
  ldd --version 2>&1 | grep -qi 'musl'
}

extract_toolchain_archive() {
  # $1=tarball, $2=target_dir, $3=strip_components(0 或 1)
  local tarball="$1" target_dir="$2" strip="$3"
  run_root mkdir -p "$TOOLCHAIN_DIR" || return 1
  local staging
  staging="$(run_root mktemp -d "${TOOLCHAIN_DIR}/.tmp-extract.XXXXXX")" || return 1

  if [ "$strip" = "1" ]; then
    if ! run_root tar -xzf "$tarball" -C "$staging" --strip-components=1; then
      run_root rm -rf "$staging"
      return 1
    fi
    run_root rm -rf "$target_dir"
    if ! run_root mv "$staging" "$target_dir"; then
      run_root rm -rf "$staging"
      return 1
    fi
  else
    if ! run_root tar -xzf "$tarball" -C "$staging"; then
      run_root rm -rf "$staging"
      return 1
    fi
    if [ ! -d "${staging}/go" ]; then
      run_root rm -rf "$staging"
      return 1
    fi
    run_root rm -rf "$target_dir"
    if ! run_root mv "${staging}/go" "$target_dir"; then
      run_root rm -rf "$staging"
      return 1
    fi
    run_root rm -rf "$staging"
  fi
  run_root chmod -R a+rX "$target_dir" || return 1
  return 0
}

fetch_go_expected_sha() {
  local tarball_name="$1" tmp_out="$TMP_DIR/go.sha256" sha=""
  if http_download "https://dl.google.com/go/${tarball_name}.sha256" "$tmp_out" 2>/dev/null; then
    sha="$(awk '{print $1; exit}' "$tmp_out")"
  fi
  case "$sha" in
    *[!0-9a-fA-F]*) sha="" ;;
  esac
  if [ "${#sha}" -eq 64 ]; then
    printf '%s' "$sha"
    return 0
  fi

  # 回退解析 go.dev 官方发布 JSON 清单
  local json_file="$TMP_DIR/go-dl-index.json"
  if http_download "https://go.dev/dl/?mode=json" "$json_file" 2>/dev/null \
    || http_download "https://go.dev/dl/?mode=json&include=all" "$json_file" 2>/dev/null; then
    sha="$(tr '}' '\n' <"$json_file" \
      | grep -F "\"filename\": \"${tarball_name}\"" \
      | sed -n 's/.*"sha256"[[:space:]]*:[[:space:]]*"\([0-9a-fA-F]*\)".*/\1/p' | head -n 1)"
    if [ "${#sha}" -eq 64 ]; then
      printf '%s' "$sha"
      return 0
    fi
  fi
  return 1
}

find_usable_go() {
  local min_ver="$1" cand out ver
  local candidates=""
  if command -v go >/dev/null 2>&1; then
    candidates="$(command -v go)"
  fi
  candidates="$candidates /usr/local/go/bin/go /usr/local/bin/go ${TOOLCHAIN_DIR}/go/bin/go"
  for cand in $candidates; do
    [ -x "$cand" ] || continue
    out="$("$cand" version 2>/dev/null || true)"
    ver="$(printf '%s' "$out" | awk '{print $3}' | sed 's/^go//')"
    case "$ver" in
      '' | *[!0-9.]*) continue ;;
    esac
    if version_ge "$ver" "$min_ver"; then
      GO_BIN="$cand"
      return 0
    fi
  done
  return 1
}

ensure_go_toolchain() {
  local req_go="$1"
  req_go="${req_go#go}"
  local dl_ver="$req_go"
  case "$dl_ver" in
    *.*.*) ;;
    *)     dl_ver="${dl_ver}.0" ;;
  esac

  if find_usable_go "$req_go"; then
    local cur_go
    cur_go="$("$GO_BIN" version 2>/dev/null | awk '{print $3}')"
    log "Go 工具链就绪：${GO_BIN}（${cur_go} >= ${req_go}）。"
    return 0
  fi

  ensure_tmp_dir
  local tarball_name="go${dl_ver}.linux-${ARCH}.tar.gz"
  local dl_dir="${TMP_DIR}/go-toolchain"
  mkdir -p "$dl_dir"
  local tarball="${dl_dir}/${tarball_name}"

  step "下载独立 Go 工具链 go${dl_ver}（linux/${ARCH}，不覆盖系统工具链）"
  log "下载地址：https://go.dev/dl/${tarball_name}"
  http_download "https://go.dev/dl/${tarball_name}" "$tarball" \
    || die "下载 Go 工具链失败：https://go.dev/dl/${tarball_name}"

  local expected_sha actual_sha
  expected_sha="$(fetch_go_expected_sha "$tarball_name")" \
    || die "无法获取 Go ${dl_ver} 官方 SHA256 校验值，拒绝使用未校验的工具链。"
  actual_sha="$(sha256_file "$tarball")"
  if [ -z "$expected_sha" ] || [ "$(to_lower "$actual_sha")" != "$(to_lower "$expected_sha")" ]; then
    rm -f "$tarball"
    die "Go 工具链 SHA256 校验失败，已删除安装包并中止（不会使用校验失败的工具链）。" \
      "期望：${expected_sha}" \
      "实际：${actual_sha}"
  fi
  ok "Go 工具链 SHA256 校验通过。"

  extract_toolchain_archive "$tarball" "${TOOLCHAIN_DIR}/go" "0" || die "解压 Go 工具链失败。"
  rm -rf "$dl_dir"
  GO_BIN="${TOOLCHAIN_DIR}/go/bin/go"
  "$GO_BIN" version >/dev/null 2>&1 || die "下载的 Go 工具链无法运行：${GO_BIN}"
  log "独立 Go 工具链已安装到 ${TOOLCHAIN_DIR}/go（未修改系统已有 Go）。"
}

node_version_ok() {
  local v="${1#v}" major minor
  major="${v%%.*}"
  minor="${v#*.}"
  minor="${minor%%.*}"
  case "$major" in '' | *[!0-9]*) return 1 ;; esac
  case "$minor" in '' | *[!0-9]*) return 1 ;; esac
  # 对应 web/ 构建链（vite 8 等）要求：^20.19.0 || >=22.12.0
  if [ "$major" -eq 20 ] && [ "$minor" -ge 19 ]; then return 0; fi
  if [ "$major" -gt 22 ]; then return 0; fi
  if [ "$major" -eq 22 ] && [ "$minor" -ge 12 ]; then return 0; fi
  return 1
}

find_usable_node() {
  local node_bin node_dir npm_ver
  local candidates=""
  if command -v node >/dev/null 2>&1; then
    candidates="$(command -v node)"
  fi
  candidates="$candidates ${TOOLCHAIN_DIR}/node/bin/node"
  for node_bin in $candidates; do
    [ -x "$node_bin" ] || continue
    node_dir="$(dirname "$node_bin")"
    node_version_ok "$("$node_bin" -v 2>/dev/null || true)" || continue
    if PATH="${node_dir}:$PATH" npm --version >/dev/null 2>&1; then
      npm_ver="$(PATH="${node_dir}:$PATH" npm --version 2>/dev/null || true)"
      if [ -n "$npm_ver" ]; then
        NODE_BIN_DIR="$node_dir"
        return 0
      fi
    fi
  done
  return 1
}

ensure_node_toolchain() {
  if find_usable_node; then
    log "Node.js 与 npm 已满足前端构建要求：$("${NODE_BIN_DIR}/node" -v)（目录：${NODE_BIN_DIR}）。"
    return 0
  fi

  ensure_tmp_dir
  local node_arch="x64"
  [ "$ARCH" = "arm64" ] && node_arch="arm64"

  if is_musl_system; then
    step "安装 musl/Alpine 前端构建 Node.js 与 npm"
    log "Alpine/musl 优先通过发行版软件源安装 nodejs 与 npm（官方 glibc Node 二进制在 musl 上无法直接运行）。"
    if run_root apk add --no-cache nodejs npm; then
      if find_usable_node; then
        log "Alpine 软件源 Node.js 可用：$("${NODE_BIN_DIR}/node" -v)。"
        return 0
      fi
      warn "Alpine 软件源的 Node.js 版本不满足前端构建要求，尝试 musl 专用构建包。"
    else
      run_root apk add --no-cache libstdc++ libgcc >/dev/null 2>&1 || true
    fi

    # unofficial-builds 只提供具体版本目录（无 latest-v24.x 别名），通过 index.tab 解析最新 v24 musl 构建
    local musl_index="${TMP_DIR}/node-musl-index.tab"
    local musl_ver musl_base
    http_download "https://unofficial-builds.nodejs.org/download/release/index.tab" "$musl_index" \
      || die "获取 musl Node.js 版本索引失败：https://unofficial-builds.nodejs.org/download/release/index.tab"
    musl_ver="$(awk -F'\t' -v arch="$node_arch" '
      $1 ~ /^v24\.[0-9]+\.[0-9]+$/ && index("," $3 ",", ",linux-" arch "-musl,") > 0 { print $1; exit }
    ' "$musl_index")"
    [ -n "$musl_ver" ] || die "未在 musl Node.js 索引中找到 linux-${node_arch}-musl 的 Node 24 构建。"

    musl_base="https://unofficial-builds.nodejs.org/download/release/${musl_ver}"
    step "下载独立 musl Node.js 工具链 ${musl_ver}（linux/${node_arch}-musl）"
    local sums_file="${TMP_DIR}/node-musl-shasums.txt"
    http_download "${musl_base}/SHASUMS256.txt" "$sums_file" \
      || die "获取 musl Node.js 校验清单失败：${musl_base}/SHASUMS256.txt"
    local tarball_name expected_sha actual_sha tarball
    tarball_name="$(awk -v suf="-linux-${node_arch}-musl.tar.gz" '
      { n=$2; sub(/^\*/, "", n); if (n ~ (suf "$")) { print n; exit } }
    ' "$sums_file")"
    [ -n "$tarball_name" ] || die "musl Node.js 校验清单中未找到 ${node_arch} 构建包。"
    expected_sha="$(awk -v f="$tarball_name" '
      { n=$2; sub(/^\*/, "", n); if (n == f) { print $1; exit } }
    ' "$sums_file")"
    tarball="${TMP_DIR}/${tarball_name}"
    http_download "${musl_base}/${tarball_name}" "$tarball" \
      || die "下载 musl Node.js 失败：${musl_base}/${tarball_name}"
    actual_sha="$(sha256_file "$tarball")"
    if [ -z "$expected_sha" ] || [ "$(to_lower "$actual_sha")" != "$(to_lower "$expected_sha")" ]; then
      rm -f "$tarball"
      die "musl Node.js SHA256 校验失败，已删除安装包并中止。"
    fi
    ok "musl Node.js 工具链 SHA256 校验通过。"
    extract_toolchain_archive "$tarball" "${TOOLCHAIN_DIR}/node" "1" \
      || die "解压 musl Node.js 工具链失败。"
    rm -f "$tarball"
  else
    step "下载独立 Node.js 24 工具链（含 npm，linux/${node_arch}）"
    local dist_base="https://nodejs.org/dist/latest-v24.x"
    local sums_file="${TMP_DIR}/node-shasums.txt"
    http_download "${dist_base}/SHASUMS256.txt" "$sums_file" \
      || die "获取 Node.js 官方校验清单失败：${dist_base}/SHASUMS256.txt"
    local tarball_name expected_sha actual_sha tarball
    tarball_name="$(awk -v suf="-linux-${node_arch}.tar.gz" '
      { n=$2; sub(/^\*/, "", n); if (n ~ (suf "$")) { print n; exit } }
    ' "$sums_file")"
    [ -n "$tarball_name" ] || die "Node.js 官方校验清单中未找到 linux-${node_arch} 构建包。"
    expected_sha="$(awk -v f="$tarball_name" '
      { n=$2; sub(/^\*/, "", n); if (n == f) { print $1; exit } }
    ' "$sums_file")"
    tarball="${TMP_DIR}/${tarball_name}"
    http_download "${dist_base}/${tarball_name}" "$tarball" \
      || die "下载 Node.js 失败：${dist_base}/${tarball_name}"
    actual_sha="$(sha256_file "$tarball")"
    if [ -z "$expected_sha" ] || [ "$(to_lower "$actual_sha")" != "$(to_lower "$expected_sha")" ]; then
      rm -f "$tarball"
      die "Node.js SHA256 校验失败，已删除安装包并中止。"
    fi
    ok "Node.js 工具链 SHA256 校验通过。"
    extract_toolchain_archive "$tarball" "${TOOLCHAIN_DIR}/node" "1" \
      || die "解压 Node.js 工具链失败。"
    rm -f "$tarball"
  fi

  find_usable_node || die "Node.js 或 npm 安装后仍无法正常运行（需要 Node ^20.19.0 或 >=22.12.0）。"
  log "Node.js 工具链已就绪：$("${NODE_BIN_DIR}/node" -v)（目录：${NODE_BIN_DIR}）。"
}

has_frontend_dist() {
  [ -f "$1/web/dist/index.html" ]
}

acquire_binary_from_source() {
  local out_dir="$1"
  step "从源码构建 DS-Panel"

  local src_dir=""
  src_dir="$(find_local_repo_root || true)"
  if [ -z "$src_dir" ]; then
    acquire_remote_source || die "自动获取 DS-Panel 源码失败（git 克隆与源码 tarball 均失败）。" \
      "请检查网络连接，或通过 --source-dir DIR 指定本地源码目录。"
    src_dir="$FETCHED_SRC_DIR"
    log "源码已就绪：${src_dir}"
  else
    log "使用本地源码目录：${src_dir}"
  fi

  local req_go toolchain_go
  req_go="$(awk '$1=="go" && $2 ~ /^[0-9]/{print $2; exit}' "${src_dir}/go.mod" 2>/dev/null || true)"
  toolchain_go="$(awk '$1=="toolchain" && $2 ~ /^go[0-9]/{sub(/^go/,"",$2); print $2; exit}' "${src_dir}/go.mod" 2>/dev/null || true)"
  if [ -n "$toolchain_go" ] && version_ge "$toolchain_go" "${req_go:-0}"; then
    req_go="$toolchain_go"
  fi
  req_go="${req_go:-1.27}"

  ensure_tmp_dir
  ensure_go_toolchain "$req_go"
  local go_bin="$GO_BIN"
  local cur_go
  cur_go="$("$go_bin" version | awk '{print $3}')"
  cur_go="${cur_go#go}"
  log "Go 版本校验通过（${cur_go} >= ${req_go}）。"

  # 仓库已提交预构建的 web/dist 时直接嵌入（go:embed），无需 Node；
  # 缺少 web/dist 或指定 --rebuild-frontend 时自动准备 Node.js 并执行前端构建。
  if ! has_frontend_dist "$src_dir" || is_true "$FORCE_FRONTEND_BUILD"; then
    ensure_node_toolchain
    step "构建前端静态资源（web/dist）"
    (
      cd "${src_dir}/web"
      export PATH="${NODE_BIN_DIR}:${PATH}"
      export npm_config_cache="${TMP_DIR}/npm-cache"
      npm ci --no-audit --no-fund
      npm run build
    ) || die "前端构建失败（npm ci 或 npm run build 出错）。"
    has_frontend_dist "$src_dir" || die "前端构建完成后仍未生成 web/dist/index.html。"
    ok "前端静态资源构建完成。"
  else
    log "源码已包含预构建前端产物 web/dist，本次无需安装 Node.js（可用 --rebuild-frontend 强制重建）。"
  fi

  mkdir -p "$out_dir"
  log "正在编译 ds-panel（CGO_ENABLED=0 go build -trimpath -buildvcs=false）……"
  (
    cd "$src_dir"
    CGO_ENABLED=0 GOTOOLCHAIN=local \
      GOCACHE="${TMP_DIR}/gocache" GOMODCACHE="${TMP_DIR}/gomodcache" GOPATH="${TMP_DIR}/gopath" \
      "$go_bin" build -trimpath -buildvcs=false -o "${out_dir}/ds-panel" ./cmd/ds-panel
  ) || die "Go 编译 ds-panel 失败。"
  chmod 0755 "${out_dir}/ds-panel"
  [ -x "${out_dir}/ds-panel" ] || die "编译完成但未找到可执行文件。"

  local lic
  for lic in LICENSE NOTICE THIRD_PARTY_LICENSES; do
    if [ -f "${src_dir}/${lic}" ]; then
      cp "${src_dir}/${lic}" "${out_dir}/${lic}"
    fi
  done
  ok "源码构建完成。"
}

acquire_native_binary() {
  local out_dir="$1"
  if is_true "$FROM_SOURCE"; then
    acquire_binary_from_source "$out_dir"
    return 0
  fi

  # Release 可用时优先使用预编译二进制
  if acquire_binary_from_release "$out_dir"; then
    return 0
  fi

  # 用户明确指定 --version 时尊重该版本，绝不静默安装其他版本
  if [ "$VERSION_EXPLICIT" = "true" ]; then
    die "指定版本 ${VERSION} 的 Release 下载或校验失败，已中止安装（指定 --version 时不自动回退）。" \
      "请确认该版本已发布完整 Release 产物，或去掉 --version 使用默认回退，或显式附加 --from-source 从该版本源码构建。"
  fi

  if is_true "$NO_SOURCE_FALLBACK"; then
    die "未找到可用的 Release 或 Release 下载/校验失败，且已通过 --no-source-fallback 关闭源码回退。" \
      "如需回退源码构建请去掉 --no-source-fallback（或设 DS_INSTALL_NO_SOURCE_FALLBACK=false）。"
  fi

  if ! is_true "$ASSUME_YES" && has_tty; then
    if [ "$SOURCE_FALLBACK_CONFIRMED" != "true" ]; then
      warn "未找到可用的 Release 或 Release 下载/校验失败。"
      if ! prompt_yes_no "是否回退到源码构建安装？脚本会自动准备 Go/Node 等构建依赖" "y"; then
        die "已按您的选择取消安装。"
      fi
    fi
  else
    warn "未找到可用的 Release 或 Release 下载/校验失败，自动回退到源码构建（--no-source-fallback 可关闭）。"
  fi

  SOURCE_FALLBACK_CONFIRMED="true"
  FROM_SOURCE="true"
  acquire_binary_from_source "$out_dir"
}

maybe_cleanup_toolchain() {
  [ -n "$TOOLCHAIN_DIR" ] && [ -d "$TOOLCHAIN_DIR" ] || return 0
  [ -n "$(find "$TOOLCHAIN_DIR" -mindepth 1 -print -quit 2>/dev/null)" ] || return 0

  local do_clean="$CLEANUP_TOOLCHAIN"
  if [ "$do_clean" = "auto" ]; then
    if ! is_true "$ASSUME_YES" && has_tty; then
      if prompt_yes_no "源码构建完成，是否删除构建工具链目录 ${TOOLCHAIN_DIR} 以释放空间？（不影响已安装程序）" "y"; then
        do_clean="true"
      else
        do_clean="false"
      fi
    else
      # 非交互默认保留工具链，可用 --cleanup-toolchain 或 DS_INSTALL_CLEANUP_TOOLCHAIN=true 开启自动清理
      do_clean="false"
    fi
  fi

  if [ "$do_clean" = "true" ]; then
    log "正在清理构建工具链目录：${TOOLCHAIN_DIR} ……"
    run_root rm -rf "$TOOLCHAIN_DIR"
    ok "构建工具链目录已清理。"
  else
    log "构建工具链已保留在 ${TOOLCHAIN_DIR}（如需清理可在安装时加 --cleanup-toolchain，或卸载时自动清理）。"
  fi
}

# ---------------------------------------------------------------- 原生安装：用户、目录、配置、服务

ensure_service_user() {
  local nologin="/usr/sbin/nologin"
  if [ ! -x "$nologin" ] && [ -x /sbin/nologin ]; then
    nologin="/sbin/nologin"
  elif [ ! -x "$nologin" ]; then
    nologin="/bin/false"
  fi

  if ! getent group "$SERVICE_GROUP" >/dev/null 2>&1; then
    if command -v groupadd >/dev/null 2>&1; then
      run_root groupadd --system "$SERVICE_GROUP"
    elif command -v addgroup >/dev/null 2>&1; then
      run_root addgroup -S "$SERVICE_GROUP"
    else
      die "未找到 groupadd 或 addgroup，无法创建系统组 ${SERVICE_GROUP}。"
    fi
  fi

  if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
    if command -v useradd >/dev/null 2>&1; then
      run_root useradd --system --gid "$SERVICE_GROUP" --home-dir "$DATA_DIR" \
        --no-create-home --shell "$nologin" --comment "DS-Panel service account" "$SERVICE_USER"
    elif command -v adduser >/dev/null 2>&1; then
      run_root adduser -S -D -H -h "$DATA_DIR" -s "$nologin" -G "$SERVICE_GROUP" "$SERVICE_USER"
    else
      die "未找到 useradd 或 adduser，无法创建系统用户 ${SERVICE_USER}。"
    fi
  fi
}

prepare_native_directories() {
  run_root mkdir -p "$INSTALL_DIR" "$BIN_DIR" "$CONFIG_DIR" "$KEY_DIR" "$DATA_DIR"
  # 程序目录本身保持 root 所有且不可被服务用户写入，防止替换 run.sh 等 root 可能执行的脚本；
  # 仅独立子目录 BIN_DIR 供服务用户写入以支持在线原子替换二进制。
  run_root chown root:root "$INSTALL_DIR"
  run_root chmod 0755 "$INSTALL_DIR"
  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$BIN_DIR"
  run_root chmod 0755 "$BIN_DIR"

  run_root chown "root:${SERVICE_GROUP}" "$CONFIG_DIR"
  run_root chmod 0750 "$CONFIG_DIR"

  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$KEY_DIR"
  run_root chmod 0700 "$KEY_DIR"

  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$DATA_DIR"
  run_root chmod 0700 "$DATA_DIR"
}

apply_selinux_label_to_binary() {
  local file="$1"
  if command -v getenforce >/dev/null 2>&1 \
    && [ "$(getenforce 2>/dev/null || true)" = "Enforcing" ] \
    && command -v chcon >/dev/null 2>&1; then
    run_root chcon -t bin_t "$file" 2>/dev/null || true
  fi
}

# 在 root 专用 0700 暂存目录内完成复制/移动、属主、权限与标签设置，再用 mv -fT 原子替换目标；
# mv 替换符号链接本身而不跟随目标，且不在服务用户可写的 BIN_DIR 内做二次 chmod/chown/setcap/chcon。
apply_cap_to_staged_binary() {
  local staged="$1"
  if needs_privileged_port_cap "$ENV_FILE"; then
    if ! command -v setcap >/dev/null 2>&1 && [ "$PKG_MGR" = "apk" ]; then
      run_root apk add --no-cache libcap-setcap >/dev/null 2>&1 || true
    fi
    if command -v setcap >/dev/null 2>&1; then
      run_root setcap 'cap_net_bind_service=+ep' "$staged" 2>/dev/null \
        || warn "未能对 ${BIN_PATH} 设置 cap_net_bind_service（在 systemd 中将由 AmbientCapabilities 提供）。"
    fi
  fi
}

place_binary_in_bin_dir() {
  local src="$1" work_dir staged
  work_dir="$(run_root mktemp -d "${INSTALL_DIR}/.bin-stage.XXXXXX" 2>/dev/null || true)"
  [ -n "$work_dir" ] || die "无法创建程序暂存目录。"
  run_root chown root:root "$work_dir"
  run_root chmod 0700 "$work_dir"
  staged="${work_dir}/ds-panel"
  run_root mv -f "$src" "$staged" 2>/dev/null || run_root cp "$src" "$staged" || { run_root rm -rf "$work_dir"; die "暂存程序文件失败。"; }
  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$staged"
  run_root chmod 0755 "$staged"
  apply_cap_to_staged_binary "$staged"
  apply_selinux_label_to_binary "$staged"
  run_root mv -fT "$staged" "$BIN_PATH" || { run_root rm -rf "$work_dir"; die "写入程序二进制失败。"; }
  run_root rmdir "$work_dir" 2>/dev/null || true
}

install_binary_files() {
  local stage_dir="$1"
  place_binary_in_bin_dir "${stage_dir}/ds-panel"
  local lic
  for lic in LICENSE NOTICE THIRD_PARTY_LICENSES; do
    if [ -f "${stage_dir}/${lic}" ]; then
      run_root install -m 0644 -o root -g root "${stage_dir}/${lic}" "${INSTALL_DIR}/${lic}"
    fi
  done
}

compute_effective_origin_and_proxy() {
  # 与 cmd/ds-panel/main.go 及 internal/http/access.go 规则保持一致，确保服务正常启动：
  # - auto TLS：支持 https://<domain>；无域名时可留空（程序回退到回环 HTTP 并在安装阶段放行直连）
  # - off TLS：无代理时 DS_ORIGIN 必须是回环 http://；有域名时设为 https://<domain> + DS_TRUSTED_PROXY
  local out_origin="" out_proxy="$TRUSTED_PROXY"

  if [ "$TLS_MODE" = "auto" ]; then
    if [ -n "$DOMAIN" ]; then
      local sp
      sp="$(extract_port_from_listen "$HTTPS_LISTEN")"
      if [ "$sp" = "443" ]; then
        out_origin="https://${DOMAIN}"
      else
        out_origin="https://${DOMAIN}:${sp}"
      fi
    fi
  else
    if [ -n "$DOMAIN" ]; then
      out_origin="https://${DOMAIN}"
      if [ -z "$out_proxy" ]; then
        out_proxy="127.0.0.1"
      fi
    elif [ -n "$out_proxy" ]; then
      out_origin="https://localhost"
    else
      # off 且无域名：必须提供回环 HTTP origin，避免 DS_LISTEN=0.0.0.0:port 被 ParseAccess 拒绝
      if [ "$LISTEN_ADDR" = "::1" ] || [ "$LISTEN_ADDR" = "[::1]" ]; then
        out_origin="http://[::1]:${APP_PORT}"
      else
        out_origin="http://127.0.0.1:${APP_PORT}"
      fi
    fi
  fi

  COMPUTED_ORIGIN="$out_origin"
  COMPUTED_PROXY="$out_proxy"
}

is_safe_backup_dir() {
  local dir="$1"
  case "$dir" in
    /*) ;;
    *) return 1 ;;
  esac
  case "$dir" in
    *[!a-zA-Z0-9/._-]* | / | /etc | /usr | /bin | /sbin | /lib | /opt | /var | /var/lib | /tmp) return 1 ;;
  esac
  case "${dir}/" in
    "${DATA_DIR}/"*) return 1 ;;
  esac
  return 0
}

prepare_native_backup_dir() {
  local dir="$1"
  is_safe_backup_dir "$dir" || die "升级备份目录路径不安全：${dir}"
  run_root mkdir -p "$dir"
  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$dir"
  run_root chmod 0700 "$dir"
}

ensure_backup_key_file() {
  local target="$1" sz=""
  if run_root test -f "$target" && ! run_root test -L "$target"; then
    sz="$(run_root stat -c '%s' "$target" 2>/dev/null || true)"
    if [ -n "$sz" ] && [ "$sz" -gt 0 ] 2>/dev/null; then
      run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$target"
      run_root chmod 0400 "$target"
      return 0
    fi
  fi
  ensure_tmp_dir
  local tmp_key="${TMP_DIR}/backup.key"
  ( umask 077; head -c 32 /dev/urandom >"$tmp_key" )
  if [ "$(wc -c <"$tmp_key" | tr -d ' ')" != "32" ]; then
    rm -f "$tmp_key"
    die "生成备份加密密钥失败。"
  fi
  # 先删除目标再安装，避免跟随目录内已有符号链接写入其他位置
  run_root rm -f "$target"
  run_root install -m 0400 -o "$SERVICE_USER" -g "$SERVICE_GROUP" "$tmp_key" "$target"
  rm -f "$tmp_key"
}

effective_upgrade_backup_dir() {
  local dir
  dir="$(read_env_value "$ENV_FILE" "DS_UPGRADE_BACKUP_DIR")"
  dir="${dir%\"}"; dir="${dir#\"}"
  dir="${dir%\'}"; dir="${dir#\'}"
  if ! is_safe_backup_dir "$dir"; then
    dir="$UPGRADE_BACKUP_DIR"
  fi
  printf '%s' "$dir"
}

# 仅在 repair 流程中调用：非破坏地为已有安装补齐在线升级所需的二进制目录、备份密钥与备份目录配置。
# 保留管理员已配置的自定义备份密钥/口令文件；环境文件改为 root:ds-panel 0640，避免 root 执行服务用户可写的脚本内容。
prepare_native_upgrade_support() {
  run_root chown root:root "$INSTALL_DIR"
  run_root chmod 0755 "$INSTALL_DIR"
  if run_root test -L "$BIN_DIR"; then
    run_root rm -f "$BIN_DIR"
  fi
  run_root mkdir -p "$BIN_DIR"
  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$BIN_DIR"
  run_root chmod 0755 "$BIN_DIR"
  if ! run_root test -x "$BIN_PATH" && run_root test -f "$LEGACY_BIN_PATH" && ! run_root test -L "$LEGACY_BIN_PATH"; then
    place_binary_in_bin_dir "$LEGACY_BIN_PATH"
  fi
  if run_root test -L "$LEGACY_BIN_PATH"; then
    run_root rm -f "$LEGACY_BIN_PATH"
  fi

  local key_val pass_val bdir_val sysd_val
  key_val="$(read_env_value "$ENV_FILE" "DS_BACKUP_KEY_FILE")"
  [ -n "$key_val" ] || key_val="$(read_env_value "$ENV_FILE" "BACKUP_KEY_FILE")"
  pass_val="$(read_env_value "$ENV_FILE" "DS_BACKUP_PASSPHRASE_FILE")"
  [ -n "$pass_val" ] || pass_val="$(read_env_value "$ENV_FILE" "BACKUP_PASSPHRASE_FILE")"

  local add_default_key="false"
  if [ -z "$key_val" ] && [ -z "$pass_val" ]; then
    add_default_key="true"
  elif [ "$key_val" = "$BACKUP_KEY_FILE" ]; then
    ensure_backup_key_file "$BACKUP_KEY_FILE"
  fi

  bdir_val="$(effective_upgrade_backup_dir)"
  prepare_native_backup_dir "$bdir_val"
  prepare_native_backup_dir "$UPGRADE_BACKUP_DIR"
  sysd_val="$(read_env_value "$ENV_FILE" "DS_SYSTEMD_SERVICE")"
  [ -n "$sysd_val" ] || sysd_val="ds-panel.service"

  ensure_tmp_dir
  local tmp_env="${TMP_DIR}/ds-panel-upgrade.env" grep_rc=0
  if [ "$add_default_key" = "true" ]; then
    run_root grep -v -E '^[[:space:]]*(DS_BACKUP_KEY_FILE|DS_UPGRADE_BACKUP_DIR|DS_SYSTEMD_SERVICE)=' "$ENV_FILE" >"$tmp_env" || grep_rc=$?
  else
    run_root grep -v -E '^[[:space:]]*(DS_UPGRADE_BACKUP_DIR|DS_SYSTEMD_SERVICE)=' "$ENV_FILE" >"$tmp_env" || grep_rc=$?
  fi
  if [ "$grep_rc" -gt 1 ]; then
    rm -f "$tmp_env"
    die "读取现有环境配置失败，已保留原文件不做覆盖。"
  fi
  if [ "$add_default_key" = "true" ]; then
    printf 'DS_BACKUP_KEY_FILE=%s\n' "$BACKUP_KEY_FILE" >>"$tmp_env"
  fi
  {
    printf 'DS_UPGRADE_BACKUP_DIR=%s\n' "$bdir_val"
    printf 'DS_SYSTEMD_SERVICE=%s\n' "$sysd_val"
  } >>"$tmp_env"
  run_root install -m 0640 -o root -g "$SERVICE_GROUP" "$tmp_env" "$ENV_FILE"
  rm -f "$tmp_env"
}

write_native_env_file() {
  ensure_tmp_dir
  local tmp_env="${TMP_DIR}/ds-panel.env"
  local listen_val db_addr_val
  listen_val="$(format_host_port "$LISTEN_ADDR" "$APP_PORT")"
  db_addr_val="$(format_host_port "$DB_IP" "$DB_PORT")"

  COMPUTED_ORIGIN=""
  COMPUTED_PROXY=""
  compute_effective_origin_and_proxy

  (
    umask 077
    {
      printf '# DS-Panel 服务环境配置（权限 0640，属主 root:%s）\n' "$SERVICE_GROUP"
      printf 'DS_DATA_DIR=%s\n' "$DATA_DIR"
      printf 'DS_KEY_FILE=%s\n' "$KEY_FILE"
      printf 'DS_BACKUP_KEY_FILE=%s\n' "$BACKUP_KEY_FILE"
      printf 'DS_UPGRADE_BACKUP_DIR=%s\n' "$UPGRADE_BACKUP_DIR"
      printf 'DS_SYSTEMD_SERVICE=ds-panel.service\n'
      printf 'DS_LISTEN=%s\n' "$listen_val"
      if [ -n "$COMPUTED_ORIGIN" ]; then
        printf 'DS_ORIGIN=%s\n' "$COMPUTED_ORIGIN"
      fi
      if [ -n "$COMPUTED_PROXY" ]; then
        printf 'DS_TRUSTED_PROXY=%s\n' "$COMPUTED_PROXY"
      fi
      printf 'DS_TLS_MODE=%s\n' "$TLS_MODE"
      if [ "$TLS_MODE" = "auto" ]; then
        printf 'DS_HTTP_LISTEN=%s\n' "$HTTP_LISTEN"
        printf 'DS_HTTPS_LISTEN=%s\n' "$HTTPS_LISTEN"
        if [ -n "$ACME_EMAIL" ]; then
          printf 'DS_ACME_EMAIL=%s\n' "$ACME_EMAIL"
        fi
      fi

      if [ "$DB_EFFECTIVE_MODE" = "bundled" ]; then
        printf 'DS_DB_ADDR=%s\n' "$db_addr_val"
        printf 'DS_DB_NAME=%s\n' "$DB_NAME"
        printf 'DS_DB_SCHEMA=%s\n' "$DB_SCHEMA"
        printf 'DS_DB_USER=%s\n' "$DB_MIGRATION_USER"
        printf 'DS_DB_PASSWORD_FILE=%s\n' "$DB_MIG_PASS_FILE"
        printf 'DS_DB_RUNTIME_USER=%s\n' "$DB_RUNTIME_USER"
        printf 'DS_DB_RUNTIME_PASSWORD_FILE=%s\n' "$DB_RUN_PASS_FILE"
        if [ -n "$DB_TLS_HOST" ]; then
          printf 'DS_DB_TLS_NAME=%s\n' "$DB_TLS_HOST"
        fi
      else
        printf 'DS_EXTERNAL_DB_ADDR=%s\n' "$db_addr_val"
        printf 'DS_EXTERNAL_DB_NAME=%s\n' "$DB_NAME"
        if [ -n "$DB_TLS_HOST" ]; then
          printf 'DS_EXTERNAL_DB_HOST=%s\n' "$DB_TLS_HOST"
        fi
      fi
    } >"$tmp_env"
  )

  run_root install -m 0640 -o root -g "$SERVICE_GROUP" "$tmp_env" "$ENV_FILE"
  rm -f "$tmp_env"
}

write_install_meta() {
  # 仅记录非敏感安装元数据（不含任何密码或密钥），供 repair/uninstall 使用
  ensure_tmp_dir
  local tmp_meta="${TMP_DIR}/install.meta"
  {
    printf 'INSTALL_METHOD=%s\n' "$METHOD"
    printf 'DB_MODE=%s\n' "$DB_MODE"
    printf 'DB_EFFECTIVE_MODE=%s\n' "$DB_EFFECTIVE_MODE"
    printf 'LOCAL_DB_PROVISIONED=%s\n' "$LOCAL_DB_PROVISIONED"
    printf 'LOCAL_PG_PORT=%s\n' "$LOCAL_PG_PORT"
    printf 'DB_NAME=%s\n' "$DB_NAME"
    printf 'DB_SCHEMA=%s\n' "$DB_SCHEMA"
    printf 'DB_MIGRATION_USER=%s\n' "$DB_MIGRATION_USER"
    printf 'DB_RUNTIME_USER=%s\n' "$DB_RUNTIME_USER"
    printf 'SERVICE_MANAGER=%s\n' "$SERVICE_MANAGER"
    printf 'DEPLOY_DIR=%s\n' "${DEPLOY_DIR:-}"
  } >"$tmp_meta"
  run_root install -m 0644 -o root -g root "$tmp_meta" "$META_FILE"
  rm -f "$tmp_meta"
}

needs_privileged_port_cap() {
  local env_src="$1"
  local tls_v http_v https_v listen_v p
  tls_v="$(read_env_value "$env_src" "DS_TLS_MODE")"
  tls_v="${tls_v:-$TLS_MODE}"
  if [ "$tls_v" = "auto" ]; then
    http_v="$(read_env_value "$env_src" "DS_HTTP_LISTEN")"
    https_v="$(read_env_value "$env_src" "DS_HTTPS_LISTEN")"
    http_v="${http_v:-${HTTP_LISTEN:-:80}}"
    https_v="${https_v:-${HTTPS_LISTEN:-:443}}"
    p="$(extract_port_from_listen "$http_v")"
    if valid_port "$p" && [ "$p" -lt 1024 ]; then return 0; fi
    p="$(extract_port_from_listen "$https_v")"
    if valid_port "$p" && [ "$p" -lt 1024 ]; then return 0; fi
    return 1
  fi
  listen_v="$(read_env_value "$env_src" "DS_LISTEN")"
  p="$(extract_port_from_listen "${listen_v:-:${APP_PORT:-8080}}")"
  valid_port "$p" && [ "$p" -lt 1024 ]
}

write_run_script() {
  ensure_tmp_dir
  local tmp_run="${TMP_DIR}/run.sh"
  cat >"$tmp_run" <<'EOF'
#!/usr/bin/env bash
# DS-Panel 前台启动脚本（自动加载 /etc/ds-panel/ds-panel.env 并切换到 ds-panel 用户运行）。
set -euo pipefail

if [ "$(id -un)" = "ds-panel" ]; then
  set -a
  # shellcheck disable=SC1091
  . /etc/ds-panel/ds-panel.env
  set +a
  exec /opt/ds-panel/bin/ds-panel serve "$@"
fi

if command -v runuser >/dev/null 2>&1; then
  exec runuser -u ds-panel -- /opt/ds-panel/run.sh "$@"
elif [ -x /usr/sbin/runuser ]; then
  exec /usr/sbin/runuser -u ds-panel -- /opt/ds-panel/run.sh "$@"
elif command -v su-exec >/dev/null 2>&1; then
  exec su-exec ds-panel /opt/ds-panel/run.sh "$@"
elif command -v sudo >/dev/null 2>&1; then
  exec sudo -u ds-panel -- /opt/ds-panel/run.sh "$@"
else
  if [ "$#" -eq 0 ]; then
    exec su -s /bin/sh ds-panel -c 'exec /opt/ds-panel/run.sh'
  else
    exec su -s /bin/sh ds-panel -c 'exec /opt/ds-panel/run.sh "$@"' -- sh "$@"
  fi
fi
EOF
  run_root install -m 0755 -o root -g root "$tmp_run" "$RUN_SCRIPT"
  rm -f "$tmp_run"
}

write_systemd_unit() {
  local need_cap="false"
  if needs_privileged_port_cap "$ENV_FILE"; then
    need_cap="true"
  fi
  local pg_after="postgresql.service"
  if [ -n "$LOCAL_PG_SERVICE" ] && [ "$LOCAL_PG_SERVICE" != "postgresql" ]; then
    pg_after="${pg_after} ${LOCAL_PG_SERVICE}.service"
  fi

  ensure_tmp_dir
  local tmp_unit="${TMP_DIR}/ds-panel.service"
  {
    printf '[Unit]\n'
    printf 'Description=DS-Panel Self-Hosted Cloud Panel\n'
    printf 'Documentation=https://github.com/%s\n' "$REPO"
    printf 'After=network-online.target %s\n' "$pg_after"
    printf 'Wants=network-online.target\n'
    printf '\n'
    printf '[Service]\n'
    printf 'Type=simple\n'
    printf 'User=%s\n' "$SERVICE_USER"
    printf 'Group=%s\n' "$SERVICE_GROUP"
    printf 'WorkingDirectory=%s\n' "$DATA_DIR"
    printf 'EnvironmentFile=%s\n' "$ENV_FILE"
    printf 'ExecStart=%s serve\n' "$BIN_PATH"
    printf 'Restart=on-failure\n'
    printf 'RestartSec=5\n'
    printf 'NoNewPrivileges=yes\n'
    printf 'PrivateTmp=yes\n'
    printf 'ProtectSystem=strict\n'
    printf 'ProtectHome=yes\n'
    printf 'ReadWritePaths=%s %s %s\n' "$DATA_DIR" "$BIN_DIR" "$(effective_upgrade_backup_dir)"
    printf 'LimitNOFILE=65536\n'
    if [ "$need_cap" = "true" ]; then
      printf 'AmbientCapabilities=CAP_NET_BIND_SERVICE\n'
      printf 'CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n'
    fi
    printf '\n'
    printf '[Install]\n'
    printf 'WantedBy=multi-user.target\n'
  } >"$tmp_unit"

  run_root install -m 0644 -o root -g root "$tmp_unit" "$SYSTEMD_UNIT"
  rm -f "$tmp_unit"
}

write_openrc_service() {
  ensure_tmp_dir
  local tmp_rc="${TMP_DIR}/ds-panel.openrc"
  cat >"$tmp_rc" <<'EOF'
#!/sbin/openrc-run

name="ds-panel"
description="DS-Panel Self-Hosted Cloud Panel"
command="/opt/ds-panel/bin/ds-panel"
command_args="serve"
command_user="ds-panel:ds-panel"
command_background="yes"
pidfile="/run/${RC_SVCNAME}.pid"
directory="/var/lib/ds-panel"
output_log="/var/log/ds-panel/ds-panel.log"
error_log="/var/log/ds-panel/ds-panel.log"

depend() {
	need net
	use postgresql
	after firewall
}

start_pre() {
	checkpath -d -o ds-panel:ds-panel -m 0750 /var/log/ds-panel
	if [ -f /etc/ds-panel/ds-panel.env ]; then
		set -a
		. /etc/ds-panel/ds-panel.env
		set +a
	fi
}
EOF
  run_root mkdir -p "$LOG_DIR"
  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$LOG_DIR"
  run_root chmod 0750 "$LOG_DIR"
  run_root install -m 0755 -o root -g root "$tmp_rc" "$OPENRC_SCRIPT"
  rm -f "$tmp_rc"
}

apply_bind_capabilities() {
  if ! needs_privileged_port_cap "$ENV_FILE"; then
    return 0
  fi
  if ! command -v setcap >/dev/null 2>&1 && [ "$PKG_MGR" = "apk" ]; then
    run_root apk add --no-cache libcap-setcap >/dev/null 2>&1 || true
  fi
  if ! command -v setcap >/dev/null 2>&1; then
    return 0
  fi
  local work_dir staged
  work_dir="$(run_root mktemp -d "${INSTALL_DIR}/.bin-stage.XXXXXX" 2>/dev/null || true)"
  [ -n "$work_dir" ] || return 0
  run_root chown root:root "$work_dir"
  run_root chmod 0700 "$work_dir"
  staged="${work_dir}/ds-panel"
  # 以服务用户身份读取源二进制，避免符号链接竞态导致 root 读取其他文件；setcap 在 root 暂存目录内完成后再原子替换
  if run_root test -f "$BIN_PATH" && run_as_user "$SERVICE_USER" cat "$BIN_PATH" 2>/dev/null | run_root tee "$staged" >/dev/null; then
    run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$staged"
    run_root chmod 0755 "$staged"
    if run_root setcap 'cap_net_bind_service=+ep' "$staged" 2>/dev/null; then
      apply_selinux_label_to_binary "$staged"
      run_root mv -fT "$staged" "$BIN_PATH" || warn "未能替换 ${BIN_PATH} 以应用端口能力。"
    else
      warn "未能对 ${BIN_PATH} 设置 cap_net_bind_service（在 systemd 中将由 AmbientCapabilities 提供）。"
    fi
  fi
  run_root rm -rf "$work_dir" 2>/dev/null || true
}

apply_selinux_contexts() {
  if ! command -v getenforce >/dev/null 2>&1; then
    return 0
  fi
  local mode
  mode="$(getenforce 2>/dev/null || true)"
  if [ "$mode" != "Enforcing" ]; then
    return 0
  fi

  log "检测到 SELinux 为 Enforcing，正在修复文件上下文标签（不关闭 SELinux）……"
  if command -v semanage >/dev/null 2>&1; then
    run_root semanage fcontext -a -t bin_t "${BIN_DIR}(/.*)?" 2>/dev/null \
      || run_root semanage fcontext -m -t bin_t "${BIN_DIR}(/.*)?" 2>/dev/null || true
    run_root semanage fcontext -a -t etc_t "${CONFIG_DIR}(/.*)?" 2>/dev/null \
      || run_root semanage fcontext -m -t etc_t "${CONFIG_DIR}(/.*)?" 2>/dev/null || true
    run_root semanage fcontext -a -t var_lib_t "${DATA_DIR}(/.*)?" 2>/dev/null \
      || run_root semanage fcontext -m -t var_lib_t "${DATA_DIR}(/.*)?" 2>/dev/null || true
  elif command -v chcon >/dev/null 2>&1; then
    run_root chcon -t bin_t "$BIN_DIR" 2>/dev/null || true
  fi

  if command -v restorecon >/dev/null 2>&1; then
    # BIN_DIR 内文件在 root 暂存目录中打标后原子移入，此处仅对目录本身（非递归）执行 restorecon，避免跟随服务用户可替换的符号链接
    run_root restorecon -v "$INSTALL_DIR" "$BIN_DIR" "$RUN_SCRIPT" >/dev/null 2>&1 || true
    run_root restorecon -Rv "$CONFIG_DIR" "$DATA_DIR" >/dev/null 2>&1 || true
    if [ -f "$SYSTEMD_UNIT" ]; then
      run_root restorecon -v "$SYSTEMD_UNIT" >/dev/null 2>&1 || true
    fi
  fi
}

configure_firewall() {
  local fw
  fw="$(detect_firewall)"
  if [ "$fw" = "none" ]; then
    return 0
  fi

  local ports=""
  if [ "$TLS_MODE" = "auto" ]; then
    local hp sp
    hp="$(extract_port_from_listen "$HTTP_LISTEN")"
    sp="$(extract_port_from_listen "$HTTPS_LISTEN")"
    ports="$hp"
    [ "$sp" != "$hp" ] && ports="$ports $sp"
  elif ! is_loopback_addr "$LISTEN_ADDR"; then
    ports="$APP_PORT"
  fi

  [ -n "$ports" ] || return 0

  if is_true "$OPEN_FIREWALL"; then
    log "正在通过 ${fw} 放行端口：${ports} ……"
    local p
    if [ "$fw" = "firewalld" ]; then
      for p in $ports; do
        run_root firewall-cmd --permanent --add-port="${p}/tcp" >/dev/null
      done
      run_root firewall-cmd --reload >/dev/null
    elif [ "$fw" = "ufw" ]; then
      for p in $ports; do
        run_root ufw allow "${p}/tcp" >/dev/null
      done
    fi
    ok "防火墙端口已放行：${ports}。"
  else
    log "检测到防火墙 ${fw} 已启用（未自动放行）。如需对外访问，请手动放行 TCP 端口：${ports}。"
  fi
}

run_native_init_if_tty() {
  INIT_EXECUTED="false"
  # 仅在 stdout 是终端且数据目录为空、密钥未生成时执行 init，绝不重定向或写入日志
  if [ ! -t 1 ]; then
    log "当前标准输出非交互终端，已跳过自动执行 ds-panel init（请安装后在终端手动运行以获取安装码）。"
    return 0
  fi
  if run_root test -e "$KEY_FILE" || [ -n "$(run_root ls -A "$DATA_DIR" 2>/dev/null || true)" ]; then
    warn "数据目录非空或根密钥已存在，跳过 ds-panel init。"
    return 0
  fi

  step "初始化站点并签发一次性安装码"
  printf '%s==================================================================%s\n' "$C_YELLOW" "$C_RESET"
  printf '%s一次性安装码（%s 分钟内有效，仅显示一次，请勿保存或泄露）：%s\n' "$C_BOLD$C_YELLOW" "$CODE_TTL_MINUTES" "$C_RESET"
  run_as_user "$SERVICE_USER" /bin/sh -c 'set -a; . /etc/ds-panel/ds-panel.env; set +a; exec /opt/ds-panel/bin/ds-panel init'
  printf '%s==================================================================%s\n' "$C_YELLOW" "$C_RESET"
  INIT_EXECUTED="true"
}

wait_for_native_health() {
  local check_port="$APP_PORT"
  if [ "$TLS_MODE" = "auto" ]; then
    check_port="$(extract_port_from_listen "$HTTP_LISTEN")"
  fi

  log "等待服务响应健康检查（http://127.0.0.1:${check_port}/healthz）……"
  local attempt=0 code="000" ready_code="000"
  while [ "$attempt" -lt 30 ]; do
    code="$(http_status_code "http://127.0.0.1:${check_port}/healthz")"
    if [ "$code" = "200" ]; then
      ready_code="$(http_status_code "http://127.0.0.1:${check_port}/readyz")"
      if [ "$ready_code" = "200" ] || [ "$ready_code" = "503" ]; then
        ok "服务启动正常（/healthz=${code}，/readyz=${ready_code}）。"
        return 0
      fi
    fi
    attempt=$((attempt + 1))
    sleep 1
  done

  warn "服务在 30 秒内未通过健康检查（/healthz=${code}，/readyz=${ready_code}）。"
  if [ "$SERVICE_MANAGER" = "systemd" ]; then
    warn "请运行 journalctl -u ds-panel -n 50 --no-pager 排查原因。"
  elif [ "$SERVICE_MANAGER" = "openrc" ]; then
    warn "请查看 ${LOG_DIR}/ds-panel.log 排查原因。"
  fi
  return 1
}

check_native_ports() {
  local busy=""
  if [ "$TLS_MODE" = "auto" ]; then
    local hp sp
    hp="$(extract_port_from_listen "$HTTP_LISTEN")"
    sp="$(extract_port_from_listen "$HTTPS_LISTEN")"
    port_in_use "$hp" && busy="HTTP 端口 ${hp}"
    if [ "$sp" != "$hp" ] && port_in_use "$sp"; then
      busy="${busy:+$busy、}HTTPS 端口 ${sp}"
    fi
  else
    port_in_use "$APP_PORT" && busy="应用端口 ${APP_PORT}"
  fi

  if [ -n "$busy" ]; then
    die "端口已被占用：${busy}。" \
      "请停止占用进程，或通过 --port / --http-listen / --https-listen 指定其它端口后重试。"
  fi
}

print_native_summary() {
  local display_ip access_url extra_access=""
  display_ip="$(detect_local_ip)"

  if [ "$TLS_MODE" = "auto" ]; then
    if [ -n "$DOMAIN" ]; then
      local sp
      sp="$(extract_port_from_listen "$HTTPS_LISTEN")"
      if [ "$sp" = "443" ]; then
        access_url="https://${DOMAIN}/install"
      else
        access_url="https://${DOMAIN}:${sp}/install"
      fi
    else
      local hp
      hp="$(extract_port_from_listen "$HTTP_LISTEN")"
      if [ "$hp" = "80" ]; then
        access_url="http://${display_ip}/install"
      else
        access_url="http://${display_ip}:${hp}/install"
      fi
    fi
  elif [ -n "$DOMAIN" ]; then
    access_url="https://${DOMAIN}/install"
    extra_access="反向代理请转发至 http://127.0.0.1:${APP_PORT}，并传递 Host 与 X-Forwarded-Proto: https。"
  elif [ -n "$TRUSTED_PROXY" ]; then
    access_url="https://localhost/install"
    extra_access="请通过已配置的可信 HTTPS 反向代理访问。"
  elif is_loopback_addr "$LISTEN_ADDR"; then
    local loopback="127.0.0.1"
    if [ "$LISTEN_ADDR" = "::1" ] || [ "$LISTEN_ADDR" = "[::1]" ]; then
      loopback="[::1]"
    fi
    access_url="http://${loopback}:${APP_PORT}/install"
    extra_access="远程访问请使用 SSH 隧道：ssh -N -L ${APP_PORT}:${loopback}:${APP_PORT} <用户>@${display_ip}"
  else
    case "$LISTEN_ADDR" in
      0.0.0.0 | :: | '[::]' | '') ;;
      *) display_ip="$LISTEN_ADDR" ;;
    esac
    access_url="http://$(format_host_port "$display_ip" "$APP_PORT")/install"
    # 云主机可能只显示内网地址，同时给出公网入口，不调用外部 IP 查询服务。
    extra_access="公网访问：http://<公网IP>:${APP_PORT}/install（请替换为服务器公网 IP）。安装后请绑定域名并开启 HTTPS。"
  fi

  printf '\n%s==================================================================%s\n' "$C_GREEN" "$C_RESET"
  printf '%sDS-Panel 安装完成！%s\n' "$C_BOLD$C_GREEN" "$C_RESET"
  printf '%s==================================================================%s\n\n' "$C_GREEN" "$C_RESET"

  printf '%s访问地址：%s\n' "$C_BOLD" "$C_RESET"
  printf '  %s\n' "$access_url"
  if [ -n "$extra_access" ]; then
    printf '  %s\n' "$extra_access"
  fi

  printf '\n%s安装向导数据库选项：%s\n' "$C_BOLD" "$C_RESET"
  if [ "$DB_EFFECTIVE_MODE" = "bundled" ]; then
    printf '  请在向导中选择「随包数据库」，无需手动填写数据库账号口令。\n'
  else
    printf '  请在向导中选择「外部数据库」，填写已准备的迁移账号与运行账号凭据。\n'
  fi

  printf '\n%s一次性安装码（有效期 %s 分钟）：%s\n' "$C_BOLD" "$CODE_TTL_MINUTES" "$C_RESET"
  local as_service="sudo -u ${SERVICE_USER} bash -c"
  if ! command -v sudo >/dev/null 2>&1; then
    as_service="su -s /bin/bash ${SERVICE_USER} -c"
  fi
  if [ "$INIT_EXECUTED" = "true" ]; then
    printf '  初始安装码已在上方终端显示。\n'
  else
    printf '  若尚未初始化，请先在交互终端执行以下命令获取安装码：\n'
    printf "    %s 'set -a; . %s; set +a; %s init'\n" "$as_service" "$ENV_FILE" "$BIN_PATH"
  fi
  printf '  已初始化但尚未完成向导时，可在交互终端用 ds-panel reissue-code 获取新安装码（旧码及会话失效）：\n'
  printf "    %s 'set -a; . %s; set +a; %s reissue-code'\n" "$as_service" "$ENV_FILE" "$BIN_PATH"

  printf '\n%s配置文件与目录（口令与密钥不在此回显）：%s\n' "$C_BOLD" "$C_RESET"
  printf '  程序文件：%s\n' "$BIN_PATH"
  printf '  环境配置：%s（0640，属主 root:%s）\n' "$ENV_FILE" "$SERVICE_GROUP"
  printf '  数据目录：%s\n' "$DATA_DIR"
  printf '  根密钥：  %s（init 后生成，请离线备份）\n' "$KEY_FILE"
  printf '  备份密钥：%s（升级加密备份自动使用，请离线备份）\n' "$BACKUP_KEY_FILE"
  printf '  备份目录：%s\n' "$(effective_upgrade_backup_dir)"
  if [ "$DB_EFFECTIVE_MODE" = "bundled" ]; then
    printf '  库凭据：  %s、%s\n' "$DB_MIG_PASS_FILE" "$DB_RUN_PASS_FILE"
  fi

  printf '\n%s常用命令：%s\n' "$C_BOLD" "$C_RESET"
  case "$SERVICE_MANAGER" in
    systemd)
      printf '  查看状态：systemctl status ds-panel\n'
      printf '  查看日志：journalctl -u ds-panel -f\n'
      printf '  重启服务：systemctl restart ds-panel\n'
      ;;
    openrc)
      printf '  查看状态：rc-service ds-panel status\n'
      printf '  查看日志：tail -f %s/ds-panel.log\n' "$LOG_DIR"
      printf '  重启服务：rc-service ds-panel restart\n'
      ;;
    *)
      printf '  前台启动：%s\n' "$RUN_SCRIPT"
      ;;
  esac
  printf '  修复安装：install.sh repair\n'
  printf '  卸载程序：install.sh uninstall（保留数据）或 install.sh uninstall --purge（彻底删除）\n'
  printf '  版本升级：向导完成前可重跑脚本选 3，完成后请通过管理后台升级。\n\n'
}

install_native_mode() {
  require_root_or_sudo
  # 提权后再二次确认是否已存在受限目录中的配置文件
  if run_root test -f "$ENV_FILE"; then
    handle_existing_installation
    return 0
  fi

  # 提前校验外部数据库参数，避免无谓下载/构建
  if [ "$DB_MODE" = "external" ]; then
    resolve_external_db_target
    if [ -n "$DB_ADMIN_USER" ] && [ -z "$DB_ADMIN_PASSWORD" ]; then
      if ! is_true "$ASSUME_YES" && has_tty; then
        DB_ADMIN_PASSWORD="$(prompt_secret "数据库管理员口令（不回显）")"
      fi
      [ -n "$DB_ADMIN_PASSWORD" ] || die "已指定 --db-admin-user，但未提供 --db-admin-password（或环境变量 DS_INSTALL_DB_ADMIN_PASSWORD）。"
    fi
  fi

  check_native_ports
  install_base_deps

  # 先获取或构建二进制（避免无 Release 或 Go 版本不足时提前改动数据库与系统目录）
  ensure_tmp_dir
  local stage_dir="${TMP_DIR}/stage"
  acquire_native_binary "$stage_dir"

  # 依赖下载失败时避免留下会被识别为已安装的程序文件。
  if [ "$DB_MODE" = "local" ]; then
    install_local_postgresql
  fi

  # 准备用户与目录（先创建 ds-panel 用户以便写入 0600 密码文件）
  step "配置系统用户与目录权限"
  ensure_service_user
  prepare_native_directories
  install_binary_files "$stage_dir"

  # 数据库配置
  if [ "$DB_MODE" = "local" ]; then
    provision_local_database
  else
    if [ -n "$DB_ADMIN_USER" ] && [ -n "$DB_ADMIN_PASSWORD" ]; then
      provision_external_database_with_admin
    else
      check_external_database_only
    fi
  fi

  # 写入配置与服务文件
  step "写入服务配置与启动脚本"
  write_native_env_file
  prepare_native_upgrade_support
  write_run_script

  if is_true "$NO_SYSTEMD"; then
    SERVICE_MANAGER="none"
    log "已指定 --no-systemd，跳过系统服务注册；可通过 ${RUN_SCRIPT} 启动服务。"
  elif is_systemd_running; then
    SERVICE_MANAGER="systemd"
    write_systemd_unit
    run_root systemctl daemon-reload
    run_root systemctl enable ds-panel >/dev/null 2>&1 || true
    ok "已注册 systemd 服务（ds-panel.service）。"
  elif is_openrc_running || [ "$PKG_MGR" = "apk" ]; then
    SERVICE_MANAGER="openrc"
    write_openrc_service
    if command -v rc-update >/dev/null 2>&1; then
      run_root rc-update add ds-panel default >/dev/null 2>&1 || true
    fi
    ok "已注册 OpenRC 服务（/etc/init.d/ds-panel）。"
  else
    SERVICE_MANAGER="none"
    warn "未检测到运行中的 systemd 或 OpenRC，已跳过服务注册；可使用 ${RUN_SCRIPT} 启动。"
  fi

  write_install_meta
  apply_bind_capabilities
  apply_selinux_contexts
  configure_firewall

  # 初始化一次性安装码（仅交互终端且数据目录为空时）
  run_native_init_if_tty

  # 启动服务与健康检查
  if is_true "$START_SERVICE" && [ "$SERVICE_MANAGER" != "none" ]; then
    step "启动 DS-Panel 服务"
    if [ "$SERVICE_MANAGER" = "systemd" ]; then
      run_root systemctl restart ds-panel
      wait_for_native_health || true
    elif [ "$SERVICE_MANAGER" = "openrc" ] && is_openrc_running; then
      run_root rc-service ds-panel restart
      wait_for_native_health || true
    fi
  fi

  print_native_summary
  maybe_cleanup_toolchain
}

# ---------------------------------------------------------------- Docker Compose 模式

has_deploy_files() {
  [ -f "$1/docker-compose.yml" ] && [ -f "$1/install.yml" ] && [ -f "$1/prepare.sh" ]
}

install_docker_deps() {
  step "检查并安装 Docker Engine 与 Compose v2"
  local need_docker="false" need_compose="false"

  command -v docker >/dev/null 2>&1 || need_docker="true"
  if [ "$need_docker" = "false" ]; then
    docker compose version >/dev/null 2>&1 || need_compose="true"
  else
    need_compose="true"
  fi

  if [ "$need_docker" = "true" ] || [ "$need_compose" = "true" ]; then
    local pkg_ok="false"
    case "$PKG_MGR" in
      apt)
        apt_update_once
        if apt_install docker.io docker-compose-v2 2>/dev/null \
          || apt_install docker.io docker-compose-plugin 2>/dev/null; then
          pkg_ok="true"
        fi
        ;;
      dnf | yum)
        if run_root "$PKG_MGR" install -y -q docker docker-compose-plugin 2>/dev/null; then
          pkg_ok="true"
        fi
        ;;
      zypper)
        if run_root zypper --non-interactive install docker docker-compose 2>/dev/null; then
          pkg_ok="true"
        fi
        ;;
      pacman)
        if run_root pacman -Sy --noconfirm --needed docker docker-compose 2>/dev/null; then
          pkg_ok="true"
        fi
        ;;
      apk)
        if run_root apk add --no-cache docker docker-cli-compose docker-openrc 2>/dev/null; then
          pkg_ok="true"
        fi
        ;;
    esac

    if [ "$pkg_ok" != "true" ] || ! command -v docker >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
      log "发行版仓库未提供完整的 Docker + Compose v2，尝试使用官方脚本 get.docker.com 安装……"
      ensure_tmp_dir
      local docker_script="${TMP_DIR}/get-docker.sh"
      http_download "https://get.docker.com" "$docker_script" || die "下载 get.docker.com 失败，请手动安装 Docker Engine 和 Compose v2。"
      run_root sh "$docker_script"
    fi
  fi

  if is_systemd_running; then
    run_root systemctl enable docker >/dev/null 2>&1 || true
    run_root systemctl start docker >/dev/null 2>&1 || true
  elif is_openrc_running; then
    run_root rc-update add docker default >/dev/null 2>&1 || true
    run_root rc-service docker start >/dev/null 2>&1 || true
  fi

  run_root docker info >/dev/null 2>&1 || die "Docker 守护进程不可用，请确认 docker 服务已启动。"
  run_root docker compose version >/dev/null 2>&1 || die "未检测到 Docker Compose v2（docker compose 插件）。"
  ok "Docker 与 Compose v2 已就绪。"
}

locate_or_fetch_deploy_dir() {
  if [ -n "$DEPLOY_DIR" ]; then
    [ -d "$DEPLOY_DIR" ] || die "指定的 --deploy-dir 不存在：${DEPLOY_DIR}"
    DEPLOY_DIR="$(cd "$DEPLOY_DIR" && pwd)"
    has_deploy_files "$DEPLOY_DIR" || die "目录缺少 docker-compose.yml / install.yml / prepare.sh：${DEPLOY_DIR}"
    return 0
  fi

  local repo_root=""
  repo_root="$(find_local_repo_root || true)"
  if [ -n "$repo_root" ] && has_deploy_files "${repo_root}/deploy"; then
    DEPLOY_DIR="${repo_root}/deploy"
    return 0
  fi

  if has_deploy_files "${PWD}/deploy"; then
    DEPLOY_DIR="${PWD}/deploy"
    return 0
  fi
  if has_deploy_files "$PWD"; then
    DEPLOY_DIR="$PWD"
    return 0
  fi

  local target_dir="${WORK_DIR:-/opt/ds-panel/src}"
  if [ -d "${target_dir}/deploy" ] && has_deploy_files "${target_dir}/deploy"; then
    DEPLOY_DIR="${target_dir}/deploy"
    return 0
  fi

  log "本地未找到 deploy/ 目录，正在从 GitHub 下载源码包……"
  ensure_tmp_dir
  local extracted
  extracted="$(download_source_archive "${TMP_DIR}/docker-src")" || die "下载源码包失败。"
  run_root mkdir -p "$(dirname "$target_dir")"
  run_root rm -rf "$target_dir"
  run_root mv "$extracted" "$target_dir"
  DEPLOY_DIR="${target_dir}/deploy"
  has_deploy_files "$DEPLOY_DIR" || die "下载的源码包中未找到完整 deploy/ 目录。"
}

install_docker_mode() {
  require_root_or_sudo
  install_base_deps
  install_docker_deps
  locate_or_fetch_deploy_dir

  log "使用 deploy 目录：${DEPLOY_DIR}"

  # 检查已有 Docker 卷（拒绝覆盖已安装站点）
  local data_vol="${DOCKER_PROJECT_NAME}_data"
  if run_root docker volume inspect "$data_vol" >/dev/null 2>&1; then
    warn "检测到已存在的 Docker 数据卷 ${data_vol}。"
    die "为保护已有站点数据，脚本拒绝重新初始化 Docker 卷。" \
      "如需启动已有站点，请在 ${DEPLOY_DIR} 执行：docker compose up -d db app" \
      "如需彻底卸载清理，请执行：install.sh uninstall --purge"
  fi

  # 端口检查
  local busy=""
  if [ "$TLS_MODE" = "auto" ]; then
    local hp sp
    hp="$(extract_port_from_listen "$HTTP_LISTEN")"
    sp="$(extract_port_from_listen "$HTTPS_LISTEN")"
    port_in_use "$hp" && busy="HTTP 端口 ${hp}"
    if [ "$sp" != "$hp" ] && port_in_use "$sp"; then
      busy="${busy:+$busy、}HTTPS 端口 ${sp}"
    fi
  else
    port_in_use "$APP_PORT" && busy="应用端口 ${APP_PORT}"
  fi
  if [ "$PG_PORT" != "$APP_PORT" ] && port_in_use "$PG_PORT"; then
    busy="${busy:+$busy、}数据库端口 ${PG_PORT}"
  fi
  [ -z "$busy" ] || die "端口已被占用：${busy}。"

  COMPUTED_ORIGIN=""
  COMPUTED_PROXY=""
  compute_effective_origin_and_proxy

  # 写入 deploy/.env
  ensure_tmp_dir
  local tmp_dotenv="${TMP_DIR}/compose.env"
  {
    printf 'DS_LISTEN=%s\n' "$(format_host_port "$LISTEN_ADDR" "$APP_PORT")"
    printf 'DS_PG_PORT=%s\n' "$PG_PORT"
    printf 'DS_TLS_MODE=%s\n' "$TLS_MODE"
    printf 'DS_HTTP_LISTEN=%s\n' "$HTTP_LISTEN"
    printf 'DS_HTTPS_LISTEN=%s\n' "$HTTPS_LISTEN"
    printf 'DS_ACME_EMAIL=%s\n' "$ACME_EMAIL"
    if [ -n "$COMPUTED_ORIGIN" ]; then
      printf 'DS_ORIGIN=%s\n' "$COMPUTED_ORIGIN"
    fi
    if [ -n "$COMPUTED_PROXY" ]; then
      printf 'DS_TRUSTED_PROXY=%s\n' "$COMPUTED_PROXY"
    fi
  } >"$tmp_dotenv"
  run_root install -m 0600 -o root -g root "$tmp_dotenv" "${DEPLOY_DIR}/.env"
  rm -f "$tmp_dotenv"

  if ! run_root docker image inspect "$DOCKER_IMAGE" >/dev/null 2>&1; then
    if is_true "$SKIP_BUILD"; then
      die "未找到镜像 ${DOCKER_IMAGE}，且指定了 --skip-build。"
    fi
    step "构建 DS-Panel Docker 镜像"
    (cd "$DEPLOY_DIR" && run_root docker compose build app)
  else
    log "复用已存在的镜像 ${DOCKER_IMAGE}。"
  fi

  if [ -t 1 ]; then
    step "初始化随机数据库凭据并签发一次性安装码"
    printf '%s==================================================================%s\n' "$C_YELLOW" "$C_RESET"
    (cd "$DEPLOY_DIR" && run_root docker compose run --rm --no-deps setup init)
    printf '%s==================================================================%s\n' "$C_YELLOW" "$C_RESET"
    INIT_EXECUTED="true"
  else
    INIT_EXECUTED="false"
    log "当前标准输出非交互终端，跳过 setup init。请在终端运行：cd ${DEPLOY_DIR} && docker compose run --rm --no-deps setup init"
  fi

  if is_true "$START_SERVICE"; then
    step "启动 Docker Compose 服务"
    (cd "$DEPLOY_DIR" && run_root docker compose -f docker-compose.yml -f install.yml up -d db app)
    local attempt=0
    while [ "$attempt" -lt 30 ]; do
      if (cd "$DEPLOY_DIR" && run_root docker compose exec -T app ds-panel health >/dev/null 2>&1); then
        ok "应用容器健康检查通过。"
        break
      fi
      attempt=$((attempt + 1))
      sleep 2
    done
  fi

  run_root mkdir -p "$CONFIG_DIR"
  SERVICE_MANAGER="docker"
  DB_EFFECTIVE_MODE="bundled"
  write_install_meta
  configure_firewall

  local display_ip
  display_ip="$(detect_local_ip)"
  printf '\n%s==================================================================%s\n' "$C_GREEN" "$C_RESET"
  printf '%sDS-Panel（Docker Compose）部署完成！%s\n' "$C_BOLD$C_GREEN" "$C_RESET"
  printf '%s==================================================================%s\n\n' "$C_GREEN" "$C_RESET"
  printf '  部署目录：%s\n' "$DEPLOY_DIR"
  if [ "$TLS_MODE" = "auto" ] && [ -n "$DOMAIN" ]; then
    printf '  访问地址：https://%s/install\n' "$DOMAIN"
  elif is_loopback_addr "$LISTEN_ADDR"; then
    printf '  访问地址：http://127.0.0.1:%s/install\n' "$APP_PORT"
    printf '  远程转发：ssh -N -L %s:127.0.0.1:%s <用户>@%s\n' "$APP_PORT" "$APP_PORT" "$display_ip"
  else
    printf '  访问地址：http://%s:%s/install\n' "$display_ip" "$APP_PORT"
  fi
  if [ "$INIT_EXECUTED" = "true" ]; then
    printf '  重签安装码：cd %s && docker compose run --rm --no-deps setup reissue-code\n' "$DEPLOY_DIR"
  else
    printf '  获取安装码：cd %s && docker compose run --rm --no-deps setup init\n' "$DEPLOY_DIR"
  fi
  printf '  安装完成后请执行：cd %s && docker compose up -d --force-recreate db app\n' "$DEPLOY_DIR"
  printf '  查看日志：cd %s && docker compose logs -f app\n' "$DEPLOY_DIR"
  printf '  卸载程序：install.sh uninstall（保留卷）或 install.sh uninstall --purge（删除卷）\n\n'
}

# ---------------------------------------------------------------- 幂等检测、修复与卸载

detect_existing_native_install() {
  if [ -f "$ENV_FILE" ] || [ -f "$SYSTEMD_UNIT" ] || [ -f "$OPENRC_SCRIPT" ] || [ -x "$BIN_PATH" ] || [ -x "$LEGACY_BIN_PATH" ]; then
    return 0
  fi
  if [ "$(id -u)" -ne 0 ] && command -v sudo >/dev/null 2>&1 && sudo -n test -f "$ENV_FILE" 2>/dev/null; then
    return 0
  fi
  return 1
}

# 与 install.Store 的安装证据保持一致。只接受已初始化、未提交的向导。
check_wizard_state() {
  local data key
  data="$(read_env_value "$ENV_FILE" DS_DATA_DIR)"
  key="$(read_env_value "$ENV_FILE" DS_KEY_FILE)"
  [[ "$data" = /* && "$key" = /* ]] || die "无法从 $ENV_FILE 确认数据及密钥路径。"
  # shellcheck disable=SC2016
  run_root sh -c '
    set -eu
    cd "$1"
    for path in install.lock state/install.lock state/runtime.enc state/install.pending; do
      if [ -e "$path" ] || [ -L "$path" ]; then exit 1; fi
    done
    test ! -L state
    test -f state/bootstrap.guard
    test -s state/bootstrap.json
    test -s "$2"
  ' sh "$data" "$key" || die "无法确认处于未提交的安装向导阶段。已安装站点请使用后台升级，提交中断请先恢复。"
}

wizard_service() {
  case "$SERVICE_MANAGER" in
    systemd) run_root systemctl "$1" ds-panel ;;
    openrc) run_root rc-service ds-panel "$1" ;;
    *) return 1 ;;
  esac
}

wizard_service_active() {
  if [ "$SERVICE_MANAGER" = systemd ]; then
    run_root systemctl is-active --quiet ds-panel
  else
    wizard_service status >/dev/null 2>&1
  fi
}

wait_for_wizard() {
  local listen host port url response attempt=0
  if [ "$(read_env_value "$ENV_FILE" DS_TLS_MODE)" = auto ]; then
    listen="$(read_env_value "$ENV_FILE" DS_HTTP_LISTEN)"
    listen="${listen:-:80}"
  else
    listen="$(read_env_value "$ENV_FILE" DS_LISTEN)"
  fi
  port="$(extract_port_from_listen "$listen")"
  valid_port "$port" || return 1
  host="${listen%:*}"
  case "$host" in
    ''|0.0.0.0) host=127.0.0.1 ;;
    '[::]') host='[::1]' ;;
  esac
  url="http://${host}:${port}"
  while [ "$attempt" -lt 30 ]; do
    if wizard_service_active &&
       [ "$(curl -s --noproxy '*' --max-time 2 -o /dev/null -w '%{http_code}' "$url/healthz")" = 200 ] &&
       response="$(curl -s --noproxy '*' --max-time 2 -w '%{http_code}' "$url/readyz")" &&
       [[ "$response" = *'"reason":"not_installed"'*503 ]]; then
      return 0
    fi
    attempt=$((attempt + 1))
    sleep 1
  done
  return 1
}

# EXIT 同时覆盖命令失败、显式 die 和 INT/TERM。旧文件硬链接保留权限、标签和能力。
finish_wizard_upgrade() {
  trap '' INT TERM HUP
  if [ "$upgrade_committed" != true ]; then
    if [ "$upgrade_replacing" = true ]; then
      if [ "$upgrade_restart" = true ]; then wizard_service stop || warn "停止新版本失败。"; fi
      if ! run_root test "$upgrade_dir/old" -ef "$BIN_PATH" &&
         ! run_root mv -fT "$upgrade_dir/old" "$BIN_PATH"; then
        warn "回滚失败，旧程序保留在 $upgrade_dir/old。"
        return 1
      fi
      warn "已恢复旧程序。"
    fi
    if [ "$upgrade_restart" = true ]; then
      if ! wizard_service start || ! wait_for_wizard; then
        warn "旧服务未通过健康检查，请检查服务日志。"
      fi
    fi
  fi
  run_root rm -rf "$upgrade_dir" || warn "清理升级目录失败：$upgrade_dir"
}

upgrade_wizard() {
  SUBCOMMAND=upgrade-wizard
  require_root_or_sudo
  if [ "${METHOD:-native}" != native ] || [ "$VERSION" != latest ] || is_true "$FROM_SOURCE"; then
    die "向导升级仅支持原生安装和最新正式 Release。"
  fi
  [ "$(release_base_url)" = "https://github.com/${DEFAULT_REPO}/releases" ] ||
    die "向导升级仅支持官方 Release。"
  if ! run_root test -x "$BIN_PATH" || ! run_root test -f "$BIN_PATH" || run_root test -L "$BIN_PATH"; then
    die "未找到标准原生安装程序 $BIN_PATH。"
  fi
  check_wizard_state

  # 固定目录放在 root 管理的安装目录下，同时排斥并发升级。
  upgrade_dir="$INSTALL_DIR/.wizard-upgrade"
  run_root mkdir -m 0700 "$upgrade_dir" || die "无法创建升级目录 $upgrade_dir，请检查是否有升级未结束。"
  upgrade_restart=false
  upgrade_replacing=false
  upgrade_committed=false
  trap 'finish_wizard_upgrade || true; cleanup' EXIT
  trap 'exit 129' HUP

  local current
  current="$(run_as_user "$SERVICE_USER" "$BIN_PATH" version | awk '{print $2}')"
  VERSION="$(resolve_latest_release_tag)"
  [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "未找到最新正式 Release。"
  if [[ "$current" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] && version_ge "${current#v}" "${VERSION#v}"; then
    log "当前版本 $current 已不低于最新正式版 $VERSION，无需升级。"
    return 0
  fi
  ensure_tmp_dir
  acquire_binary_from_release "$TMP_DIR/upgrade" || die "获取正式 Release 失败，未替换程序。"

  check_wizard_state
  if is_systemd_running && [ -f "$SYSTEMD_UNIT" ]; then
    SERVICE_MANAGER=systemd
  elif is_openrc_running && [ -f "$OPENRC_SCRIPT" ]; then
    SERVICE_MANAGER=openrc
  fi
  if wizard_service_active; then
    command -v curl >/dev/null 2>&1 || die "服务健康检查需要 curl。"
    upgrade_restart=true
    wizard_service stop || die "无法停止 DS-Panel。"
  fi
  # 不接管手工启动的进程，也不对仍在运行的程序执行离线替换。
  # shellcheck disable=SC2016
  run_root sh -c '
    for exe in /proc/[0-9]*/exe; do
      if [ "$exe" -ef "$1" ]; then exit 1; fi
    done
  ' sh "$BIN_PATH" || die "请先停止手动运行的 DS-Panel 再重试。"
  check_wizard_state
  run_root ln "$BIN_PATH" "$upgrade_dir/old"
  upgrade_replacing=true
  place_binary_in_bin_dir "$TMP_DIR/upgrade/ds-panel"
  [ "$(run_as_user "$SERVICE_USER" "$BIN_PATH" version | awk '{print $2}')" = "$VERSION" ] ||
    die "新程序版本检查失败。"
  if [ "$upgrade_restart" = true ]; then
    if ! wizard_service start || ! wait_for_wizard; then
      die "新服务启动或向导健康检查失败。"
    fi
  fi
  upgrade_committed=true
  ok "已升级至 $VERSION，保留原服务启停状态。请继续访问 /install，安装码过期或已使用时请执行 reissue-code。"
}

handle_existing_installation() {
  printf '\n'
  warn "检测到本机已安装 DS-Panel："
  if [ -f "$ENV_FILE" ] || ([ "$(id -u)" -ne 0 ] && command -v sudo >/dev/null 2>&1 && sudo -n test -f "$ENV_FILE" 2>/dev/null); then
    printf '  - 配置文件：%s\n' "$ENV_FILE"
  fi
  if [ -x "$BIN_PATH" ] || [ -x "$LEGACY_BIN_PATH" ]; then
    printf '  - 程序文件：%s\n' "$BIN_PATH"
  fi
  [ -f "$SYSTEMD_UNIT" ] && printf '  - 系统服务：%s\n' "$SYSTEMD_UNIT"
  [ -f "$OPENRC_SCRIPT" ] && printf '  - OpenRC：  %s\n' "$OPENRC_SCRIPT"
  printf '\n'
  log "为保护现有数据，安装脚本绝不会重新初始化或覆盖已有配置/数据目录。"
  log "旧版本安装如需启用后台在线升级，请选择「执行修复」或运行：install.sh repair（会迁移配置并重启原本正在运行的服务）。"
  log "完成向导后可通过管理后台在线升级。尚未完成向导时可选 3 或运行 install.sh upgrade-wizard --yes。"

  if ! is_true "$ASSUME_YES" && has_tty; then
    printf '\n请选择后续操作：\n' >/dev/tty
    printf '  1) 退出（默认）\n' >/dev/tty
    printf '  2) 执行修复（重写服务文件、修正权限并重启服务）\n' >/dev/tty
    printf '  3) 升级至最新正式 Release（仅限未完成向导的原生安装，运行中的服务将重启）\n' >/dev/tty
    local choice
    choice="$(prompt_read "请输入选项" "1")"
    if [ "$choice" = "3" ]; then
      upgrade_wizard
      return 0
    elif [ "$choice" = "2" ]; then
      do_repair
      return 0
    fi
  fi
  return 0
}

do_repair() {
  require_root_or_sudo
  if [ "$START_SERVICE" = "auto" ]; then
    if is_true "$NO_SYSTEMD"; then START_SERVICE="false"; else START_SERVICE="true"; fi
  fi
  step "修复 DS-Panel 安装"

  if ! run_root test -f "$ENV_FILE" && ! run_root test -f "$SYSTEMD_UNIT" && ! run_root test -f "$OPENRC_SCRIPT" && ! run_root test -x "$BIN_PATH" && ! run_root test -x "$LEGACY_BIN_PATH"; then
    die "未检测到已安装的原生 DS-Panel（缺少 ${ENV_FILE} 或程序文件）。"
  fi
  run_root test -f "$ENV_FILE" || die "缺少环境配置文件 ${ENV_FILE}，无法自动修复。"
  if ! run_root test -x "$BIN_PATH" && ! run_root test -x "$LEGACY_BIN_PATH"; then
    die "缺少可执行文件 ${BIN_PATH}，请重新安装或恢复程序文件。"
  fi

  local was_running="false"
  if is_systemd_running && run_root systemctl is-active --quiet ds-panel >/dev/null 2>&1; then
    was_running="true"
  elif command -v rc-service >/dev/null 2>&1 && run_root rc-service ds-panel status >/dev/null 2>&1; then
    was_running="true"
  elif ds_panel_process_running; then
    was_running="true"
  fi

  ensure_service_user

  log "正在修正目录与文件权限（不修改数据内容与密钥内容）……"
  run_root mkdir -p "$INSTALL_DIR" "$CONFIG_DIR" "$KEY_DIR" "$DATA_DIR"
  run_root chown root:root "$INSTALL_DIR"
  run_root chmod 0755 "$INSTALL_DIR"
  run_root chown "root:${SERVICE_GROUP}" "$CONFIG_DIR"
  run_root chmod 0750 "$CONFIG_DIR"
  run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$KEY_DIR"
  run_root chmod 0700 "$KEY_DIR"

  local sec_file perm
  for sec_file in "$DB_MIG_PASS_FILE" "$DB_RUN_PASS_FILE" "$KEY_FILE"; do
    if run_root test -f "$sec_file"; then
      run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$sec_file"
      perm="$(run_root stat -c '%a' "$sec_file" 2>/dev/null || printf '')"
      if [ "$perm" != "400" ] && [ "$perm" != "600" ]; then
        run_root chmod 0600 "$sec_file"
      fi
    fi
  done

  run_root chown -R "${SERVICE_USER}:${SERVICE_GROUP}" "$DATA_DIR"
  run_root chmod 0700 "$DATA_DIR"

  prepare_native_upgrade_support

  # 重新生成 run.sh 与服务单元
  write_run_script
  TLS_MODE="$(read_env_value "$ENV_FILE" "DS_TLS_MODE")"
  TLS_MODE="${TLS_MODE:-off}"
  HTTP_LISTEN="$(read_env_value "$ENV_FILE" "DS_HTTP_LISTEN")"
  HTTP_LISTEN="${HTTP_LISTEN:-:80}"
  HTTPS_LISTEN="$(read_env_value "$ENV_FILE" "DS_HTTPS_LISTEN")"
  HTTPS_LISTEN="${HTTPS_LISTEN:-:443}"
  local listen_raw
  listen_raw="$(read_env_value "$ENV_FILE" "DS_LISTEN")"
  APP_PORT="$(extract_port_from_listen "${listen_raw:-127.0.0.1:8080}")"

  find_installed_pg_ge15 || true

  if is_true "$NO_SYSTEMD"; then
    SERVICE_MANAGER="none"
  elif is_systemd_running; then
    SERVICE_MANAGER="systemd"
    write_systemd_unit
    run_root systemctl daemon-reload
    run_root systemctl enable ds-panel >/dev/null 2>&1 || true
  elif is_openrc_running || [ "$PKG_MGR" = "apk" ]; then
    SERVICE_MANAGER="openrc"
    write_openrc_service
    if command -v rc-update >/dev/null 2>&1; then
      run_root rc-update add ds-panel default >/dev/null 2>&1 || true
    fi
  else
    SERVICE_MANAGER="none"
  fi

  apply_bind_capabilities
  apply_selinux_contexts

  if [ "$SERVICE_MANAGER" = "systemd" ]; then
    if is_true "$START_SERVICE" || [ "$was_running" = "true" ]; then
      run_root systemctl restart ds-panel
      wait_for_native_health || true
    fi
  elif [ "$SERVICE_MANAGER" = "openrc" ] && is_openrc_running; then
    if is_true "$START_SERVICE" || [ "$was_running" = "true" ]; then
      run_root rc-service ds-panel restart
      wait_for_native_health || true
    fi
  elif [ "$was_running" = "true" ]; then
    stop_running_ds_panel_processes
    run_root mkdir -p "$LOG_DIR"
    run_root chown "${SERVICE_USER}:${SERVICE_GROUP}" "$LOG_DIR"
    run_root chmod 0750 "$LOG_DIR"
    # shellcheck disable=SC2016
    run_root sh -c 'nohup "$1" </dev/null >>"$2" 2>&1 &' sh "$RUN_SCRIPT" "$LOG_DIR/ds-panel.log"
    wait_for_native_health || true
  fi

  ok "DS-Panel 修复完成。"
}

ds_panel_process_running() {
  local pid_dir pid cmdline
  for pid_dir in /proc/[0-9]*; do
    [ -r "${pid_dir}/cmdline" ] || continue
    pid="${pid_dir#/proc/}"
    [ "$pid" != "$$" ] || continue
    cmdline="$(tr '\0' ' ' <"${pid_dir}/cmdline" 2>/dev/null || true)"
    case "$cmdline" in
      *"${BIN_PATH}"* | *"${LEGACY_BIN_PATH}"*) return 0 ;;
    esac
  done
  return 1
}

stop_running_ds_panel_processes() {
  # 在无 systemd 场景下安全停止运行中的 DS-Panel 进程（含旧路径与新路径）
  local pid cmdline
  for pid_dir in /proc/[0-9]*; do
    [ -r "${pid_dir}/cmdline" ] || continue
    pid="${pid_dir#/proc/}"
    [ "$pid" != "$$" ] || continue
    cmdline="$(tr '\0' ' ' <"${pid_dir}/cmdline" 2>/dev/null || true)"
    case "$cmdline" in
      *"${BIN_PATH}"* | *"${LEGACY_BIN_PATH}"*)
        run_root kill "$pid" 2>/dev/null || true
        ;;
    esac
  done
  sleep 1
  for pid_dir in /proc/[0-9]*; do
    [ -r "${pid_dir}/cmdline" ] || continue
    pid="${pid_dir#/proc/}"
    [ "$pid" != "$$" ] || continue
    cmdline="$(tr '\0' ' ' <"${pid_dir}/cmdline" 2>/dev/null || true)"
    case "$cmdline" in
      *"${BIN_PATH}"* | *"${LEGACY_BIN_PATH}"*)
        run_root kill -9 "$pid" 2>/dev/null || true
        ;;
    esac
  done
}

drop_local_provisioned_db() {
  local db_name="$1" mig_user="$2" run_user="$3"
  valid_pg_ident "$db_name" || return 0
  valid_pg_ident "$mig_user" || return 0
  valid_pg_ident "$run_user" || return 0

  find_installed_pg_ge15 || return 0
  # 若 PG 未运行，尝试仅在已运行状态清理，避免意外改动
  local ver_num
  ver_num="$(pg_psql_as_postgres -d postgres -Atc "SHOW server_version_num;" 2>/dev/null || true)"
  if [ -z "$ver_num" ]; then
    warn "本机 PostgreSQL 未运行，跳过自动删除数据库 ${db_name} 与角色。"
    return 0
  fi

  log "正在删除脚本创建的本机数据库 ${db_name} 及角色 ${mig_user}、${run_user}（不卸载 PostgreSQL）……"
  pg_psql_as_postgres -d postgres >/dev/null 2>&1 <<EOF || true
SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db_name}' AND pid <> pg_backend_pid();
DROP DATABASE IF EXISTS ${db_name};
DROP ROLE IF EXISTS ${run_user};
DROP ROLE IF EXISTS ${mig_user};
EOF
  remove_pg_hba_rules
}

do_uninstall() {
  require_root_or_sudo

  local purge="false"
  if [ "$PURGE_MODE" = "true" ]; then
    purge="true"
  elif [ "$PURGE_MODE" = "false" ]; then
    purge="false"
  elif is_true "$ASSUME_YES"; then
    # --yes 默认保留数据
    purge="false"
  elif has_tty; then
    printf '\n' >/dev/tty
    if ! prompt_yes_no "确认要卸载 DS-Panel 吗？" "n"; then
      log "已取消卸载。"
      return 0
    fi
    if prompt_yes_no "是否同时彻底删除数据目录、配置、根密钥及本机创建的数据库与角色？（危险操作，不可恢复）" "n"; then
      purge="true"
    else
      purge="false"
    fi
  else
    die "非交互卸载请指定 --yes（默认保留数据）或 --yes --purge（彻底删除数据）。"
  fi

  step "卸载 DS-Panel"

  # 读取非敏感安装元数据
  local meta_method="" meta_local_db="false" meta_db_name="ds_panel"
  local meta_mig_user="ds_migration" meta_run_user="ds_runtime" meta_deploy_dir="" meta_pg_port=""
  if run_root test -f "$META_FILE"; then
    meta_method="$(read_env_value "$META_FILE" "INSTALL_METHOD")"
    meta_local_db="$(read_env_value "$META_FILE" "LOCAL_DB_PROVISIONED")"
    meta_pg_port="$(read_env_value "$META_FILE" "LOCAL_PG_PORT")"
    meta_db_name="$(read_env_value "$META_FILE" "DB_NAME")"
    meta_mig_user="$(read_env_value "$META_FILE" "DB_MIGRATION_USER")"
    meta_run_user="$(read_env_value "$META_FILE" "DB_RUNTIME_USER")"
    meta_deploy_dir="$(read_env_value "$META_FILE" "DEPLOY_DIR")"
  fi
  meta_db_name="${meta_db_name:-ds_panel}"
  meta_mig_user="${meta_mig_user:-ds_migration}"
  meta_run_user="${meta_run_user:-ds_runtime}"
  if [ -n "$meta_pg_port" ]; then
    LOCAL_PG_PORT="$meta_pg_port"
  fi

  # Docker 模式清理
  if [ "$meta_method" = "docker" ] && command -v docker >/dev/null 2>&1; then
    if [ -n "$meta_deploy_dir" ] && [ -d "$meta_deploy_dir" ]; then
      if [ "$purge" = "true" ]; then
        (
          cd "$meta_deploy_dir" || exit 0
          run_root docker compose -f docker-compose.yml -f install.yml down -v 2>/dev/null \
            || run_root docker compose down -v 2>/dev/null || true
        )
      else
        (
          cd "$meta_deploy_dir" || exit 0
          run_root docker compose down 2>/dev/null || true
        )
      fi
    fi
  fi

  # 停止并移除 systemd 服务
  if command -v systemctl >/dev/null 2>&1 && is_systemd_running; then
    run_root systemctl stop ds-panel 2>/dev/null || true
    run_root systemctl disable ds-panel 2>/dev/null || true
  fi
  if run_root test -f "$SYSTEMD_UNIT"; then
    run_root rm -f "$SYSTEMD_UNIT"
    if command -v systemctl >/dev/null 2>&1 && is_systemd_running; then
      run_root systemctl daemon-reload 2>/dev/null || true
    fi
  fi

  # 停止并移除 OpenRC 服务
  if command -v rc-service >/dev/null 2>&1 && is_openrc_running; then
    run_root rc-service ds-panel stop 2>/dev/null || true
  fi
  if command -v rc-update >/dev/null 2>&1; then
    run_root rc-update del ds-panel default 2>/dev/null || true
  fi
  run_root rm -f "$OPENRC_SCRIPT"

  # 停止可能以前台方式运行的进程
  stop_running_ds_panel_processes

  # 删除程序目录
  run_root rm -rf "$INSTALL_DIR"
  if [ -n "$TOOLCHAIN_DIR" ] && [ "$TOOLCHAIN_DIR" != "/" ] && [ "$TOOLCHAIN_DIR" != "$INSTALL_DIR" ]; then
    if run_root test -d "$TOOLCHAIN_DIR"; then
      run_root rm -rf "$TOOLCHAIN_DIR"
      log "已清理保留的构建工具链目录：${TOOLCHAIN_DIR}"
    fi
  fi

  if [ "$purge" = "true" ]; then
    if [ "$meta_local_db" = "true" ]; then
      drop_local_provisioned_db "$meta_db_name" "$meta_mig_user" "$meta_run_user"
    fi
    run_root rm -rf "$DATA_DIR" /var/lib/ds-panel-keys "$CONFIG_DIR" "$LOG_DIR" "$UPGRADE_BACKUP_DIR"

    if id -u "$SERVICE_USER" >/dev/null 2>&1; then
      if command -v userdel >/dev/null 2>&1; then
        run_root userdel "$SERVICE_USER" 2>/dev/null || true
      elif command -v deluser >/dev/null 2>&1; then
        run_root deluser "$SERVICE_USER" 2>/dev/null || true
      fi
    fi
    if getent group "$SERVICE_GROUP" >/dev/null 2>&1; then
      if command -v groupdel >/dev/null 2>&1; then
        run_root groupdel "$SERVICE_GROUP" 2>/dev/null || true
      elif command -v delgroup >/dev/null 2>&1; then
        run_root delgroup "$SERVICE_GROUP" 2>/dev/null || true
      fi
    fi

    ok "DS-Panel 及全部数据、配置与本机建库均已彻底清理（PostgreSQL 软件包未卸载）。"
  else
    ok "DS-Panel 程序与系统服务已移除，数据已保留："
    run_root test -d "$DATA_DIR" && printf '  - 数据目录：%s\n' "$DATA_DIR"
    run_root test -d "$CONFIG_DIR" && printf '  - 配置密钥：%s\n' "$CONFIG_DIR"
    run_root test -d "$UPGRADE_BACKUP_DIR" && printf '  - 升级备份：%s\n' "$UPGRADE_BACKUP_DIR"
    if [ "$meta_local_db" = "true" ]; then
      printf '  - 本机数据库：%s（未删除）\n' "$meta_db_name"
    fi
    printf '  如需彻底清除残留数据，请重新运行：install.sh uninstall --purge\n'
  fi
}

# ---------------------------------------------------------------- 交互引导向导

run_interactive_wizard() {
  printf '\n%s==================================================================%s\n' "$C_CYAN" "$C_RESET"
  printf '%sDS-Panel Linux 引导安装向导%s\n' "$C_BOLD$C_CYAN" "$C_RESET"
  printf '系统：%s（%s / %s）\n' "${OS_PRETTY_NAME:-$OS_ID}" "$ARCH" "$PKG_MGR"
  printf '%s==================================================================%s\n\n' "$C_CYAN" "$C_RESET"

  # 1. 安装方式
  if [ "$METHOD_EXPLICIT" != "true" ]; then
    printf '%s1. 选择安装方式：%s\n' "$C_BOLD" "$C_RESET" >/dev/tty
    printf '   1) 原生安装（systemd / OpenRC，推荐）\n' >/dev/tty
    printf '   2) Docker Compose\n' >/dev/tty
    local m_choice
    m_choice="$(prompt_read "请选择" "1")"
    case "$m_choice" in
      2 | docker) METHOD="docker" ;;
      *)          METHOD="native" ;;
    esac
  fi

  # 2. 数据库（仅原生模式）
  if [ "$METHOD" = "native" ] && [ "$DB_MODE_EXPLICIT" != "true" ]; then
    printf '\n%s2. 选择数据库方式：%s\n' "$C_BOLD" "$C_RESET" >/dev/tty
    printf '   1) 自动安装并配置本机 PostgreSQL 15+（推荐，随包模式）\n' >/dev/tty
    printf '   2) 使用已有外部 PostgreSQL\n' >/dev/tty
    local db_choice
    db_choice="$(prompt_read "请选择" "1")"
    case "$db_choice" in
      2 | external) DB_MODE="external" ;;
      *)            DB_MODE="local" ;;
    esac
  fi

  if [ "$METHOD" = "native" ] && [ "$DB_MODE" = "external" ]; then
    if [ -z "$DB_HOST" ]; then
      while true; do
        DB_HOST="$(prompt_read "外部 PostgreSQL 地址（IP 或域名）" "")"
        [ -n "$DB_HOST" ] && break
        printf '数据库地址不能为空。\n' >/dev/tty
      done
    fi
    if [ -z "$DB_PORT" ]; then
      while true; do
        DB_PORT="$(prompt_read "外部 PostgreSQL 端口" "5432")"
        valid_port "$DB_PORT" && break
        printf '端口必须是 1-65535 之间的数字。\n' >/dev/tty
      done
    fi
    if [ -z "$DB_NAME" ]; then
      while true; do
        DB_NAME="$(prompt_read "数据库名" "ds_panel")"
        valid_pg_ident "$DB_NAME" && break
        printf '数据库名只能包含小写字母、数字和下划线且不能以数字开头。\n' >/dev/tty
      done
    fi
    if [ -z "$DB_ADMIN_USER" ]; then
      if prompt_yes_no "是否提供数据库管理员账号由脚本自动建库和隔离角色（走随包模式）？" "n"; then
        DB_ADMIN_USER="$(prompt_read "数据库管理员用户名" "postgres")"
        DB_ADMIN_PASSWORD="$(prompt_secret "数据库管理员口令（不回显）")"
      fi
    fi
  fi

  # 3. 域名与自动 HTTPS
  if [ "$DOMAIN_EXPLICIT" != "true" ]; then
    printf '\n%s3. 站点域名与 HTTPS（可选）：%s\n' "$C_BOLD" "$C_RESET" >/dev/tty
    DOMAIN="$(prompt_read "站点域名（留空跳过，如 panel.example.com）" "")"
  fi

  if [ "$TLS_EXPLICIT" != "true" ]; then
    if [ -n "$DOMAIN" ]; then
      if prompt_yes_no "是否开启内置自动 HTTPS（ACME 自动签发证书，直接监听 80/443）？" "y"; then
        TLS_MODE="auto"
      else
        TLS_MODE="off"
      fi
    else
      if prompt_yes_no "是否开启内置自动 HTTPS（监听 80/443）？" "n"; then
        TLS_MODE="auto"
      else
        TLS_MODE="off"
      fi
    fi
  fi

  if [ "$TLS_MODE" = "auto" ] && [ -z "$ACME_EMAIL" ]; then
    ACME_EMAIL="$(prompt_read "ACME 联系邮箱（可选，建议填写用于证书到期通知）" "")"
  fi

  # 4. 监听端口与地址
  if [ "$TLS_MODE" != "auto" ]; then
    if [ "$PORT_EXPLICIT" != "true" ]; then
      printf '\n%s4. 应用监听配置：%s\n' "$C_BOLD" "$C_RESET" >/dev/tty
      while true; do
        APP_PORT="$(prompt_read "应用监听端口" "8080")"
        valid_port "$APP_PORT" && break
        printf '端口必须是 1-65535 之间的数字。\n' >/dev/tty
      done
    fi
    if [ "$LISTEN_EXPLICIT" != "true" ]; then
      printf '   监听范围：1) 对外开放（0.0.0.0）  2) 仅本机回环（127.0.0.1，推荐配合反向代理或 SSH 转发）\n' >/dev/tty
      local l_default="1"
      [ "$METHOD" = "docker" ] && l_default="2"
      local l_choice
      l_choice="$(prompt_read "请选择" "$l_default")"
      case "$l_choice" in
        2 | 127.0.0.1) LISTEN_ADDR="127.0.0.1" ;;
        *)             LISTEN_ADDR="0.0.0.0" ;;
      esac
    fi
  fi

  # 应用剩余默认值以供摘要显示
  apply_defaults

  # 5. 防火墙询问
  local fw
  fw="$(detect_firewall)"
  if [ "$fw" != "none" ] && [ "$FIREWALL_EXPLICIT" != "true" ]; then
    local fw_ports=""
    if [ "$TLS_MODE" = "auto" ]; then
      fw_ports="$(extract_port_from_listen "$HTTP_LISTEN")/$(extract_port_from_listen "$HTTPS_LISTEN")"
    elif ! is_loopback_addr "$LISTEN_ADDR"; then
      fw_ports="$APP_PORT"
    fi
    if [ -n "$fw_ports" ]; then
      if prompt_yes_no "检测到防火墙 ${fw} 已启用，是否自动放行 TCP 端口（${fw_ports}）？" "y"; then
        OPEN_FIREWALL="true"
      else
        OPEN_FIREWALL="false"
      fi
    fi
  fi

  # 原生模式且未显式指定源码构建时，尽早检查 Release 可用性并提示回退（直接回车即回退）
  RELEASE_INFO_LABEL=""
  if [ "$METHOD" = "native" ] && ! is_true "$FROM_SOURCE" \
    && [ "$VERSION" = "latest" ] && [ "$VERSION_EXPLICIT" != "true" ] \
    && ! is_true "$NO_SOURCE_FALLBACK"; then
    log "正在检查 GitHub Release 预编译包是否可用……"
    if check_release_available; then
      RELEASE_INFO_LABEL="GitHub Release（版本：${RELEASE_CHECK_TAG}）"
    else
      warn "未检测到可用的 GitHub Release 预编译包（仓库可能尚未发布正式 Release）。"
      if prompt_yes_no "直接回车回退到源码构建（自动准备 Go/Node 构建依赖）；输入 n 取消安装。是否回退？" "y"; then
        SOURCE_FALLBACK_CONFIRMED="true"
        FROM_SOURCE="true"
      else
        log "已取消安装。发布正式 Release 后可直接重试，或用 --version 指定已发布版本。"
        exit 0
      fi
    fi
  fi

  # 6. 确认摘要（绝不显示任何口令）
  printf '\n%s------------------ 安装配置摘要 ------------------%s\n' "$C_CYAN" "$C_RESET" >/dev/tty
  printf '  系统环境：%s（%s）\n' "${OS_PRETTY_NAME:-$OS_ID}" "$ARCH" >/dev/tty
  printf '  安装方式：%s\n' "$METHOD" >/dev/tty
  if is_true "$FROM_SOURCE"; then
    if [ "$SOURCE_FALLBACK_CONFIRMED" = "true" ]; then
      printf '  程序来源：源码构建（Release 不可用，已确认回退；自动准备构建依赖）\n' >/dev/tty
    else
      printf '  程序来源：源码构建（自动准备 Go/Node 构建依赖，目录：%s）\n' "${SOURCE_DIR:-自动获取}" >/dev/tty
    fi
  elif [ -n "$RELEASE_INFO_LABEL" ]; then
    printf '  程序来源：%s\n' "$RELEASE_INFO_LABEL" >/dev/tty
  else
    printf '  程序来源：GitHub Release（版本：%s）\n' "$VERSION" >/dev/tty
  fi
  if [ "$METHOD" = "native" ]; then
    if [ "$DB_MODE" = "local" ]; then
      printf '  数据库：  本机自动安装 PostgreSQL 15+（库：%s，随包模式）\n' "$DB_NAME" >/dev/tty
    elif [ -n "$DB_ADMIN_USER" ]; then
      printf '  数据库：  外部 PostgreSQL %s:%s/%s（管理员代建库，随包模式）\n' "$DB_HOST" "$DB_PORT" "$DB_NAME" >/dev/tty
    else
      printf '  数据库：  外部 PostgreSQL %s:%s/%s（外部模式，向导填凭据）\n' "$DB_HOST" "$DB_PORT" "$DB_NAME" >/dev/tty
    fi
  else
    printf '  数据库：  Docker Compose 内置 PostgreSQL 17（主机端口 %s）\n' "$PG_PORT" >/dev/tty
  fi
  if [ "$TLS_MODE" = "auto" ]; then
    printf '  网络/TLS：自动 HTTPS（HTTP %s，HTTPS %s，域名：%s）\n' "$HTTP_LISTEN" "$HTTPS_LISTEN" "${DOMAIN:-未指定}" >/dev/tty
  else
    printf '  网络/TLS：HTTP %s:%s（TLS=off，域名：%s）\n' "$LISTEN_ADDR" "$APP_PORT" "${DOMAIN:-未指定}" >/dev/tty
  fi
  if [ "$fw" != "none" ]; then
    printf '  防火墙：  %s（自动放行：%s）\n' "$fw" "$OPEN_FIREWALL" >/dev/tty
  fi
  printf '%s--------------------------------------------------%s\n' "$C_CYAN" "$C_RESET" >/dev/tty

  if ! prompt_yes_no "确认以上配置并开始安装？" "y"; then
    log "已取消安装。"
    exit 0
  fi
}

# ---------------------------------------------------------------- 主流程

main() {
  init_colors
  parse_args "$@"
  detect_os_and_arch

  case "$SUBCOMMAND" in
    uninstall)
      do_uninstall
      return 0
      ;;
    upgrade-wizard)
      is_true "$ASSUME_YES" || die "请使用 upgrade-wizard --yes，或重跑脚本选择 3。"
      upgrade_wizard
      return 0
      ;;
    repair)
      if ! is_true "$ASSUME_YES" && ! has_tty; then
        die "未检测到交互终端（/dev/tty 不可用）。请添加 --yes 参数执行非交互修复。"
      fi
      if [ "$START_SERVICE" = "auto" ]; then
        if is_true "$NO_SYSTEMD"; then START_SERVICE="false"; else START_SERVICE="true"; fi
      fi
      do_repair
      return 0
      ;;
    install)
      ;;
    *)
      die "未知子命令：$SUBCOMMAND"
      ;;
  esac

  # 原生模式幂等检测（若已安装，绝不覆盖数据或重新初始化）
  if [ "${METHOD:-native}" = "native" ] && detect_existing_native_install; then
    handle_existing_installation
    return 0
  fi

  if is_true "$ASSUME_YES"; then
    apply_defaults
    if [ "$OPEN_FIREWALL" = "auto" ]; then
      OPEN_FIREWALL="false"
    fi
  else
    if ! has_tty; then
      die "未检测到交互终端（/dev/tty 不可用）。" \
        "请使用 --yes / -y 参数以非交互模式运行，例如：" \
        "  bash scripts/install.sh --yes --method native --db local" \
        "使用 --help 查看全部非交互参数与 DS_INSTALL_* 环境变量。"
    fi
    run_interactive_wizard
  fi

  if [ "$METHOD" = "docker" ]; then
    install_docker_mode
  else
    install_native_mode
  fi
}

if [ "${DS_INSTALL_LIB_ONLY:-false}" != "true" ]; then
  main "$@"
fi

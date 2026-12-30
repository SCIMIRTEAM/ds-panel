#!/usr/bin/env bash
# DS-Panel Linux 一键安装脚本。
#
# 目标：在已满足先决条件的 Linux 主机上，一次启动完整的 DS-Panel 服务
# （PostgreSQL 17 + 应用），并准备浏览器安装向导。
#
# 边界（与 docs/PLAN.md 1.3 一致）：
#   * 不静默安装系统软件、不开放防火墙、不申请域名、不接管已有数据库；
#   * 不回显、不记录、不转发任何密钥或安装码；
#   * 已有安装时拒绝重新初始化，只给出提示。
#
# 依赖：bash、Docker Engine、Docker Compose v2（docker compose 子命令）。
set -euo pipefail

readonly PROJECT_NAME="ds-panel"
readonly IMAGE="ds-panel:local"
readonly APP_PORT_DEFAULT="8080"
readonly PG_PORT_DEFAULT="55432"
readonly CODE_TTL_MINUTES="15"

APP_PORT=""
PG_PORT=""
DEPLOY_DIR=""
WORK_DIR=""
SKIP_BUILD="false"
TLS_MODE="${DS_TLS_MODE:-}"
ACME_EMAIL="${DS_ACME_EMAIL:-}"
HTTP_LISTEN="${DS_HTTP_LISTEN:-}"
HTTPS_LISTEN="${DS_HTTPS_LISTEN:-}"

# ---------------------------------------------------------------- 输出工具

log() { printf '[ds-panel] %s\n' "$*"; }
warn() { printf '[ds-panel] 警告：%s\n' "$*" >&2; }
die() {
  printf '[ds-panel] 错误：%s\n' "$1" >&2
  shift || true
  for line in "$@"; do
    printf '        %s\n' "$line" >&2
  done
  exit 1
}

usage() {
  cat <<'EOF'
用法：scripts/install.sh [选项]

在 Linux 上用 Docker Compose 启动 DS-Panel（数据库 + 应用），并准备浏览器安装向导。
脚本不会安装系统软件，也不会打印任何密钥或安装码。

选项：
  --app-port PORT      应用监听端口（默认 8080，仅绑定 127.0.0.1）
  --pg-port PORT       PostgreSQL 主机端口（默认 55432，仅绑定 127.0.0.1）
  --tls-mode MODE      TLS 模式：off（默认，反向代理/仅 HTTP）或 auto（自动 HTTPS）
  --acme-email EMAIL   ACME 账号邮箱（自动 HTTPS 模式建议填写）
  --http-listen ADDR   自动 HTTPS 的 HTTP 监听地址（默认 :80，用于 HTTP-01 与挑战跳转）
  --https-listen ADDR  自动 HTTPS 的 HTTPS 监听地址（默认 :443）
  --deploy-dir DIR     直接指定已存在的 deploy/ 目录
  --work-dir DIR       需要下载发行包时的工作目录（默认 ./ds-panel）
  --skip-build         复用已存在的 ds-panel:local 镜像，不重新构建
  -h, --help           显示本帮助并退出

环境变量：
  DS_PANEL_REPO            需要下载源码时使用的仓库地址（占位，由部署者提供）
  DS_PANEL_REF             对应的分支或标签（占位，默认 main）
  DS_PANEL_ARCHIVE_URL     或者直接给出发行包 tar.gz 地址（占位）
  DS_PANEL_ARCHIVE_SHA256  发行包 tar.gz 的 SHA-256（给出地址时建议同时提供）
  DS_TLS_MODE / DS_ACME_EMAIL / DS_HTTP_LISTEN / DS_HTTPS_LISTEN  同名命令行参数的等价环境变量

示例：
  scripts/install.sh
  scripts/install.sh --app-port 9090 --pg-port 55433
  scripts/install.sh --tls-mode auto --acme-email admin@example.com
  DS_PANEL_REPO=<仓库地址> DS_PANEL_REF=<标签> scripts/install.sh

安装完成后请打开 http://127.0.0.1:8080/install 并在 15 分钟内提交安装码。
EOF
}

# ---------------------------------------------------------------- 参数解析

valid_port() {
  case "$1" in
    '' | *[!0-9]*) return 1 ;;
  esac
  if [ "$1" -lt 1 ] || [ "$1" -gt 65535 ]; then
    return 1
  fi
  return 0
}

parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --app-port)
        [ "$#" -ge 2 ] || die "--app-port 需要一个端口值"
        APP_PORT="$2"
        shift 2
        ;;
      --pg-port)
        [ "$#" -ge 2 ] || die "--pg-port 需要一个端口值"
        PG_PORT="$2"
        shift 2
        ;;
      --tls-mode)
        [ "$#" -ge 2 ] || die "--tls-mode 需要 off 或 auto"
        TLS_MODE="$2"
        shift 2
        ;;
      --acme-email)
        [ "$#" -ge 2 ] || die "--acme-email 需要一个邮箱地址"
        ACME_EMAIL="$2"
        shift 2
        ;;
      --http-listen)
        [ "$#" -ge 2 ] || die "--http-listen 需要一个监听地址"
        HTTP_LISTEN="$2"
        shift 2
        ;;
      --https-listen)
        [ "$#" -ge 2 ] || die "--https-listen 需要一个监听地址"
        HTTPS_LISTEN="$2"
        shift 2
        ;;
      --deploy-dir)
        [ "$#" -ge 2 ] || die "--deploy-dir 需要一个目录"
        DEPLOY_DIR="$2"
        shift 2
        ;;
      --work-dir)
        [ "$#" -ge 2 ] || die "--work-dir 需要一个目录"
        WORK_DIR="$2"
        shift 2
        ;;
      --skip-build)
        SKIP_BUILD="true"
        shift
        ;;
      -h | --help)
        usage
        exit 0
        ;;
      *)
        usage >&2
        die "未知参数：$1"
        ;;
    esac
  done

  if [ -n "$APP_PORT" ] && ! valid_port "$APP_PORT"; then
    die "--app-port 必须是 1-65535 之间的数字，收到：$APP_PORT"
  fi
  if [ -n "$PG_PORT" ] && ! valid_port "$PG_PORT"; then
    die "--pg-port 必须是 1-65535 之间的数字，收到：$PG_PORT"
  fi
  if [ -n "$TLS_MODE" ] && [ "$TLS_MODE" != "off" ] && [ "$TLS_MODE" != "auto" ]; then
    die "--tls-mode 只能是 off 或 auto，收到：$TLS_MODE"
  fi
}

# ---------------------------------------------------------------- 先决条件

require_linux() {
  local kernel
  kernel="$(uname -s)"
  [ "$kernel" = "Linux" ] || die "本脚本只支持 Linux（当前：${kernel}）。" \
    "Windows 请使用 scripts/install.ps1；其它系统请参考 deploy/README.md 的原生版说明。"
}

require_docker() {
  command -v docker >/dev/null 2>&1 || die "未找到 docker 命令。" \
    "请先按 Docker 官方文档安装 Docker Engine，再重新运行本脚本。" \
    "本脚本不会自动安装系统软件。"
  if ! docker info >/dev/null 2>&1; then
    die "Docker 守护进程不可用。" \
      "请确认服务已启动，并且当前账号可以访问 Docker（通常需要加入 docker 组后重新登录）。"
  fi
}

require_compose_v2() {
  local version major
  if ! version="$(docker compose version --short 2>/dev/null)"; then
    die "未找到 Docker Compose v2（docker compose 子命令）。" \
      "请安装 Compose v2 插件；本项目不使用已停止维护的 docker-compose v1。"
  fi
  major="${version%%.*}"
  major="${major#v}"
  case "$major" in
    '' | *[!0-9]*)
      warn "无法解析 Compose 版本：${version}，继续执行。"
      ;;
    *)
      if [ "$major" -lt 2 ]; then
        die "需要 Docker Compose v2，当前版本为 ${version}。"
      fi
      ;;
  esac
  log "Docker Compose 版本：${version}"
}

# ---------------------------------------------------------------- 端口检查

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
    return 0
  fi
  return 1
}

read_env_value() {
  # 从 deploy/.env 读取单个键的值；只做文本截取，不执行文件内容。
  local file="$1" key="$2" line
  [ -f "$file" ] || return 0
  line="$(grep -E "^[[:space:]]*${key}=" "$file" | tr -d '\r' | tail -n 1 || true)"
  [ -n "$line" ] || return 0
  printf '%s' "${line#*=}"
}

resolve_ports() {
  local env_file="$DEPLOY_DIR/.env"
  local raw
  if [ -z "$APP_PORT" ]; then
    raw="$(read_env_value "$env_file" "DS_LISTEN")"
    raw="${raw##*:}"
    if valid_port "$raw"; then
      APP_PORT="$raw"
    else
      APP_PORT="$APP_PORT_DEFAULT"
    fi
  fi
  if [ -z "$PG_PORT" ]; then
    raw="$(read_env_value "$env_file" "DS_PG_PORT")"
    if valid_port "$raw"; then
      PG_PORT="$raw"
    else
      PG_PORT="$PG_PORT_DEFAULT"
    fi
  fi

  # 显式导出，保证端口检查与实际启动使用同一组值（shell 环境优先于 .env）。
  export DS_LISTEN="127.0.0.1:${APP_PORT}"
  export DS_PG_PORT="$PG_PORT"

  if [ -z "$TLS_MODE" ]; then
    TLS_MODE="$(read_env_value "$env_file" "DS_TLS_MODE")"
  fi
  TLS_MODE="${TLS_MODE:-off}"
  if [ "$TLS_MODE" != "off" ] && [ "$TLS_MODE" != "auto" ]; then
    die "DS_TLS_MODE 只能是 off 或 auto，收到：$TLS_MODE"
  fi
  if [ -z "$HTTP_LISTEN" ]; then
    HTTP_LISTEN="$(read_env_value "$env_file" "DS_HTTP_LISTEN")"
  fi
  HTTP_LISTEN="${HTTP_LISTEN:-:80}"
  if [ -z "$HTTPS_LISTEN" ]; then
    HTTPS_LISTEN="$(read_env_value "$env_file" "DS_HTTPS_LISTEN")"
  fi
  HTTPS_LISTEN="${HTTPS_LISTEN:-:443}"

  local http_port https_port
  http_port="${HTTP_LISTEN##*:}"
  https_port="${HTTPS_LISTEN##*:}"
  if [ "$TLS_MODE" = "auto" ]; then
    valid_port "$http_port" || die "--http-listen 端口无效：$HTTP_LISTEN"
    valid_port "$https_port" || die "--https-listen 端口无效：$HTTPS_LISTEN"
  fi
  export DS_TLS_MODE="$TLS_MODE"
  export DS_HTTP_LISTEN="$HTTP_LISTEN"
  export DS_HTTPS_LISTEN="$HTTPS_LISTEN"
  if [ -n "$ACME_EMAIL" ]; then
    export DS_ACME_EMAIL="$ACME_EMAIL"
  fi
}

check_ports() {
  local busy=""
  local http_port="${DS_HTTP_LISTEN##*:}" https_port="${DS_HTTPS_LISTEN##*:}"
  if [ "$DS_TLS_MODE" = "auto" ]; then
    if port_in_use "$http_port"; then busy="HTTP 端口 ${http_port}"; fi
    if [ "$https_port" != "$http_port" ] && port_in_use "$https_port"; then busy="${busy:+$busy、}HTTPS 端口 ${https_port}"; fi
  fi
  if [ "$APP_PORT" != "$http_port" ] || [ "$DS_TLS_MODE" != "auto" ]; then
    if port_in_use "$APP_PORT"; then
      busy="${busy:+$busy、}应用端口 ${APP_PORT}"
    fi
  fi
  if [ "$PG_PORT" != "$APP_PORT" ]; then
    if port_in_use "$PG_PORT"; then
      busy="${busy:+$busy、}数据库端口 ${PG_PORT}"
    fi
  fi
  if [ -n "$busy" ]; then
    die "端口被占用：${busy}" \
      "请停止占用进程，或使用 --app-port / --pg-port / --http-listen / --https-listen 改用其它端口后重试。" \
      "已有 DS-Panel 安装请改用 docker compose up -d db app，不要重新初始化。"
  fi
  if [ "$DS_TLS_MODE" = "auto" ]; then
    log "端口检查通过：HTTP ${DS_HTTP_LISTEN}、HTTPS ${DS_HTTPS_LISTEN}、数据库 127.0.0.1:${PG_PORT}。"
    if [ "$http_port" -lt 1024 ] || [ "$https_port" -lt 1024 ]; then
      warn "绑定 1024 以下端口需要容器具备 CAP_NET_BIND_SERVICE，详见 deploy/README.md「绑定域名与 HTTPS」。"
    fi
  else
    log "端口检查通过：应用 ${APP_PORT}、数据库 ${PG_PORT}（均仅绑定 127.0.0.1）。"
  fi
}

# ---------------------------------------------------------------- deploy 目录

script_dir() {
  cd "$(dirname "${BASH_SOURCE[0]}")" && pwd
}

has_deploy_files() {
  [ -f "$1/docker-compose.yml" ] && [ -f "$1/install.yml" ] && [ -f "$1/prepare.sh" ]
}

fetch_release() {
  local repo="${DS_PANEL_REPO:-}"
  local ref="${DS_PANEL_REF:-main}"
  local archive="${DS_PANEL_ARCHIVE_URL:-}"
  local sha="${DS_PANEL_ARCHIVE_SHA256:-}"
  local target="${WORK_DIR:-$PWD/ds-panel}"
  local parent digest found

  if [ -z "$repo" ] && [ -z "$archive" ]; then
    die "未找到 deploy/ 目录，也没有可用的发行包地址。" \
      "请在包含 deploy/ 的源码目录中运行本脚本，或使用 --deploy-dir 指定目录，" \
      "或设置 DS_PANEL_REPO / DS_PANEL_REF（或 DS_PANEL_ARCHIVE_URL）后再运行。" \
      "脚本不会写死任何仓库地址。"
  fi

  if [ -e "$target" ] && [ -n "$(ls -A "$target" 2>/dev/null || true)" ]; then
    die "工作目录已存在且非空：${target}" \
      "请改用 --work-dir 指定空目录，或直接用 --deploy-dir 指向已有的 deploy/ 目录。"
  fi

  parent="$(dirname "$target")"
  mkdir -p "$parent"

  if [ -n "$archive" ]; then
    command -v tar >/dev/null 2>&1 || die "需要 tar 才能解压发行包。"
    if command -v curl >/dev/null 2>&1; then
      curl -fsSL "$archive" -o "${target}.tar.gz" || die "下载发行包失败：${archive}"
    elif command -v wget >/dev/null 2>&1; then
      wget -qO "${target}.tar.gz" "$archive" || die "下载发行包失败：${archive}"
    else
      die "需要 curl 或 wget 才能下载发行包。"
    fi
    if [ -n "$sha" ]; then
      command -v sha256sum >/dev/null 2>&1 || die "需要 sha256sum 才能校验发行包。"
      digest="$(sha256sum "${target}.tar.gz" | awk '{print $1}')"
      if [ "$digest" != "$sha" ]; then
        rm -f "${target}.tar.gz"
        die "发行包校验失败：期望 ${sha}，实际 ${digest}"
      fi
      log "发行包 SHA-256 校验通过。"
    else
      warn "未提供 DS_PANEL_ARCHIVE_SHA256，跳过发行包校验。"
    fi
    tar -xzf "${target}.tar.gz" -C "$parent"
    rm -f "${target}.tar.gz"
    found="$(find "$parent" -maxdepth 3 -type d -name deploy 2>/dev/null | head -n 1 || true)"
    [ -n "$found" ] || die "发行包中未找到 deploy/ 目录。"
    DEPLOY_DIR="$(cd "$found" && pwd)"
    return 0
  fi

  command -v git >/dev/null 2>&1 || die "需要 git 才能按 DS_PANEL_REPO 获取源码。"
  log "正在获取源码（ref：${ref}）……"
  if [ -n "$ref" ] && [ "$ref" != "main" ]; then
    git clone --depth 1 --branch "$ref" "$repo" "$target" || die "获取源码失败。"
  else
    git clone --depth 1 "$repo" "$target" || die "获取源码失败。"
  fi
  DEPLOY_DIR="${target}/deploy"
}

locate_deploy_dir() {
  if [ -n "$DEPLOY_DIR" ]; then
    [ -d "$DEPLOY_DIR" ] || die "指定的 deploy 目录不存在：${DEPLOY_DIR}"
    DEPLOY_DIR="$(cd "$DEPLOY_DIR" && pwd)"
  else
    local base candidate
    base="$(script_dir)"
    for candidate in "${base}/../deploy" "$PWD/deploy" "$PWD"; do
      if has_deploy_files "$candidate"; then
        DEPLOY_DIR="$(cd "$candidate" && pwd)"
        break
      fi
    done
  fi

  if [ -z "$DEPLOY_DIR" ] || ! has_deploy_files "$DEPLOY_DIR"; then
    fetch_release
    has_deploy_files "$DEPLOY_DIR" || die "目录缺少 docker-compose.yml / install.yml / prepare.sh：${DEPLOY_DIR}"
  fi
  log "使用 deploy 目录：${DEPLOY_DIR}"
}

# ---------------------------------------------------------------- Compose 封装

compose() {
  docker compose "$@"
}

compose_install() {
  docker compose -f docker-compose.yml -f install.yml "$@"
}

image_exists() {
  docker image inspect "$IMAGE" >/dev/null 2>&1
}

volume_exists() {
  docker volume inspect "$1" >/dev/null 2>&1
}

volume_entries() {
  # 只列出卷内文件名，不读取任何文件内容。
  docker run --rm --entrypoint /bin/sh --volume "$1:/probe:ro" "$IMAGE" \
    -c 'ls -A /probe 2>/dev/null | head -n 5' 2>/dev/null || true
}

volume_has_file() {
  docker run --rm --entrypoint /bin/sh --volume "$1:/probe:ro" "$IMAGE" \
    -c "test -f '$2'" >/dev/null 2>&1
}

build_image() {
  log "正在构建镜像 ${IMAGE}（首次构建需要几分钟）……"
  (cd "$DEPLOY_DIR" && compose build app)
  image_exists || die "镜像构建后仍不存在：${IMAGE}"
}

ensure_image() {
  if image_exists; then
    log "复用已存在的镜像 ${IMAGE}。"
    return 0
  fi
  if [ "$SKIP_BUILD" = "true" ]; then
    die "未找到镜像 ${IMAGE}，且指定了 --skip-build。" \
      "请先在 deploy/ 目录执行 docker compose build app，或去掉 --skip-build 重试。"
  fi
  build_image
}

# ---------------------------------------------------------------- 幂等检测

detect_existing_installation() {
  local data_vol="${PROJECT_NAME}_data"
  local keys_vol="${PROJECT_NAME}_keys"
  local auth_vol="${PROJECT_NAME}_db-auth"
  local admin_vol="${PROJECT_NAME}_db-admin"

  if ! volume_exists "$data_vol" && ! volume_exists "$keys_vol" &&
    ! volume_exists "$auth_vol" && ! volume_exists "$admin_vol"; then
    printf 'none'
    return 0
  fi

  if ! image_exists; then
    if [ "$SKIP_BUILD" = "true" ]; then
      die "检测到已存在的 Docker 卷，但缺少镜像 ${IMAGE}，无法核对安装状态。" \
        "请先在 deploy/ 目录执行 docker compose build app，再重新运行本脚本。"
    fi
    log "检测到已存在的 Docker 卷，先构建镜像以便核对安装状态……"
    build_image
  fi

  if volume_exists "$data_vol" && volume_has_file "$data_vol" "state/install.lock"; then
    printf 'installed'
    return 0
  fi

  local found=""
  local vol
  for vol in "$data_vol" "$keys_vol" "$auth_vol" "$admin_vol"; do
    if volume_exists "$vol" && [ -n "$(volume_entries "$vol")" ]; then
      found="yes"
    fi
  done

  if [ -n "$found" ]; then
    printf 'partial'
  else
    printf 'empty'
  fi
}

report_existing() {
  local state="$1"
  case "$state" in
    installed)
      log "检测到已完成的安装（数据卷中存在 state/install.lock）。"
      log "拒绝重新初始化：脚本不会覆盖现有站点。"
      cat <<EOF

后续可用操作（在 ${DEPLOY_DIR} 下执行）：
  docker compose up -d db app                            # 日常启动，不再挂载安装凭据
  docker compose ps                                      # 查看运行状态
  docker compose run --rm --no-deps setup reissue-code   # 仅在安装码过期且尚未完成安装时使用
  docker compose exec app ds-panel recover               # 安装中断后的本机恢复

升级与备份请参阅 docs/ops/upgrade.md 与 docs/ops/backup-restore.md。
EOF
      exit 0
      ;;
    partial)
      die "检测到未完成的安装痕迹（数据卷、密钥卷或数据库凭据卷非空）。" \
        "为保护现有站点，脚本拒绝重新初始化。" \
        "请在 ${DEPLOY_DIR} 下确认镜像已构建后，执行：" \
        "  docker compose run --rm --no-deps setup reissue-code" \
        "  docker compose -f docker-compose.yml -f install.yml up -d db app" \
        "若安装中断需要数据库连接，请在运行中的应用容器执行 docker compose exec app ds-panel recover。" \
        "不要删除卷或安装标记来修复故障。"
      ;;
    *)
      log "检测到空的 Docker 卷，按全新安装处理。"
      ;;
  esac
}

# ---------------------------------------------------------------- 安装流程

run_setup_init() {
  if [ ! -t 1 ] || [ ! -t 0 ]; then
    die "初始化需要在交互终端中执行（安装码只显示一次）。" \
      "请在 ${DEPLOY_DIR} 下手动执行：" \
      "  docker compose build app" \
      "  docker compose run --rm --no-deps setup init" \
      "  docker compose -f docker-compose.yml -f install.yml up -d db app" \
      "不要重定向或记录该命令的输出。"
  fi
  log "正在生成随机数据库凭据并签发一次性安装码……"
  log "安装码只会显示一次，请勿重定向、截图上传或写入日志。"
  (cd "$DEPLOY_DIR" && compose run --rm --no-deps setup init)
}

start_services() {
  log "正在启动数据库与应用（首次启动会挂载安装凭据）……"
  (cd "$DEPLOY_DIR" && compose_install up -d db app)
}

wait_for_app() {
  local attempt=0
  local limit=30
  log "等待应用通过健康检查……"
  while [ "$attempt" -lt "$limit" ]; do
    if (cd "$DEPLOY_DIR" && compose exec -T app ds-panel health >/dev/null 2>&1); then
      log "应用已就绪。"
      return 0
    fi
    attempt=$((attempt + 1))
    sleep 2
  done
  warn "应用在 60 秒内未通过健康检查。"
  warn "请在 ${DEPLOY_DIR} 下执行 docker compose ps 与 docker compose logs --no-log-prefix app 排查。"
  warn "数据库凭据不会出现在日志中；请勿把任何输出贴到公开渠道。"
  return 0
}

print_next_steps() {
  cat <<EOF

------------------------------------------------------------------
DS-Panel 已启动。请在 ${CODE_TTL_MINUTES} 分钟内完成浏览器安装向导。

1. 打开向导（本机）：
     http://127.0.0.1:${APP_PORT}/install

2. 提交一次性安装码。安装码在上面的初始化步骤中显示过一次；
   如果已经过期或终端输出丢失，请在 ${DEPLOY_DIR} 下重新签发：
     docker compose run --rm --no-deps setup reissue-code
   该命令同样需要交互终端，且不会写入日志。

3. 远程主机请使用端口转发，并保持浏览器地址与端口一致：
     ssh -N -L ${APP_PORT}:127.0.0.1:${APP_PORT} <你的账号>@<服务器地址>
   然后在本地浏览器打开 http://127.0.0.1:${APP_PORT}/install
   数据库端口 ${PG_PORT} 仅绑定回环地址，不需要也不应转发。

4. 安装完成后，移除首次安装挂载并重启服务：
     docker compose up -d --force-recreate db app
   此后日常启动使用：
     docker compose up -d db app

提示：
  * 数据库随机凭据保存在 Docker 卷 ${PROJECT_NAME}_db-admin 与 ${PROJECT_NAME}_db-auth 中，
    文件权限为 0400；应用不会拿到数据库管理员凭据。请单独离线备份，不要打印或提交。
  * 站点根密钥位于卷 ${PROJECT_NAME}_keys，以只读方式挂载给应用，同样需要离线保管。
  * 升级前先备份，再执行 ds-panel migrate，详见 docs/ops/upgrade.md。
------------------------------------------------------------------
EOF
}

# ---------------------------------------------------------------- 主流程

main() {
  parse_args "$@"
  require_linux
  require_docker
  require_compose_v2
  locate_deploy_dir
  resolve_ports

  local state
  state="$(detect_existing_installation)"
  if [ "$state" != "none" ] && [ "$state" != "empty" ]; then
    report_existing "$state"
  fi

  check_ports
  ensure_image
  run_setup_init
  start_services
  wait_for_app
  print_next_steps
}

main "$@"

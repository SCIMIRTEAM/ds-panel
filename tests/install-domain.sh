#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2317,SC2329
set -euo pipefail
cd "$(dirname "$0")/.."
unset DS_INSTALL_DOMAIN DS_INSTALL_ADMIN_PATH DS_ADMIN_PATH DS_INSTALL_TLS DS_TLS_MODE DS_INSTALL_TRUSTED_PROXY DS_TRUSTED_PROXY
for args in "" "--domain 127.0.0.1" "--domain https://site.test" "--domain site.LOCAL" "--domain site.Localhost" "--domain site.test --tls off" "--domain site.test --http-listen :8080"; do
  read -r -a argv <<< "$args"
  if output="$(bash scripts/install.sh --yes "${argv[@]}" 2>&1)"; then
    echo "未拒绝无效的安装参数" >&2
    exit 1
  fi
  grep -Eq -- '--domain|自动 HTTPS|监听 :80' <<< "$output"
done

for bad_path in "admin" "/a" "/a/b" "/login" "/api" "/home" "/assets" "/mark.svg" "/admin/"; do
  if output="$(bash scripts/install.sh --yes --domain panel.example.test --admin-path "$bad_path" 2>&1)"; then
    echo "未拒绝无效的后台路径：$bad_path" >&2
    exit 1
  fi
  grep -q -- '--admin-path' <<< "$output"
done

export DS_INSTALL_LIB_ONLY=true
(
  # shellcheck source=/dev/null
  source scripts/install.sh
  parse_args --yes --domain Panel.Example.test
  apply_defaults
  test "$DOMAIN" = panel.example.test
  test "$ADMIN_PATH" = /admin
  test "$TLS_MODE" = auto
  test "$HTTP_LISTEN" = :80
  test "$HTTPS_LISTEN" = :443
  print_wizard_access | grep -q 'ds-panel reissue-code'
  print_wizard_access | grep -q '/admin'
)
(
  # shellcheck source=/dev/null
  source scripts/install.sh
  parse_args --yes --domain panel.example.test --admin-path /xyz-manage
  apply_defaults
  test "$ADMIN_PATH" = /xyz-manage
  print_wizard_access | grep -q '/xyz-manage'
)

# 验证包装脚本语法及防重定向保护（绝不向非终端/日志输出安装码）。
cli_tmp="$(mktemp -d)"
trap 'rm -rf "$cli_tmp"' EXIT
for mode in native docker; do
  (
    # shellcheck disable=SC1090
    source <(sed -e "s|/usr/local/bin/ds-panel|$cli_tmp/$mode-cli|g" scripts/install.sh)
    METHOD="$mode"
    run_root() {
      if [ "$1" = install ]; then
        local out=()
        shift
        while [ "$#" -gt 0 ]; do
          case "$1" in
            -o|-g) shift 2 ;;
            *) out+=("$1"); shift ;;
          esac
        done
        install "${out[@]}"
      else
        "$@"
      fi
    }
    install_cli
  )
  sh -n "$cli_tmp/$mode-cli"
  # 管道/文件重定向运行 reissue-code 或 init 必须被拒绝，防止安装码写入日志。
  for cmd in reissue-code init; do
    if err_out="$("$cli_tmp/$mode-cli" "$cmd" 2>&1)"; then
      echo "包装脚本未拒绝非终端 $mode $cmd" >&2
      exit 1
    fi
    grep -q '禁止重定向安装码' <<< "$err_out"
  done
done

# 模拟真实服务用户在 PTY 与管道下运行包装脚本：加载环境、PTY 允许 reissue-code、非终端允许 version。
mkdir -p "$cli_tmp/bin" "$cli_tmp/etc"
printf 'DS_TEST_MARKER=loaded_from_env\n' >"$cli_tmp/etc/ds-panel.env"
cat >"$cli_tmp/bin/ds-panel" <<'EOF'
#!/bin/sh
echo "$1:${DS_TEST_MARKER:-missing}"
EOF
chmod +x "$cli_tmp/bin/ds-panel"
cur_user="$(id -un)"
sed -e "s|\"ds-panel\"|\"$cur_user\"|g" -e "s|= ds-panel|= $cur_user|g" \
  -e "s|/etc/ds-panel/ds-panel.env|$cli_tmp/etc/ds-panel.env|g" \
  -e "s|/opt/ds-panel/bin/ds-panel|$cli_tmp/bin/ds-panel|g" \
  "$cli_tmp/native-cli" >"$cli_tmp/run-cli"
chmod +x "$cli_tmp/run-cli"
test "$("$cli_tmp/run-cli" version)" = "version:loaded_from_env"
if "$cli_tmp/run-cli" reissue-code >"$cli_tmp/leaked.log" 2>/dev/null; then
  echo "非终端重定向不应成功" >&2
  exit 1
fi
test ! -s "$cli_tmp/leaked.log"
if command -v python3 >/dev/null 2>&1; then
  pty_out="$(python3 - "$cli_tmp/run-cli" <<'PY'
import os, pty, select, sys, time
pid, fd = pty.fork()
if pid == 0:
    os.execv(sys.argv[1], [sys.argv[1], "reissue-code"])
buf = b""
deadline = time.time() + 10
while time.time() < deadline:
    r, _, _ = select.select([fd], [], [], 0.2)
    if r:
        try:
            chunk = os.read(fd, 4096)
        except OSError:
            break
        if not chunk:
            break
        buf += chunk
    done, st = os.waitpid(pid, os.WNOHANG)
    if done:
        assert os.WIFEXITED(st) and os.WEXITSTATUS(st) == 0, st
        break
print(buf.decode(errors="replace").strip())
PY
)"
  test "$pty_out" = "reissue-code:loaded_from_env"
fi

echo 'PASS: mandatory domain and HTTPS'

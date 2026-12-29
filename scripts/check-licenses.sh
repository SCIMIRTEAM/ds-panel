#!/usr/bin/env bash
# DS-Panel 依赖许可证检查入口。
#
# 实际逻辑在 scripts/check-licenses.mjs（Node.js，离线运行）：
#   * Go 模块：go list -m all + go list -deps，读取模块缓存中的 LICENSE 文件；
#   * npm 依赖：web/package-lock.json（区分运行时依赖与 devDependencies）；
#   * 生成或校验 THIRD_PARTY_LICENSES 与 NOTICE；
#   * 发现与 Apache-2.0 不兼容的许可证时以非零状态退出。
#
# 用法：
#   scripts/check-licenses.sh            # 重新生成清单并检查
#   scripts/check-licenses.sh --check    # 只校验仓库中的清单是否最新
#   scripts/check-licenses.sh --strict   # 未在本地缓存中找到许可证的模块也视为失败
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if ! command -v node >/dev/null 2>&1; then
  echo "[ds-panel] 错误：需要 Node.js 才能运行依赖许可证检查。" >&2
  echo "        请安装 Node.js 24（或更高版本）后重试。" >&2
  exit 2
fi

exec node "$script_dir/check-licenses.mjs" "$@"

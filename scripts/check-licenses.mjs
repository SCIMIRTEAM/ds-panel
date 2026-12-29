#!/usr/bin/env node
// DS-Panel 依赖许可证检查与清单生成。
//
// 离线运行：只读取 go.mod / go.sum、Go 模块缓存中的 LICENSE 文件、
// web/package-lock.json（或 web/node_modules），不访问网络。
//
// 退出码：
//   0  未发现与 Apache-2.0 不兼容的许可证（--check 模式下清单也是最新的）
//   1  发现不兼容许可证，或 --check 模式下清单与仓库不一致
//   2  环境或用法错误

import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const args = process.argv.slice(2);
const checkOnly = args.includes('--check');
const strict = args.includes('--strict');
const quiet = args.includes('--quiet');

for (const arg of args) {
  if (!['--check', '--strict', '--quiet', '--help', '-h'].includes(arg)) {
    console.error('[ds-panel] 未知参数：' + arg);
    process.exit(2);
  }
}
if (args.includes('--help') || args.includes('-h')) {
  console.log('用法：scripts/check-licenses.sh [--check] [--strict] [--quiet]');
  console.log('  --check   只校验仓库中的 THIRD_PARTY_LICENSES 与 NOTICE 是否最新');
  console.log('  --strict  本地缓存中找不到许可证文件的模块也视为失败');
  console.log('  --quiet   只输出结论');
  process.exit(0);
}

const ALLOWED = new Set([
  'Apache-2.0', 'MIT', 'BSD-2-Clause', 'BSD-3-Clause', 'ISC', '0BSD',
  'Unlicense', 'CC0-1.0', 'Zlib', 'BlueOak-1.0.0', 'Python-2.0',
]);
const REVIEW = new Set(['LGPL-2.1', 'LGPL-3.0', 'MPL-2.0', 'EPL-2.0', 'CDDL-1.0', 'CC-BY-4.0']);
const INCOMPATIBLE = new Set(['GPL-2.0', 'GPL-3.0', 'AGPL-3.0', 'SSPL-1.0', 'unknown']);

function statusOf(license) {
  if (license === 'unverified') return 'unverified';
  if (INCOMPATIBLE.has(license)) return 'incompatible';
  if (REVIEW.has(license)) return 'review';
  if (ALLOWED.has(license)) return 'ok';
  return 'incompatible';
}

function detectLicense(text) {
  const t = text.toLowerCase();
  if (t.includes('gnu affero general public license')) return 'AGPL-3.0';
  if (t.includes('gnu lesser general public license')) {
    return t.includes('version 3') ? 'LGPL-3.0' : 'LGPL-2.1';
  }
  if (t.includes('server side public license')) return 'SSPL-1.0';
  if (t.includes('gnu general public license')) {
    return t.includes('version 3') ? 'GPL-3.0' : 'GPL-2.0';
  }
  if (t.includes('apache license') && t.includes('version 2.0')) return 'Apache-2.0';
  if (t.includes('mozilla public license')) return 'MPL-2.0';
  if (t.includes('eclipse public license')) return 'EPL-2.0';
  if (t.includes('permission is hereby granted, free of charge')) return 'MIT';
  if (t.includes('redistribution and use in source and binary forms')) {
    return t.includes('neither the name') ? 'BSD-3-Clause' : 'BSD-2-Clause';
  }
  if (t.includes('permission to use, copy, modify, and/or distribute this software')) return 'ISC';
  if (t.includes('this is free and unencumbered software released into the public domain')) return 'Unlicense';
  if (t.includes('creative commons zero')) return 'CC0-1.0';
  if (t.includes('zlib license')) return 'Zlib';
  return 'unknown';
}

const LICENSE_FILES = [
  'LICENSE', 'LICENSE.txt', 'LICENSE.md', 'LICENCE', 'LICENCE.txt',
  'COPYING', 'COPYING.txt', 'license', 'license.txt',
];

function readModuleLicense(dir) {
  if (!dir || !existsSync(dir)) return { license: 'unverified', copyright: '' };
  let names = [];
  try {
    names = readdirSync(dir);
  } catch {
    return { license: 'unverified', copyright: '' };
  }
  const candidate = LICENSE_FILES.find((name) => names.includes(name))
    || names.find((name) => /^licen[cs]e/i.test(name));
  if (!candidate) return { license: 'unverified', copyright: '' };
  let text = '';
  try {
    text = readFileSync(join(dir, candidate), 'utf8');
  } catch {
    return { license: 'unverified', copyright: '' };
  }
  const copyrightLine = text.split('\n').map((l) => l.trim())
    .find((l) => /^copyright\b/i.test(l) && /\d{4}/.test(l) && l.length <= 200) || '';
  return { license: detectLicense(text), copyright: copyrightLine };
}

function goModules() {
  let raw;
  try {
    raw = execFileSync('go', ['list', '-m', '-f', '{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{.Main}}', 'all'], {
      cwd: repoRoot, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'],
    });
  } catch (err) {
    console.error('[ds-panel] 无法执行 go list -m all：' + (err.stderr || err.message));
    process.exit(2);
  }

  let linked = new Set();
  try {
    const deps = execFileSync('go', ['list', '-deps', '-f', '{{if .Module}}{{.Module.Path}}{{end}}', './...'], {
      cwd: repoRoot, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'],
    });
    linked = new Set(deps.split('\n').map((l) => l.trim()).filter(Boolean));
  } catch (err) {
    console.error('[ds-panel] 无法执行 go list -deps：' + (err.stderr || err.message));
    process.exit(2);
  }

  const modules = [];
  for (const line of raw.split('\n')) {
    if (!line.trim()) continue;
    const [path, version, dir, main] = line.split('\t');
    if (main === 'true') continue;
    const info = readModuleLicense(dir === '<nil>' ? '' : dir);
    modules.push({
      name: path,
      version: version || '',
      license: info.license,
      copyright: info.copyright,
      source: 'Go 模块 ' + path + '@' + version,
      scope: linked.has(path) ? 'linked' : 'graph',
    });
  }
  modules.sort((a, b) => a.name.localeCompare(b.name));
  return modules;
}

function normalizeNpmLicense(value) {
  if (!value) return 'unknown';
  if (typeof value === 'string') return value.trim() || 'unknown';
  if (Array.isArray(value)) {
    const types = value.map((v) => (typeof v === 'string' ? v : v && v.type)).filter(Boolean);
    return types.length ? types.join(' OR ') : 'unknown';
  }
  if (typeof value === 'object' && value.type) return String(value.type);
  return 'unknown';
}

function nameFromPath(path) {
  const marker = 'node_modules/';
  const idx = path.lastIndexOf(marker);
  return idx === -1 ? path : path.slice(idx + marker.length);
}

function npmDependencies() {
  const lockPath = join(repoRoot, 'web', 'package-lock.json');
  if (!existsSync(lockPath)) {
    console.error('[ds-panel] 缺少 web/package-lock.json，无法离线检查 npm 依赖。');
    process.exit(2);
  }
  const lock = JSON.parse(readFileSync(lockPath, 'utf8'));
  const packages = lock.packages || {};
  const root = packages[''] || {};

  const resolveDep = (fromPath, name) => {
    let base = fromPath;
    for (;;) {
      const candidate = base === '' ? 'node_modules/' + name : base + '/node_modules/' + name;
      if (packages[candidate]) return candidate;
      if (base === '') return null;
      const idx = base.lastIndexOf('/node_modules/');
      base = idx === -1 ? '' : base.slice(0, idx);
    }
  };

  const runtime = new Set();
  const queue = [];
  const pushDeps = (fromPath, entry) => {
    const deps = Object.assign({}, entry.dependencies, entry.optionalDependencies);
    const peers = entry.peerDependencies || {};
    const peerMeta = entry.peerDependenciesMeta || {};
    for (const name of Object.keys(peers)) {
      if (peerMeta[name] && peerMeta[name].optional === true) continue;
      deps[name] = peers[name];
    }
    for (const name of Object.keys(deps)) queue.push([fromPath, name]);
  };
  pushDeps('', root);
  while (queue.length > 0) {
    const [fromPath, name] = queue.shift();
    const path = resolveDep(fromPath, name);
    if (!path || runtime.has(path)) continue;
    runtime.add(path);
    pushDeps(path, packages[path] || {});
  }

  const deps = [];
  for (const path of Object.keys(packages)) {
    if (path === '') continue;
    const entry = packages[path] || {};
    deps.push({
      name: entry.name || nameFromPath(path),
      version: entry.version || '',
      license: normalizeNpmLicense(entry.license || entry.licenses),
      copyright: '',
      source: entry.resolved || ('npm 包 ' + nameFromPath(path)),
      scope: runtime.has(path) ? 'runtime' : 'dev',
    });
  }
  deps.sort((a, b) => (a.name + a.version).localeCompare(b.name + b.version));
  return deps;
}

function row(item) {
  return '| ' + item.name + ' | ' + (item.version || '-') + ' | ' + item.license
    + ' | ' + item.scope + ' | ' + item.source + ' |';
}

function table(title, items, note) {
  const lines = [];
  lines.push('## ' + title);
  lines.push('');
  if (note) {
    lines.push(note);
    lines.push('');
  }
  if (items.length === 0) {
    lines.push('（无）');
    lines.push('');
    return lines.join('\n');
  }
  lines.push('| 依赖 | 版本 | 许可证 | 范围 | 来源 |');
  lines.push('| --- | --- | --- | --- | --- |');
  for (const item of items) lines.push(row(item));
  lines.push('');
  return lines.join('\n');
}

const go = goModules();
const npm = npmDependencies();

const goLinked = go.filter((m) => m.scope === 'linked');
const goGraph = go.filter((m) => m.scope !== 'linked');
const npmRuntime = npm.filter((d) => d.scope === 'runtime');
const npmDev = npm.filter((d) => d.scope !== 'runtime');

const thirdParty = [];
thirdParty.push('# DS-Panel 第三方依赖清单');
thirdParty.push('');
thirdParty.push('本文件由 scripts/check-licenses.sh 生成，请勿手工编辑。');
thirdParty.push('DS-Panel 自身以 Apache License 2.0 发布，见根目录 LICENSE 与 NOTICE。');
thirdParty.push('');
thirdParty.push(table('Go 模块（编译进二进制）', goLinked,
  '来源：go list -m all 与 go list -deps ./...；许可证类型读取自本地 Go 模块缓存中的 LICENSE 文件。'));
thirdParty.push(table('Go 模块（仅出现在模块图中，未编译进二进制）', goGraph,
  '这些模块不出现在 go list -deps ./... 的结果里，不会进入发行二进制。'));
thirdParty.push(table('npm 依赖（运行时，随前端构建产物分发）', npmRuntime,
  '来源：web/package-lock.json 的 license 字段。'));
thirdParty.push(table('npm 依赖（devDependencies，仅构建与测试使用）', npmDev,
  '这些依赖不进入发行产物，但保留清单以便复核。'));
thirdParty.push('## 许可证判定');
thirdParty.push('');
thirdParty.push('- 允许：Apache-2.0、MIT、BSD-2-Clause、BSD-3-Clause、ISC、0BSD、Unlicense、CC0-1.0、Zlib 等宽松许可证。');
thirdParty.push('- 需人工复核：LGPL、MPL-2.0、EPL-2.0、CDDL、CC-BY 等弱互惠或署名类许可证。');
thirdParty.push('- 不兼容：GPL、AGPL、SSPL 以及无法识别的许可证。');
thirdParty.push('');

const notice = [];
notice.push('DS-Panel');
notice.push('');
notice.push('本项目以 Apache License 2.0 发布，许可全文见根目录 LICENSE。');
notice.push('产品名称、字标与品牌素材另行管理：源码许可不包含任何第三方项目的商标或图形使用权。');
notice.push('');
notice.push('第三方组件的完整清单、版本、许可证与来源见 THIRD_PARTY_LICENSES。');
notice.push('以下列出随发行产物分发的第三方组件及其版权声明。');
notice.push('');
notice.push('## Go 模块');
notice.push('');
for (const item of goLinked) {
  notice.push('- ' + item.name + ' ' + item.version + '（' + item.license + '）'
    + (item.copyright ? ' — ' + item.copyright : ''));
}
if (goLinked.length === 0) notice.push('（无）');
notice.push('');
notice.push('## npm 运行时依赖');
notice.push('');
for (const item of npmRuntime) {
  notice.push('- ' + item.name + ' ' + item.version + '（' + item.license + '）');
}
if (npmRuntime.length === 0) notice.push('（无）');
notice.push('');

const files = [
  { path: join(repoRoot, 'THIRD_PARTY_LICENSES'), content: thirdParty.join('\n') },
  { path: join(repoRoot, 'NOTICE'), content: notice.join('\n') },
];

const problems = [];
const warnings = [];
for (const item of go.concat(npm)) {
  const status = statusOf(item.license);
  const shipped = item.scope === 'linked' || item.scope === 'runtime';
  if (status === 'incompatible') {
    if (shipped) problems.push('不兼容许可证：' + item.name + ' ' + item.version + '（' + item.license + '，' + item.scope + '）');
    else warnings.push('不兼容许可证（未进入发行产物）：' + item.name + ' ' + item.version + '（' + item.license + '，' + item.scope + '）');
  } else if (status === 'review') {
    warnings.push('需人工复核：' + item.name + ' ' + item.version + '（' + item.license + '，' + item.scope + '）');
  } else if (status === 'unverified') {
    if (shipped || strict) problems.push('无法确认许可证：' + item.name + ' ' + item.version + '（' + item.scope + '，本地缓存中缺少 LICENSE）');
    else warnings.push('未在本地缓存中找到许可证（未编译进二进制）：' + item.name + ' ' + item.version);
  }
}

if (!quiet) {
  for (const message of warnings) console.warn('[ds-panel] ' + message);
}

let drift = false;
if (checkOnly) {
  for (const file of files) {
    const current = existsSync(file.path) ? readFileSync(file.path, 'utf8') : '';
    if (current !== file.content) {
      drift = true;
      console.error('[ds-panel] 清单不是最新：' + file.path + '（请运行 scripts/check-licenses.sh 重新生成）');
    }
  }
} else {
  for (const file of files) {
    writeFileSync(file.path, file.content);
    if (!quiet) console.log('[ds-panel] 已写入 ' + file.path);
  }
}

const summary = 'Go 模块 ' + go.length + '（编译进二进制 ' + goLinked.length + '），npm 依赖 ' + npm.length
  + '（运行时 ' + npmRuntime.length + '，开发 ' + npmDev.length + '）';
console.log('[ds-panel] ' + summary);

if (problems.length > 0) {
  for (const message of problems) console.error('[ds-panel] ' + message);
  console.error('[ds-panel] 许可证检查未通过。');
  process.exit(1);
}
if (drift) {
  console.error('[ds-panel] 许可证清单需要重新生成。');
  process.exit(1);
}
console.log('[ds-panel] 许可证检查通过。');

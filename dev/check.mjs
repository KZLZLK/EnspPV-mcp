// 一条命令做完全部检查：格式 → 静态检查 → 测试 → 构建 → 冒烟 → 体积 → 安全扫描。
// 用法：node dev/check.mjs
// 退出码 0 = 全部通过；非 0 = 有检查失败（输出里会写清楚哪一步、为什么）。
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const GO = process.env.ENSPPV_GO || 'D:/Ai area/.tools/go/bin/go.exe';
const TMP = path.join('D:/Ai area/.tools/tmp');
fs.mkdirSync(TMP, { recursive: true });

const env = {
  ...process.env,
  TMP,
  TEMP: TMP,
  GOTOOLCHAIN: 'local',
  GOTELEMETRY: 'off',
  GOPATH: 'D:/Ai area/.tools/gopath',
  GOCACHE: 'D:/Ai area/.tools/gocache',
  GOPROXY: 'off',
  GOFLAGS: '-mod=readonly',
};

const results = [];
function step(name, fn) {
  process.stdout.write(`\n== ${name} ==\n`);
  let ok = false;
  let detail = '';
  try {
    const r = fn();
    ok = r.ok;
    detail = r.detail ?? '';
  } catch (e) {
    detail = e.message;
  }
  results.push({ name, ok, detail });
  console.log(ok ? `✓ ${name}` : `× ${name}${detail ? '\n' + detail : ''}`);
}

function run(cmd, args, opts = {}) {
  const r = spawnSync(cmd, args, { cwd: ROOT, env, encoding: 'utf8', ...opts });
  return { code: r.status, out: (r.stdout ?? '') + (r.stderr ?? '') };
}

step('gofmt -l（应无输出）', () => {
  // 用 gofmt -l 只检查不改写文件（go fmt 会直接改源码）
  const gofmt = path.join(path.dirname(GO), process.platform === 'win32' ? 'gofmt.exe' : 'gofmt');
  const r = run(gofmt, ['-l', '.']);
  const files = r.out.trim();
  return { ok: r.code === 0 && files === '', detail: files || (r.code !== 0 ? `exit ${r.code}` : '') };
});

step('go vet', () => {
  const r = run(GO, ['vet', './...']);
  return { ok: r.code === 0, detail: r.out.trim().slice(0, 2000) };
});

step('go test', () => {
  const r = run(GO, ['test', '-count=1', './...']);
  return { ok: r.code === 0, detail: r.out.trim().slice(-3000) };
});

step('go build', () => {
  const r = run(GO, ['build', '-o', 'EnspPV-mcp.exe', './cmd/ensp-mcp']);
  return { ok: r.code === 0, detail: r.out.trim() };
});

step('冒烟测试（stdio 全流程）', () => {
  const r = run('node', ['test/smoke.mjs']);
  return { ok: r.code === 0, detail: r.out.trim().slice(-1500) };
});

step('体积（< 10 MB）', () => {
  const p = path.join(ROOT, 'EnspPV-mcp.exe');
  if (!fs.existsSync(p)) return { ok: false, detail: '没有找到 EnspPV-mcp.exe' };
  const size = fs.statSync(p).size;
  return { ok: size < 10 * 1024 * 1024, detail: `${(size / 1024 / 1024).toFixed(2)} MB` };
});

step('安全扫描（不执行外部程序 / 不联网 / 写文件只走沙箱）', () => {
  const bad = [];
  const allowWrite = ['internal/safefile/', 'internal/trace/', 'internal/registry/'];
  const walk = (dir) => {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      const p = path.join(dir, e.name);
      if (e.isDirectory()) {
        if (e.name === 'node_modules' || e.name === 'data') continue;
        walk(p);
      } else if (e.name.endsWith('.go') && !e.name.endsWith('_test.go')) {
        check(p);
      }
    }
  };
  const rel = (p) => path.relative(ROOT, p).replace(/\\/g, '/');
  const check = (p) => {
    const text = fs.readFileSync(p, 'utf8');
    const lines = text.split('\n');
    lines.forEach((line, i) => {
      const at = `${rel(p)}:${i + 1}`;
      if (/os\/exec|exec\.Command|syscall\.Exec/.test(line)) bad.push(`${at} 执行外部程序: ${line.trim()}`);
      if (/http\.(Get|Post|Do|NewRequest)|tls\.Dial/.test(line)) bad.push(`${at} 联网: ${line.trim()}`);
      if (/net\.(Dial|DialTimeout)\(/.test(line) && !/127\.0\.0\.1/.test(line)) bad.push(`${at} 拨号目标不是 127.0.0.1: ${line.trim()}`);
      if (/os\.(WriteFile|Create|Remove|Rename|MkdirAll)\(/.test(line) && !allowWrite.some((a) => rel(p).startsWith(a)) && !/dataDir/.test(line)) {
        bad.push(`${at} 写文件不在沙箱包内: ${line.trim()}`);
      }
    });
  };
  walk(path.join(ROOT, 'internal'));
  walk(path.join(ROOT, 'cmd'));
  return { ok: bad.length === 0, detail: bad.slice(0, 20).join('\n') };
});

const failed = results.filter((r) => !r.ok);
console.log('\n================');
for (const r of results) console.log(`${r.ok ? '✓' : '×'} ${r.name}`);
console.log(failed.length ? `\nCHECK: FAIL（${failed.length} 项）` : '\nCHECK: PASS');
process.exitCode = failed.length ? 1 : 0;

#!/usr/bin/env node
// EnspPV-mcp stdio 冒烟测试：
//   握手(initialize) → 通知(initialized) → tools/list → tools/call(echo/env_report) → stdin EOF 正常退出
// 用法：node test/smoke.mjs [exe路径，默认 ./EnspPV-mcp.exe]
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, rmSync } from 'node:fs';
import path from 'node:path';

const exe = path.resolve(process.argv[2] || 'EnspPV-mcp.exe');
// 启动目录刻意设成一个空目录：验证程序不在启动目录留痕（数据目录跟 exe 走）
const launchDir = path.join(path.dirname(exe), 'test', 'tmp', `launch-${process.pid}`);
mkdirSync(launchDir, { recursive: true });
const child = spawn(exe, [], { cwd: launchDir, stdio: ['pipe', 'pipe', 'inherit'] });

let buf = '';
const waiters = [];
let nextId = 1;

child.stdout.setEncoding('utf8');
child.stdout.on('data', (d) => {
  buf += d;
  let i;
  while ((i = buf.indexOf('\n')) >= 0) {
    const line = buf.slice(0, i).trim();
    buf = buf.slice(i + 1);
    if (!line) continue;
    const msg = JSON.parse(line);
    const w = waiters.find((w) => w.id === msg.id);
    if (w) { waiters.splice(waiters.indexOf(w), 1); clearTimeout(w.timer); w.resolve(msg); }
  }
});

function send(m) { child.stdin.write(JSON.stringify(m) + '\n'); }
function rpc(method, params) {
  const id = nextId++;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('超时: ' + method)), 15000);
    waiters.push({ id, resolve, timer });
    send({ jsonrpc: '2.0', id, method, params });
  });
}

const fails = [];
function check(name, cond) {
  console.log((cond ? 'PASS ' : 'FAIL ') + name);
  if (!cond) fails.push(name);
}

const init = await rpc('initialize', {
  protocolVersion: '2025-06-18',
  capabilities: {},
  clientInfo: { name: 'smoke-test', version: '0' },
});
check('initialize 返回 serverInfo.name = EnspPV-mcp', init.result?.serverInfo?.name === 'EnspPV-mcp');
check('initialize 协商版本回显', init.result?.protocolVersion === '2025-06-18');
check('initialize 声明 tools 能力', !!init.result?.capabilities?.tools);

send({ jsonrpc: '2.0', method: 'notifications/initialized' });

const list = await rpc('tools/list', {});
const names = (list.result?.tools || []).map((t) => t.name);
check('tools/list 至少 2 个工具', names.length >= 2);
check('工具带 annotations 标注', (list.result?.tools || []).every((t) => t.annotations));

const echo = await rpc('tools/call', { name: 'echo', arguments: { text: '你好 EnspPV' } });
check('tools/call echo 回显一致', echo.result?.content?.[0]?.text === '你好 EnspPV');
check('echo 无错误标志', echo.result?.isError === false);

const env = await rpc('tools/call', { name: 'env_report', arguments: {} });
let envData = null;
try { envData = JSON.parse(env.result?.content?.[0]?.text); } catch {}
check('tools/call env_report 返回合法 JSON', !!envData && typeof envData === 'object');
check('env_report.consolePortsOpen 始终是数组（无设备时为 []）', Array.isArray(envData?.consolePortsOpen));
check('env_report.checks 是数组且 note 非空', Array.isArray(envData?.checks) && envData.checks.length > 0 && !!envData.note);

const scan = await rpc('tools/call', { name: 'device_scan', arguments: {} });
let scanData = null;
try { scanData = JSON.parse(scan.result?.content?.[0]?.text); } catch {}
check('device_scan 返回 found 数组与 count',
  Array.isArray(scanData?.found) && typeof scanData?.count === 'number');
check('数据目录跟 exe 走：启动目录里没有 data/ 残留', !existsSync(path.join(launchDir, 'data')));

const bad = await rpc('tools/call', { name: 'no_such_tool', arguments: {} });
check('调用未注册工具返回 JSON-RPC 错误', !!bad.error && bad.error.code === -32602);

child.stdin.end();
const code = await new Promise((r) => child.on('exit', (c) => r(c)));
check('stdin EOF 后正常退出 (exit 0)', code === 0);

rmSync(launchDir, { recursive: true, force: true });
console.log(fails.length ? `\n${fails.length} 项失败` : '\n全部通过');
process.exit(fails.length ? 1 : 0);

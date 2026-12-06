// 真机联调脚本（对设备只读）：env_report → device_scan → 对首台免认证设备执行 display version。
// 用法：先启动 eNSP 并让至少一台设备开机（图标变绿），然后运行  node test/live-check.mjs
// 退出码：0 = 至少一台设备应答；1 = 没有设备应答（输出会说明卡在哪一步）。
import { spawn } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const exe = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'EnspPV-mcp.exe');
const child = spawn(exe, { stdio: ['pipe', 'pipe', 'pipe'] });

// stdout 可能跨块切到多字节字符：setEncoding('utf8') 保证按字符边界拼接
let buf = '';
const pending = new Map();
let nextId = 1;
child.stdout.setEncoding('utf8');
child.stdout.on('data', (d) => {
  buf += d;
  let i;
  while ((i = buf.indexOf('\n')) >= 0) {
    const line = buf.slice(0, i);
    buf = buf.slice(i + 1);
    let m;
    try {
      m = JSON.parse(line);
    } catch {
      continue;
    }
    const resolve = pending.get(m.id);
    if (resolve) {
      pending.delete(m.id);
      resolve(m);
    }
  }
});
child.stderr.setEncoding('utf8');
child.stderr.on('data', (d) => process.stderr.write(`[服务器日志] ${d}`));

function rpc(method, params) {
  return new Promise((resolve) => {
    const id = nextId++;
    pending.set(id, resolve);
    child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', id, method, params })}\n`);
  });
}

async function call(name, args = {}) {
  const r = await rpc('tools/call', { name, arguments: args });
  if (r.error) throw new Error(`协议错误：${r.error.message}`);
  const { text } = r.result.content[0];
  let data;
  try {
    data = JSON.parse(text);
  } catch {
    data = text;
  }
  return { isError: !!r.result.isError, data };
}

process.exitCode = 1;
try {
  await rpc('initialize', {
    protocolVersion: '2025-06-18',
    capabilities: {},
    clientInfo: { name: 'live-check', version: '0' },
  });
  child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', method: 'notifications/initialized' })}\n`);

  console.log('① 环境检查');
  const env = (await call('env_report')).data;
  const mark = { ok: '√', warn: '!', fail: '×', info: '·' };
  for (const c of env.checks ?? []) {
    console.log(`   [${mark[c.status] ?? '?'}] ${c.title}${c.fix ? `\n      怎么办：${c.fix}` : ''}`);
  }
  console.log(`   已监听的 console 端口：${(env.consolePortsOpen ?? []).join(', ') || '无'}`);
  console.log(`   结论：${env.note}`);

  console.log('\n② 扫描设备（2000-2210）');
  const scan = (await call('device_scan')).data;
  if (scan.count === 0) {
    console.log(`   没有扫到设备。${scan.hint ?? scan.note}`);
  } else {
    console.log(`   ${scan.note}`);
    for (const d of scan.found) {
      console.log(`   端口 ${d.port}：${d.name}${d.needsAuth ? '（需要账号密码）' : ''}`);
    }
    const free = scan.found.find((d) => !d.needsAuth);
    if (!free) {
      console.log('\n结论：设备都需要认证。把 console 的账号密码告诉我，我用带凭据的方式再测。');
    } else {
      console.log(`\n③ 连接 ${free.name}（端口 ${free.port}）执行 display version（只读）`);
      const r = await call('device_exec', { target: String(free.port), command: 'display version' });
      if (r.isError || r.data.aborted) {
        console.log(`   失败：${JSON.stringify(r.data, null, 2)}`);
      } else {
        console.log(r.data.results[0].output.split('\n').slice(0, 8).map((l) => `   ${l}`).join('\n'));
        console.log('\n结论：真机连通，命令执行与回显正常。');
        process.exitCode = 0;
      }
    }
  }
} catch (e) {
  console.log(`\n脚本异常：${e.message}`);
} finally {
  child.stdin.end();
}

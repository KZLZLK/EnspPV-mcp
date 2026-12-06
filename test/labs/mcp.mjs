// 启动 EnspPV-mcp.exe（stdio）并提供 call(name, args)，供各实验用例脚本共用。
import { spawn } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const exe = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'EnspPV-mcp.exe');

// call 返回 { isError, data }：data 是工具输出的 JSON（不是 JSON 时为原始文本）。
export async function startMCP(clientName) {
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

  await rpc('initialize', {
    protocolVersion: '2025-06-18',
    capabilities: {},
    clientInfo: { name: clientName, version: '0' },
  });
  child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', method: 'notifications/initialized' })}\n`);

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

  function close() {
    child.stdin.end(); // 服务器读到 EOF 即退出
  }
  return { call, close };
}

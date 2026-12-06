// LAB7「DHCP 服务部署」真机用例：先只读预检，再按需下发配置并验收。
//
// 用法（先在 eNSP 里打开 LAB7.topo，把 4 台 PC 设为 DHCP，并启动 4 台网络设备）：
//   node test/labs/lab7.mjs             只读预检：扫描 → 核对型号与接线 → 展示将下发的配置。不改设备
//   node test/labs/lab7.mjs --apply     下发配置 → 保存 → 验收
//   node test/labs/lab7.mjs --verify    只验收（不改设备）
//   可选：--out <文件>   把配置与验收输出另存一份（写实验报告用）
//
// 退出码：0 = 成功；1 = 失败（输出里有原因）；2 = 前置条件不满足（设备没开全、型号/端口对不上、接线没 up 等）。
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { startMCP } from './mcp.mjs';

// ---- 拓扑事实（读自 LAB7.topo）----
// mustUp：必须 up 的链路（不 up 就不下发）；wantUp：PC 侧端口（不 up 只提醒）。
export const TOPO = [
  { port: 2000, role: 'DHCP服务器2', kind: 'router', mustUp: ['GigabitEthernet0/0/0'] },
  {
    port: 2001, role: 'DHCP服务器1/中继', kind: 'router',
    mustUp: ['GigabitEthernet0/0/0', 'GigabitEthernet0/0/1', 'GigabitEthernet0/0/2'],
  },
  {
    port: 2002, role: 'LSW1', kind: 'switch',
    mustUp: ['GigabitEthernet0/0/1'], wantUp: ['GigabitEthernet0/0/2', 'GigabitEthernet0/0/3'],
  },
  {
    port: 2003, role: 'LSW2', kind: 'switch',
    mustUp: ['GigabitEthernet0/0/1'], wantUp: ['GigabitEthernet0/0/2', 'GigabitEthernet0/0/3'],
  },
];

const LINK = {
  '2000:GigabitEthernet0/0/0': 'DHCP服务器2 ↔ DHCP服务器1',
  '2001:GigabitEthernet0/0/0': 'DHCP服务器1 ↔ DHCP服务器2',
  '2001:GigabitEthernet0/0/1': 'DHCP服务器1 ↔ LSW1',
  '2001:GigabitEthernet0/0/2': 'DHCP服务器1 ↔ LSW2',
  '2002:GigabitEthernet0/0/1': 'LSW1 ↔ DHCP服务器1',
  '2002:GigabitEthernet0/0/2': 'LSW1 ↔ PC1',
  '2002:GigabitEthernet0/0/3': 'LSW1 ↔ PC2',
  '2003:GigabitEthernet0/0/1': 'LSW2 ↔ DHCP服务器1',
  '2003:GigabitEthernet0/0/2': 'LSW2 ↔ PC3',
  '2003:GigabitEthernet0/0/3': 'LSW2 ↔ PC4',
};

// ---- 要下发的配置（对应作业的 4 条需求；交换机保持默认，无需配置）----
export const CONFIG = {
  2001: `sysname DHCP-Server1-Relay
dhcp enable
# 需求1：按 IP 规划表配置接口地址
interface GigabitEthernet0/0/0
 ip address 192.168.1.1 255.255.255.0
quit
# 需求3：接口地址池给 PC1/PC2 分配地址；DNS 114.114.114.114；PC2 固定 192.168.2.100
interface GigabitEthernet0/0/1
 ip address 192.168.2.1 255.255.255.0
 dhcp select interface
 dhcp server dns-list 114.114.114.114
 dhcp server static-bind ip-address 192.168.2.100 mac-address 5489-9899-5045
quit
# 需求4：192.168.3.0/24 的地址由 DHCP服务器2 分配，本接口做中继
interface GigabitEthernet0/0/2
 ip address 192.168.3.1 255.255.255.0
 dhcp select relay
 dhcp relay server-ip 192.168.1.2
quit`,
  2000: `sysname DHCP-Server2
dhcp enable
# 需求4：全局地址池；192.168.3.10~20 留给服务器不做分配；租期 2 小时
ip pool LAN3
 gateway-list 192.168.3.1
 network 192.168.3.0 mask 255.255.255.0
 excluded-ip-address 192.168.3.10 192.168.3.20
 lease day 0 hour 2 minute 0
quit
interface GigabitEthernet0/0/0
 ip address 192.168.1.2 255.255.255.0
 dhcp select global
quit
# 需求2：静态路由，使 DHCP服务器2 可达 DHCP服务器1 的所有接口
ip route-static 192.168.2.0 255.255.255.0 192.168.1.1
ip route-static 192.168.3.0 255.255.255.0 192.168.1.1`,
};

const MODE_NAME = { check: '只读预检（不改设备）', apply: '下发配置 + 保存 + 验收', verify: '只验收（不改设备）' };
const KIND_NAME = { router: '路由器', switch: '交换机', unknown: '未知型号' };
// 等 PC 取得地址的最长时间（毫秒）。环境变量 LAB7_PC_WAIT_MS 可改，设 0 也算数（离线自测用）
export const PC_WAIT_MS = process.env.LAB7_PC_WAIT_MS === undefined ? 45000 : Number(process.env.LAB7_PC_WAIT_MS);

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const role = (port) => TOPO.find((d) => d.port === port)?.role ?? '';
const indent = (text) => String(text).trimEnd().split('\n').map((l) => `     ${l}`).join('\n');

// 在设备上执行一条查询命令并取回显。连不上设备、或执行中途断开时抛错。
export async function query(call, port, command) {
  const r = await call('device_exec', { target: String(port), command });
  if (typeof r.data === 'string') throw new Error(`端口 ${port}（${role(port)}）连接失败：${r.data}`);
  const row = r.data.results[0];
  if (row.err) throw new Error(`端口 ${port}（${role(port)}）执行 "${command}" 中断：${row.err}`);
  return { out: row.output ?? '', isError: !!row.isError, notes: r.data.notes ?? [] };
}

const IFACE_RE = /^(?:GigabitEthernet|Ethernet|GE|Vlanif|MEth|NULL|Loop-?back)\S*$/i;

// 从 display ip interface brief（路由器）/ display interface brief（交换机）的回显里取接口的
// 物理/协议状态。两种设备的列顺序不同（路由器接口名在前、交换机接口名在后），
// 所以按"这一行里的接口名 + up/down 词"来认。
export function parseIfaces(text) {
  const map = {};
  for (const line of String(text).split('\n')) {
    const toks = line.trim().split(/\s+/);
    const name = toks.find((t) => IFACE_RE.test(t));
    if (!name) continue;
    const states = toks.filter((t) => /^(?:\*|#)?down$|^up/.test(t));
    if (states.length >= 2) map[name] = { phy: states[0], proto: states[1] };
  }
  return map;
}

export function detectKind(versionOut) {
  if (/\bAR\s?-?\d{3,4}\b/i.test(versionOut)) return 'router';
  if (/\bS\d{4}\b/.test(versionOut)) return 'switch';
  return 'unknown';
}

function modelOf(versionOut) {
  return versionOut.split('\n').find((l) => /\bAR\s?-?\d{3,4}\b|\bS\d{4}\b/i.test(l))?.trim() ?? '（型号未知）';
}

// 地址池回显（display ip pool … [used]；格式取自 2026-11-27 真机 AR2220）里取三样东西：
//   used    已分配个数：优先用汇总行 "Start End Total Used Idle(Expired) Conflict Disable" 的 Used 列
//   disable 被排除（禁用）的地址个数：同一行的 Disable 列
//   ips     已分配的客户端地址：以 IP 开头、且带 MAC 地址的条目行（池信息里的网关等不带 MAC）
const ROW_RE = /^\s*(\d+\.\d+\.\d+\.\d+)\b[^\n]*\b[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}\b/i;
const RANGE_RE = /^\s*(\d+\.\d+\.\d+\.\d+)\s+(\d+\.\d+\.\d+\.\d+)\s+(\d+)\s+(\d+)\s+(\d+)\(\d+\)\s+(\d+)\s+(\d+)/m;

export function poolInfo(out) {
  const text = String(out);
  const rows = text.split('\n').filter((l) => ROW_RE.test(l));
  const range = RANGE_RE.exec(text);
  return {
    used: range ? Number(range[4]) : rows.length,
    disable: range ? Number(range[7]) : null,
    ips: [...new Set(rows.map((row) => ROW_RE.exec(row)[1]))],
  };
}

// 地址是否落在 192.168.3.10~20（留给服务器、不对外分配的那一段）
function inReserved(ip) {
  const m = /^192\.168\.3\.(\d+)$/.exec(ip);
  return !!m && Number(m[1]) >= 10 && Number(m[1]) <= 20;
}

function parseLease(text) {
  const l = /Lease\s*:\s*([^\r\n]+)/i.exec(text)?.[1] ?? '';
  const pick = (re) => Number(re.exec(l)?.[1] ?? 0);
  return { days: pick(/(\d+)\s*Days?/i), hours: pick(/(\d+)\s*Hours?/i), minutes: pick(/(\d+)\s*Minutes?/i), text: l.trim() };
}

async function ping(call, port, ip, count = 3) {
  let out;
  try {
    out = (await query(call, port, `ping -c ${count} ${ip}`)).out;
  } catch (e) {
    return { ok: false, why: e.message };
  }
  const sent = /(\d+)\s*packet\(s\)\s*transmitted/i.exec(out)?.[1];
  const got = /(\d+)\s*packet\(s\)\s*received/i.exec(out)?.[1];
  return { ok: !!sent && sent === got && Number(got) === count, sent, got };
}

export async function verify(call, say) {
  say('\n⑥ 验收');
  const results = [];
  const mark = (ok, text, detail = '') => {
    results.push(ok);
    say(`   ${ok ? '√' : '×'} ${text}${detail ? `（${detail}）` : ''}`);
  };

  say('\n   需求2：DHCP服务器2 可达 DHCP服务器1 的全部接口');
  for (const ip of ['192.168.1.1', '192.168.2.1', '192.168.3.1']) {
    const p = await ping(call, 2000, ip);
    mark(p.ok, `DHCP服务器2 ping ${ip}`, p.ok ? '通' : p.why ?? `未通（发出 ${p.sent ?? "?"}，收到 ${p.got ?? 0}）`);
  }

  // 地址池：等 PC 取得地址
  const P1 = 'display ip pool interface GigabitEthernet0/0/1 used';
  const P3 = 'display ip pool name LAN3 used';
  say(`\n   等 PC 通过 DHCP 取得地址（最多 ${Math.round(PC_WAIT_MS / 1000)} 秒）…`);
  let a;
  let b;
  const deadline = Date.now() + PC_WAIT_MS;
  for (;;) {
    a = await query(call, 2001, P1);
    b = await query(call, 2000, P3);
    if (a.isError || b.isError || (poolInfo(a.out).used >= 2 && poolInfo(b.out).used >= 2) || Date.now() > deadline) break;
    await sleep(3000);
  }
  const p1cfg = await query(call, 2001, 'display ip pool interface GigabitEthernet0/0/1');
  const p3cfg = await query(call, 2000, 'display ip pool name LAN3');
  // 这个版本的 display ip pool 不列出排除地址段，所以改查设备配置里的那一条
  const excl = await query(call, 2000, 'display current-configuration | include excluded-ip-address');
  const A = poolInfo(a.out);
  const B = poolInfo(b.out);
  const P3CFG = poolInfo(p3cfg.out);
  say(`\n   [DHCP服务器1] ${P1}\n${indent(a.out)}\n\n   [DHCP服务器1] display ip pool interface GigabitEthernet0/0/1\n${indent(p1cfg.out)}`);
  say(`\n   [DHCP服务器2] ${P3}\n${indent(b.out)}\n\n   [DHCP服务器2] display ip pool name LAN3\n${indent(p3cfg.out)}`);
  say(`\n   [DHCP服务器2] display current-configuration | include excluded-ip-address\n${indent(excl.out)}`);

  say('\n   需求3：PC1、PC2 由 DHCP服务器1 以接口方式分配地址');
  const aOK = !a.isError;
  const bOK = !b.isError;
  mark(aOK && A.used >= 2, 'PC1、PC2 已取得地址', aOK ? `已分配 ${A.used} 个` : '这台设备不支持该查询命令');
  mark(aOK && /192\.168\.2\.100\b[^\n]*5489-9899-5045/i.test(a.out), 'PC2 固定获得 192.168.2.100');
  mark(/114\.114\.114\.114/.test(p1cfg.out), '下发的 DNS 为 114.114.114.114');

  say('\n   需求4：PC3、PC4 由 DHCP服务器2 分配地址');
  mark(bOK && B.used >= 2, 'PC3、PC4 已取得地址', bOK ? `已分配 ${B.used} 个` : '这台设备不支持该查询命令');
  mark(/excluded-ip-address\s+192\.168\.3\.10\s+192\.168\.3\.20\b/.test(excl.out), '192.168.3.10~20 已排除，不对外分配',
    P3CFG.disable === null ? '设备配置里有这一条' : `设备配置里有这一条；地址池显示禁用 ${P3CFG.disable} 个地址`);
  const lease = parseLease(p3cfg.out);
  mark(lease.text !== '' && lease.days === 0 && lease.hours === 2 && lease.minutes === 0,
    '192.168.3.0/24 的租期为 2 小时', lease.text ? `设备上是 ${lease.text}` : '回显里读不到租期');
  mark(bOK && !B.ips.some(inReserved), '已分配的地址都不在 192.168.3.10~20 段内');

  say('\n   PC 连通性');
  for (const ip of A.ips.filter((ip) => ip.startsWith('192.168.2.'))) {
    const p = await ping(call, 2001, ip, 2);
    mark(p.ok, `DHCP服务器1 ping ${ip}`, p.ok ? '通' : p.why ?? `未通（收到 ${p.got ?? 0}）`);
  }
  for (const ip of B.ips.filter((ip) => ip.startsWith('192.168.3.'))) {
    const p = await ping(call, 2000, ip, 2);
    mark(p.ok, `DHCP服务器2 ping ${ip}（跨网段，经中继与静态路由）`, p.ok ? '通' : p.why ?? `未通（收到 ${p.got ?? 0}）`);
  }

  const failed = results.filter((x) => !x).length;
  say(`\n结论：${failed ? `${failed} 项未通过` : '全部验收项通过'}`);
  if (!(aOK && A.used >= 2) || !(bOK && B.used >= 2)) {
    say('PC 没拿到地址时先检查：在 eNSP 里双击每台 PC → 基础配置 → IPv4 选「DHCP」→ 点「应用」。');
  }
  return failed ? 1 : 0;
}

// run 是整个用例的入口：call 是 EnspPV-mcp 的工具调用，say 负责输出每一行。返回退出码。
export async function run(call, mode, say) {
  say(`模式：${MODE_NAME[mode]}`);

  // ① 扫描
  say('\n① 扫描 console 端口 2000-2003');
  const scan = (await call('device_scan', { from: 2000, to: 2003 })).data;
  const found = scan.found ?? [];
  const have = new Set(found.map((d) => d.port));
  for (const d of found) {
    const tags = [d.needsAuth ? '需要账号密码' : '', d.firstBoot ? '新开机的路由器，已代答停止 Auto-Config' : ''].filter(Boolean);
    say(`   端口 ${d.port}：${d.name || '（还没有出现提示符，可能仍在启动）'}${tags.length ? `（${tags.join('；')}）` : ''}`);
  }
  const missing = TOPO.filter((d) => !have.has(d.port)).map((d) => `${d.port}（${d.role}）`);
  if (missing.length) {
    say(`   没扫到：${missing.join('、')}`);
    say('\n结论：4 台网络设备没有全部开机。请在 eNSP 里打开拓扑 → 框选全部设备 → 右键 → 启动，等图标全变绿后重试。');
    return 2;
  }

  // ② 型号与接线（只读）：确认"端口 → 设备"与拓扑一致，配置才不会下错设备
  say('\n② 核对设备型号与接线（只读）');
  let blocked = false;
  for (const d of TOPO) {
    let v;
    try {
      v = await query(call, d.port, 'display version');
    } catch (e) {
      say(`   × ${e.message}`);
      blocked = true;
      continue;
    }
    const kind = detectKind(v.out);
    if (kind !== d.kind) {
      say(`   × 端口 ${d.port} 上应是${KIND_NAME[d.kind]}（${d.role}），实际是${KIND_NAME[kind]}：${modelOf(v.out)}`);
      blocked = true;
      continue;
    }
    for (const n of v.notes) say(`   端口 ${d.port}：${n}`);
    say(`   端口 ${d.port}：${modelOf(v.out)}（${d.role}）`);

    let brief;
    try {
      brief = await query(call, d.port, d.kind === 'router' ? 'display ip interface brief' : 'display interface brief');
    } catch (e) {
      say(`     × ${e.message}`);
      blocked = true;
      continue;
    }
    if (brief.isError) {
      say(`     × 读不到接口状态：${brief.out.trim().split('\n').pop() ?? ''}`);
      blocked = true;
      continue;
    }
    const st = parseIfaces(brief.out);
    for (const name of [...d.mustUp, ...(d.wantUp ?? [])]) {
      const need = d.mustUp.includes(name);
      const s = st[name];
      const link = LINK[`${d.port}:${name}`] ? `，链路：${LINK[`${d.port}:${name}`]}` : '';
      if (!s) {
        say(`     ? 回显里找不到接口 ${name}${link}`);
        if (need) blocked = true;
      } else if (s.phy !== 'up') {
        say(`     ${need ? '×' : '!'} ${name} 没 up（${s.phy}/${s.proto}）${link}`);
        if (need) blocked = true;
      } else {
        say(`     √ ${name} up${link}`);
      }
    }
  }
  if (blocked) {
    say('\n结论：前置条件不满足，没有改动任何设备。请确认 4 台网络设备都已启动、连线与原拓扑一致（等图标变绿）后重试。');
    return 2;
  }

  // ③ 展示配置
  say('\n③ 将下发的配置（两台交换机保持默认，无需配置）');
  for (const port of [2001, 2000]) {
    say(`\n   ── ${role(port)}（端口 ${port}）──`);
    say(CONFIG[port].split('\n').map((l) => `   ${l}`).join('\n'));
  }
  if (mode === 'check') {
    say('\n结论：预检通过，可以正式下发（加 --apply）。');
    return 0;
  }
  if (mode === 'verify') return verify(call, say);

  // ④ 下发：先 DHCP服务器1（中继），再 DHCP服务器2；任一设备出错即停，不保存
  say('\n④ 下发配置');
  for (const port of [2001, 2000]) {
    const r = await call('device_push_config', { target: String(port), config: CONFIG[port] });
    if (typeof r.data === 'string') {
      say(`   × ${r.data}`);
      say('\n结论：配置下发失败，已停止。把上面的输出发给我。');
      return 1;
    }
    for (const n of r.data.notes ?? []) say(`   端口 ${port}：${n}`);
    const bad = (r.data.results ?? []).find((x) => x.isError || x.err);
    if (r.isError || r.data.stoppedEarly || bad) {
      say(`   × 端口 ${port}（${role(port)}）下发中断：`);
      if (bad) say(`     停在命令：${bad.command}\n     设备回显：${(bad.output || bad.err || '').trim() || '（无）'}`);
      say('\n结论：配置下发失败，已停止。已生效的部分没有保存（设备重启即恢复）。把上面的输出发给我。');
      return 1;
    }
    say(`   √ 端口 ${port}（${role(port)}）：${r.data.results.length} 条命令全部生效`);
  }

  // ⑤ 保存
  say('\n⑤ 保存配置');
  for (const port of [2001, 2000]) {
    const r = await call('device_save', { target: String(port) });
    if (r.isError || typeof r.data === 'string' || r.data.saved !== true) {
      const why = typeof r.data === 'string' ? r.data : (r.data?.error || r.data?.output || '').trim();
      say(`   × 端口 ${port}（${role(port)}）保存失败：${why}`);
      say('\n结论：配置已下发但保存未成功（设备重启后会丢）。把上面的输出发给我。');
      return 1;
    }
    say(`   √ 端口 ${port}（${role(port)}）：已保存`);
  }

  const code = await verify(call, say);
  say('\n接下来（需要你手动做）：在 eNSP 里按 Ctrl+S 保存拓扑——设备配置是随拓扑文件一起保存的。');
  return code;
}

// 直接运行本文件时才启动服务器；被别的脚本 import 时只导出函数。
if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  const argv = process.argv.slice(2);
  const mode = argv.includes('--apply') ? 'apply' : argv.includes('--verify') ? 'verify' : 'check';
  const outIdx = argv.indexOf('--out');
  const outFile = outIdx >= 0 ? argv[outIdx + 1] : '';

  const lines = [];
  const say = (s = '') => {
    console.log(s);
    lines.push(s);
  };
  let code = 1;
  const mcp = await startMCP('lab7');
  try {
    code = await run(mcp.call, mode, say);
  } catch (e) {
    say(`\n脚本异常：${e.message}`);
  } finally {
    mcp.close();
    if (outFile) {
      fs.mkdirSync(path.dirname(path.resolve(outFile)), { recursive: true });
      fs.writeFileSync(outFile, `${lines.join('\n')}\n`, 'utf8');
      console.log(`\n已另存一份：${path.resolve(outFile)}`);
    }
  }
  process.exitCode = code;
}

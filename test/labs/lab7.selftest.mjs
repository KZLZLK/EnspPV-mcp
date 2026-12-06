// lab7.mjs 的离线自测：用假设备数据把脚本的各条路径跑一遍，不连任何设备、不启动 EnspPV-mcp.exe。
// 假回显的格式取自 2026-11-27 在真机（eNSP：AR2220 V200R003C00、S5700 V200R001C00）上抓到的样本；
// 其中"地址池已分配条目表"当时还没在真机上见过（PC 尚未取得地址），是按华为惯用格式写的，
// 真机上若有出入，以真机为准并同步更新这里。
// 运行：node test/labs/lab7.selftest.mjs
import assert from 'node:assert/strict';

process.env.LAB7_PC_WAIT_MS = '0'; // 不等 PC；必须在 import lab7.mjs 之前设置
const lab7 = await import('./lab7.mjs');

// ---- 真机回显样本 ----
const AR_VERSION = [
  'Huawei Versatile Routing Platform Software',
  'VRP (R) software, Version 5.130 (AR2200 V200R003C00)',
  'Copyright (C) 2011-2012 HUAWEI TECH CO., LTD',
  'Huawei AR2220 Router uptime is 0 week, 0 day, 0 hour, 8 minutes',
  'BKP 0 version information: ',
  '1. PCB      Version  : AR01BAK2A VER.NC',
].join('\n');
const S_VERSION = [
  'Huawei Versatile Routing Platform Software',
  'VRP (R) software, Version 5.110 (S5700 V200R001C00)',
  'Copyright (C) 2000-2011 HUAWEI TECH CO., LTD',
  'Quidway S5700-28C-HI Routing Switch uptime is 0 week, 0 day, 0 hour, 9 minutes',
].join('\n');

const GE = ['GigabitEthernet0/0/0', 'GigabitEthernet0/0/1', 'GigabitEthernet0/0/2'];
// down 里是 "端口:接口名"
const briefRouter = (port, down, applied) => [
  '*down: administratively down',
  '^down: standby',
  '(l): loopback',
  '(s): spoofing',
  'The number of interface that is UP in Physical is 1',
  'The number of interface that is DOWN in Physical is 3',
  'The number of interface that is UP in Protocol is 1',
  'The number of interface that is DOWN in Protocol is 3',
  '',
  'Interface                         IP Address/Mask      Physical   Protocol  ',
  ...GE.map((n, i) => {
    const s = down.includes(`${port}:${n}`) ? 'down' : 'up';
    const ip = applied ? [port === 2001 ? '192.168.1.1/24' : '192.168.1.2/24', '192.168.2.1/24', '192.168.3.1/24'][i] : 'unassigned';
    return `${n.padEnd(35)}${ip.padEnd(21)}${s.padEnd(11)}${s}`;
  }),
  'NULL0                             unassigned           up         up(s)',
].join('\n');
const briefSwitch = (port, down) => [
  'PHY: Physical',
  '*down: administratively down',
  '(l): loopback',
  '(s): spoofing',
  '(b): BFD down',
  '(e): ETHOAM down',
  '(dl): DLDP down',
  '(d): Dampening Suppressed',
  'InUti/OutUti: input utility/output utility',
  'Interface                   PHY   Protocol InUti OutUti   inErrors  outErrors',
  ...['GigabitEthernet0/0/1', 'GigabitEthernet0/0/2', 'GigabitEthernet0/0/3'].map((n) => {
    const s = down.includes(`${port}:${n}`) ? 'down' : 'up';
    return `${n.padEnd(29)}${s.padEnd(7)}${s.padEnd(10)}0%     0%          0          0`;
  }),
].join('\n');

const PC_IPS = ['192.168.2.254', '192.168.2.100', '192.168.3.254', '192.168.3.253']; // PC1..PC4
const PC_MACS = {
  '192.168.2.254': '5489-987a-6c6c',
  '192.168.2.100': '5489-9899-5045',
  '192.168.3.254': '5489-98e8-745c',
  '192.168.3.253': '5489-9831-0e66',
};

function pingOut(ip, count, ok) {
  return [
    `PING ${ip}: 56  data bytes, press CTRL_C to break`,
    ...Array.from({ length: count }, (_, i) => (ok ? `    Reply from ${ip}: bytes=56 Sequence=${i + 1} ttl=255 time=10 ms` : '    Request time out')),
    '',
    `  --- ${ip} ping statistics ---`,
    `    ${count} packet(s) transmitted`,
    `    ${ok ? count : 0} packet(s) received`,
    `    ${ok ? '0.00' : '100.00'}% packet loss`,
  ].join('\n');
}

// 地址池回显（真机格式）：isLAN3 决定网关/租期那些行；usedIPs 是已分配的客户端
function poolOut(isLAN3, usedIPs) {
  const head = [
    `Pool-name      : ${isLAN3 ? 'LAN3' : 'GigabitEthernet0/0/1'}`,
    '  Pool-No        : 0',
    `  Lease          : ${isLAN3 ? '0 Days 2 Hours 0 Minutes' : '1 Days 0 Hours 0 Minutes'}`,
    '  Domain-name    : -',
    `  DNS-server0    : ${isLAN3 ? '-' : '114.114.114.114'}               `,
    '  NBNS-server0   : -               ',
    '  Netbios-type   : -               ',
    '  Position       : Local           Status           : Unlocked',
    `  Gateway-0      : ${isLAN3 ? '192.168.3.1' : '192.168.2.1'}     `,
    '  Mask           : 255.255.255.0',
    '  VPN instance   : --',
    ' -----------------------------------------------------------------------------',
    '         Start           End     Total  Used  Idle(Expired)  Conflict  Disable',
    ' -----------------------------------------------------------------------------',
    `     ${isLAN3 ? '192.168.3.1   192.168.3.254' : '192.168.2.1   192.168.2.254'}   253     ${usedIPs.length}        ${242 - usedIPs.length}(0)         0       ${isLAN3 ? 11 : 0}`,
    ' -----------------------------------------------------------------------------',
  ];
  if (usedIPs.length) {
    head.push(
      '  Position: IP           Type       MAC           Lease-end',
      '  -------------------------------------------------------------------',
      ...usedIPs.map((ip) => `  ${ip.padEnd(17)}${ip === '192.168.2.100' ? 'Static' : 'Dynamic'}    ${PC_MACS[ip]}   2026-11-27 02:15:00`),
      `  Total:${usedIPs.length}`,
    );
  }
  return head.join('\n');
}

const P1_USED = 'display ip pool interface GigabitEthernet0/0/1 used';
const P1_CFG = 'display ip pool interface GigabitEthernet0/0/1';
const P3_USED = 'display ip pool name LAN3 used';
const P3_CFG = 'display ip pool name LAN3';
const EXCL = 'display current-configuration | include excluded-ip-address';

// ---- 假的 MCP：按端口/命令返回上面的回显，并记下调用过哪些工具 ----
function fakeWorld({ missing = [], down = [], kindSwap = false, pcs = 0, pushFail = false, applied = false, excluded = true } = {}) {
  const calls = [];
  let isApplied = applied;
  return {
    calls,
    async call(name, args) {
      calls.push(name);
      if (name === 'device_scan') {
        const found = lab7.TOPO
          .filter((d) => d.port >= args.from && d.port <= args.to && !missing.includes(d.port))
          .map((d) => ({ port: d.port, name: 'Huawei', needsAuth: false, firstBoot: d.kind === 'router' }));
        return { isError: false, data: { found, count: found.length, note: '' } };
      }
      if (name === 'device_push_config') {
        if (pushFail) {
          return {
            isError: true,
            data: {
              stoppedEarly: true,
              results: [{ command: 'dhcp enable', output: "     ^\nError: Unrecognized command found at '^' position.", isError: true }],
            },
          };
        }
        isApplied = true;
        return { isError: false, data: { stoppedEarly: false, results: [{ command: 'sysname …', output: '' }], notes: ['已应答 y 停止 Auto-Config（全新开机路由器的首次登录提问）'] } };
      }
      if (name === 'device_save') {
        return { isError: false, data: { saved: true, output: 'Configuration file had been saved successfully' } };
      }

      const port = Number(args.target);
      const cmd = args.command;
      const d = lab7.TOPO.find((x) => x.port === port);
      const isRouter = (d.kind === 'router') !== kindSwap;
      const n1 = Math.min(pcs, 2);
      const n3 = Math.max(0, Math.min(pcs, 4) - 2);
      const table = {
        'display version': isRouter ? AR_VERSION : S_VERSION,
        'display ip interface brief': briefRouter(port, down, isApplied),
        'display interface brief': briefSwitch(port, down),
        [P1_USED]: poolOut(false, isApplied ? PC_IPS.slice(0, n1) : []),
        [P3_USED]: poolOut(true, isApplied ? PC_IPS.slice(2, 2 + n3) : []),
        [P1_CFG]: poolOut(false, []),
        [P3_CFG]: poolOut(true, []),
        [EXCL]: isApplied && excluded ? 'excluded-ip-address 192.168.3.10 192.168.3.20' : '',
      };
      let out = table[cmd];
      if (out === undefined && cmd.startsWith('ping')) {
        const ip = cmd.split(' ').pop();
        const count = Number(/-c (\d+)/.exec(cmd)?.[1] ?? 3);
        const pc = PC_IPS.indexOf(ip);
        out = pingOut(ip, count, isApplied && (pc < 0 || pc < pcs));
      }
      return { isError: false, data: { results: [{ command: cmd, output: out ?? '', isError: out === undefined }] } };
    },
  };
}

// ---- 场景 ----
const scenarios = [
  { name: '预检通过', opts: {}, modes: ['check'], want: 0, has: '预检通过', notCalled: ['device_push_config', 'device_save'] },
  { name: '下发 + 验收全部通过', opts: { pcs: 4 }, modes: ['apply'], want: 0, has: '全部验收项通过', called: ['device_push_config', 'device_save'] },
  { name: '只验收：已配置且 PC 都拿到地址', opts: { pcs: 4, applied: true }, modes: ['verify'], want: 0, has: '全部验收项通过', notCalled: ['device_push_config', 'device_save'] },
  { name: 'PC 没设成 DHCP：下发成功但验收不过，并提示去设 DHCP', opts: { pcs: 0 }, modes: ['apply'], want: 1, has: 'IPv4 选「DHCP」' },
  { name: 'PC3/PC4 没拿到地址（跨网段）', opts: { pcs: 2 }, modes: ['apply'], want: 1, has: '× PC3、PC4 已取得地址' },
  { name: '设备上没有排除地址段：验收不过', opts: { pcs: 4, excluded: false }, modes: ['verify'], want: 1, has: '× 192.168.3.10~20 已排除' },
  { name: '少开一台设备：预检和下发都拒绝', opts: { missing: [2003] }, modes: ['check', 'apply'], want: 2, has: '没有全部开机', notCalled: ['device_push_config', 'device_save'] },
  { name: '交换机上联口没 up：拒绝下发', opts: { down: ['2002:GigabitEthernet0/0/1'] }, modes: ['apply'], want: 2, has: 'LSW1 ↔ DHCP服务器1', notCalled: ['device_push_config', 'device_save'] },
  { name: 'PC 侧端口没 up：只提醒，不拦截', opts: { down: ['2002:GigabitEthernet0/0/2'] }, modes: ['check'], want: 0, has: '! GigabitEthernet0/0/2 没 up' },
  { name: '端口上的设备型号对不上：拒绝下发', opts: { kindSwap: true }, modes: ['apply'], want: 2, has: '实际是', notCalled: ['device_push_config', 'device_save'] },
  { name: '设备报错：中断下发且不保存', opts: { pushFail: true }, modes: ['apply'], want: 1, has: '下发中断', notCalled: ['device_save'] },
];

let failed = 0;
for (const s of scenarios) {
  for (const mode of s.modes) {
    const w = fakeWorld(s.opts);
    const out = [];
    let code = '（抛出异常）';
    try {
      code = await lab7.run(w.call, mode, (line) => out.push(line));
    } catch (e) {
      out.push(`异常：${e.stack ?? e.message}`);
    }
    const text = out.join('\n');
    const problems = [];
    if (code !== s.want) problems.push(`退出码应为 ${s.want}，实际 ${code}`);
    if (!text.includes(s.has)) problems.push(`输出里应有「${s.has}」`);
    for (const n of s.notCalled ?? []) if (w.calls.includes(n)) problems.push(`不应调用 ${n}`);
    for (const n of s.called ?? []) if (!w.calls.includes(n)) problems.push(`应调用 ${n}`);
    if (problems.length) {
      failed++;
      console.log(`× [${s.name} / ${mode}] ${problems.join('；')}\n----- 输出 -----\n${text}\n----------------`);
    } else {
      console.log(`√ [${s.name} / ${mode}] 退出码 ${code}`);
    }
  }
}

// ---- 纯解析函数（用真机回显样本）----
const checks = [
  ['路由器接口状态（配置前，unassigned）', () => assert.deepEqual(
    lab7.parseIfaces(briefRouter(2000, ['2000:GigabitEthernet0/0/2'], false)),
    {
      'GigabitEthernet0/0/0': { phy: 'up', proto: 'up' },
      'GigabitEthernet0/0/1': { phy: 'up', proto: 'up' },
      'GigabitEthernet0/0/2': { phy: 'down', proto: 'down' },
      NULL0: { phy: 'up', proto: 'up(s)' },
    })],
  ['路由器接口状态（配置后，带 IP）', () => assert.deepEqual(
    lab7.parseIfaces(briefRouter(2001, ['2001:GigabitEthernet0/0/1'], true)),
    {
      'GigabitEthernet0/0/0': { phy: 'up', proto: 'up' },
      'GigabitEthernet0/0/1': { phy: 'down', proto: 'down' },
      'GigabitEthernet0/0/2': { phy: 'up', proto: 'up' },
      NULL0: { phy: 'up', proto: 'up(s)' },
    })],
  ['交换机接口状态', () => assert.deepEqual(
    lab7.parseIfaces(briefSwitch(2003, ['2003:GigabitEthernet0/0/1'])),
    {
      'GigabitEthernet0/0/1': { phy: 'down', proto: 'down' },
      'GigabitEthernet0/0/2': { phy: 'up', proto: 'up' },
      'GigabitEthernet0/0/3': { phy: 'up', proto: 'up' },
    })],
  ['地址池（还没有客户端）：used=0，disable=11', () => assert.deepEqual(
    lab7.poolInfo(poolOut(true, [])),
    { used: 0, disable: 11, ips: [] })],
  ['地址池（两个客户端）：used=2，地址取自条目行', () => assert.deepEqual(
    lab7.poolInfo(poolOut(false, ['192.168.2.254', '192.168.2.100'])),
    { used: 2, disable: 0, ips: ['192.168.2.254', '192.168.2.100'] })],
];
for (const [name, fn] of checks) {
  try {
    fn();
    console.log(`√ 解析：${name}`);
  } catch (e) {
    failed++;
    console.log(`× 解析：${name}\n${e.message}`);
  }
}

console.log(failed ? `\n${failed} 项失败` : '\n全部通过');
process.exitCode = failed ? 1 : 0;

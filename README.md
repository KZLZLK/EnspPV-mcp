# EnspPV-mcp

> 轻量化的华为 eNSP MCP 服务器：**单个 exe，解压即用**，让 AI 客户端（Claude Code / DSH / WorkBuddy / CodeBuddy 等）通过标准 MCP 协议直接操作 eNSP 里的网络设备、生成与解析 `.topo` 拓扑文件。当前版本 **0.4.1**。

- 面向华为 eNSP 1.3.00（配 VirtualBox 5.2.x）
- 无 Python、无虚拟环境、无安装器；删除 exe 和同目录的 `data/` 即卸载干净，适合公共电脑
- 不执行外部程序；网络只连本机 `127.0.0.1`；文件读写限定在沙箱内

---

## 目录

1. [能做什么（15 个工具）](#一能做什么15-个工具)
2. [快速开始](#二快速开始)
3. [典型流程](#三典型流程)
4. [WLAN 实验流程（直连二层漫游）](#四wlan-实验流程直连二层漫游)
5. [config_draft 示例](#五config_draft-示例)
6. [没有 CLI 的设备（重要）](#六没有-cli-的设备重要)
7. [型号支持](#七型号支持)
8. [安全设计](#八安全设计)
9. [代码结构（教科书式注释）](#九代码结构教科书式注释)
10. [开发与检查](#十开发与检查)
11. [更新日志](#十一更新日志)
12. [许可](#十二许可)

---

## 一、能做什么（15 个工具）

| 分类 | 工具 | 说明 |
|---|---|---|
| 设备 | `device_scan` | 扫描 console 端口（2000–2210）发现已开机的设备；可选 `topo` 参数按 `.topo` 校正设备名/型号，并把无 console 的终端列为 `guiOnly`（带 MAC） |
| 设备 | `device_exec` | 执行查询命令（自动翻页、清理回显；遇确认框即停） |
| 设备 | `device_push_config` | 下发配置（`#` 开头为注释；下发前自动逐级 `return` 回用户视图；默认遇错停止；可选 `answer_confirm` 自动应答 `[y/n]` 确认框；可选保存并带 busy 重试） |
| 设备 | `device_save` | 保存配置（先自动回到用户视图；兼容 `[Y/N]` 与 `(y/n)[n]`；`System is busy` 退避重试 3 次；返回 `saved/busy/retryCount/lastError/verified`） |
| 设备 | `device_batch` | 多台设备并发下发，单台失败不影响其他；支持认证、`answer_confirm`、保存重试 |
| 设备 | `env_report` | 环境体检：eNSP/VirtualBox 版本、镜像注册、Hyper-V 冲突、运行状态 |
| 设备 | `echo` | 通路调试 |
| 拓扑 | `topo_models` | 列出 47 个设备型号及接口构成（槽位/类型/数量）、console 口与结构来源 |
| 拓扑 | `topo_info` | 解析 `.topo`：设备（含 `mac`/`console`/`cli`/`configVia`/`guiOnly`/`hint`）、console 端口、连线与接口名 |
| 拓扑 | `topo_create` | 按规格生成 `.topo`（自动分配端口/MAC/布局） |
| 拓扑 | `topo_export` | 导出 Mermaid 图 / CSV（设备表 + 连线表） |
| 验收 | `lab_verify` | 规则式验收：包含/不包含/正则/最少次数/设备可达（`reachable`）→ PASS/FAIL；支持认证设备 |
| 验收 | `trace_report` | 命令留痕：最近下发记录 + 按设备（端口）汇总 |
| 任务 | `config_draft` | 生成 VLAN/DHCP/OSPF/VRRP/静态路由/WLAN（单台 AC 侧）配置草案；可选 `structured:true` 返回 `{kind,text,needsConfirm,confirmLines}` |
| 任务 | `lab_template` | 内置校园网标准拓扑（13 台）一键保存 |

---

## 二、快速开始

1. 把 `EnspPV-mcp.exe` 放到任意目录（建议固定，例如 `D:\Tools\EnspPV-mcp\`）。
2. 在 AI 客户端的 MCP 配置里加一段（以 Claude Code / DSH / WorkBuddy 的 `mcpServers` 格式为例）：

```json
{
  "mcpServers": {
    "EnspPV-mcp": {
      "command": "D:/Tools/EnspPV-mcp/EnspPV-mcp.exe",
      "args": ["--workdir", "D:/work"]
    }
  }
}
```

`--workdir` 是拓扑文件的读写范围（不写则默认 exe 所在目录）。作业文件在别的盘时用它指过去。

3. 打开 eNSP，打开拓扑，全选设备启动，等图标变绿。
4. 在对话里让 AI 先 `topo_info`（看拓扑里有哪些设备、哪些是 `guiOnly`）→ `device_scan`（可传 `topo` 校正设备名）→ 再干活。

常用启动参数：

| 参数 | 作用 |
|---|---|
| `--workdir <目录>` | 拓扑文件沙箱根目录（默认 exe 目录） |
| `--no-trace` | 关闭命令留痕（默认开启，写 `data/trace/commands.jsonl`，8 MB 轮转） |
| `--version` | 打印版本 |

运行数据（`data/registry.json`、`data/trace/`）写在 exe 同目录；卸载时删除 exe 与 `data/` 即可。

---

## 三、典型流程

```
topo_info（看设备/连线/guiOnly）→ device_scan（传 topo 校正设备名）
→ config_draft（生成草案供审阅）→ device_push_config / device_batch（每台下发，必要时 answer_confirm=true）
→ device_save → lab_verify（按规则验收，拿到 PASS/FAIL）→ trace_report（留痕备查）
```

**几个重要约定**

- 控制台当前视图**跨连接保留**：`device_push_config` / `device_save` 会自动逐级 `return` 回用户视图，避免 `Unrecognized command` / `Incomplete command`。
- 下发中途停止（命令报错或停在确认框）时**不会保存**半截配置。
- 命令留痕写入前自动脱敏 `pass-phrase` / `password` / `secret` / `cipher` / `community` 等口令参数。

---

## 四、WLAN 实验流程（直连二层漫游）

1. `topo_info` 读拓扑文件（路径相对 `--workdir`；实际解压后的路径可能是 `WLAN (32)/WLAN/WLAN.topo` 这类带序号的名字，先确认路径）：AC1/AC2（AC6605）、LSW1/LSW2（S5700）、AP1/AP2（AP5030，`configVia: "ac"`）、STA1/STA2（`guiOnly: true`，带 MAC）。
2. `device_scan` 传 `topo`（路径与 `topo_info` 一致）：注册表里的 2004/2005 从 `Huawei` 校正为 `AP1`/`AP2`，旧名保留为别名，STA1/STA2 记入 `guiOnly`。
3. `config_draft` 用 `kind: "wlan-ac"` 生成 AC 侧草案（`capwap source interface`、域管理模板、安全/SSID/VAP 模板、AP 组、AP 认证、可选漫游组）。**每台 AC 各生成一份，`aps` 只填该 AC 管理的 AP**；含 `[需确认]` 的命令上方有 `# [需确认]` 注释，文本末尾固定提示必须 `answer_confirm=true`；需要程序化处理时传 `structured:true` 拿 `{kind,text,needsConfirm,confirmLines}`。
4. `device_push_config` 下发时传 `answer_confirm: true`：AC 上改国家码 / 把 AP 加入 AP 组的警告会自动答 `y`（`[y/n/c]` 三选一不代答并明确报“无法自动代答，请人工处理”，每条命令最多应答 3 次）；默认 `false` 会中止并报告确认框原文。下发前会自动逐级 `return` 回用户视图（上次停在系统视图或 WLAN 子视图也不怕）。
5. 让用户在 eNSP 里双击 `STA1`、`STA2`，选 SSID `gok-student`、输示例密码 `Example@123` 连接（MCP 不能代做；实际密码以实验要求为准）。
6. `device_save` 保存：自动回用户视图、兼容 `[Y/N]` 与 `(y/n)[n]`、`System is busy` 退避重试 3 次，结果带 `saved/busy/retryCount/lastError/verified`（`verified` 来自 `dir flash:` 里的 `vrpcfg.zip`）。
7. `lab_verify`：在 AC 上执行 `display ap all`（表头与数据行分行，用 `contains: "nor"` 或正则 `\bnor\b`，不要写 `State[^\n]*nor` 这类跨行正则；可再加 `contains` 检查 AP 名称如 `AP1`）、`display station all`（`contains: "gok-student"` + 正则 `10\.23\.101\.\d+`）。注意 STA 的图形配置窗口关闭后连接会断开，验收前需让用户在 eNSP 里重新双击 STA 连接。

**真机命令差异提醒**（AC6605 V200R007C10SPC300 / S5700 V200R001C00）：S5700 用 `display vlan`（`display vlan brief` 会报错），AC 用 `display vlan brief`；AC 的 `display version` 不支持 `| include` 过滤；漫游组查询是 `display mobility-group name <名>`；控制台视图跨连接保留，MCP 的 save/push 已自动处理，手工在 CLI 窗口操作时记得先 `return`。

---

## 五、config_draft 示例

`params` 是对象；`kind` 与参数如下（`wlan-ac` 的参数较多，字段名见示例）。

```jsonc
// vlan
{"kind":"vlan","params":{"id":10,"desc":"办公","accessPorts":["GigabitEthernet0/0/1"]}}
// dhcp-interface
{"kind":"dhcp-interface","params":{"iface":"GigabitEthernet0/0/1","ip":"192.168.2.1","mask":"255.255.255.0","dns":"114.114.114.114","excluded":["192.168.2.10","192.168.2.20"],"staticIp":"192.168.2.100","staticMac":"5489-9899-5045","leaseHours":2}}
// dhcp-global
{"kind":"dhcp-global","params":{"pool":"LAN3","network":"192.168.3.0","mask":"255.255.255.0","gateway":"192.168.3.1","dns":"114.114.114.114","serverIface":"GigabitEthernet0/0/0","leaseHours":2}}
// dhcp-relay
{"kind":"dhcp-relay","params":{"iface":"GigabitEthernet0/0/2","serverIp":"192.168.1.2"}}
// ospf
{"kind":"ospf","params":{"processId":1,"routerId":"1.1.1.1","area":"0.0.0.0","networks":["192.168.1.0 0.0.0.255"]}}
// vrrp
{"kind":"vrrp","params":{"iface":"GigabitEthernet0/0/0","vrid":1,"vip":"192.168.1.254","priority":120,"preempt":true}}
// static-route
{"kind":"static-route","params":{"routes":[{"dest":"192.168.2.0","mask":"255.255.255.0","nextHop":"192.168.1.1"}]}}
// 任意 kind 都可加 "structured":true 返回 {"kind","text","needsConfirm","confirmLines"}；默认返回纯文本
// wlan-ac（每台 AC 各生成一份；aps 只填该 AC 管理的 AP。可选字段：authMode/countryCode/forwardMode/mode/encrypt/securityProfile/ssidProfile/regDomain/vapProfile/wlanId/radios/group/mobility）
{"kind":"wlan-ac","params":{
  "sourceIface":"vlanif 100",
  "regDomain":"gok1",
  "countryCode":"cn",
  "security":{"name":"gok","passPhrase":"Example@123"},
  "ssid":{"name":"gok","ssid":"gok-student"},
  "vap":{"name":"gok","serviceVlan":101},
  "apGroup":{"name":"gok"},
  "aps":[{"id":0,"mac":"00E0-FCF0-4490","name":"ap1"},{"id":1,"mac":"00E0-FCCD-4A10","name":"ap2"}],
  "mobility":{"name":"mobility","members":["10.23.100.1","10.23.100.2"]}
}}
```

---

## 六、没有 CLI 的设备（重要）

eNSP 里 **STA / PC / Laptop / Server / MCS 等终端没有 console 口、没有命令行**，MCP 无法配置它们：

- `topo_info` 会把它们标成 `guiOnly: true`、`configVia: "gui"`、带 `mac`（取自 settings 的 `-simsta_mac`/`-simpc_mac`）并给出 `hint`；`device_scan` 不会扫到它们（结果里的 `guiOnly` 来自拓扑同步，同样带 `mac`）。
- 这类设备只能在 eNSP 里 **双击设备打开图形界面** 操作。例如 WLAN 实验里的 STA：双击 `STA1`/`STA2` → 选择 SSID（如 `gok-student`）→ 输入密码连接；连上后在 AC 上 `display station all` 能看到它拿到的 `10.23.101.x` 地址。
- AP 的提示符默认是 `<Huawei>`，`device_scan` 不传 `topo` 时可能把多台 AP 记成同名。传 `topo` 参数即可按拓扑名校正（`AP1`/`AP2`），旧名保留为别名。

---

## 七、型号支持

型号表由 eNSP 自带数据生成（`dev/gen-models.mjs`）：

- **13 个型号有真实样本**（取自官方示例拓扑的槽位结构）：AR201、AR1220、AR2220、S3700、S5700、AC6005、AP6050、PC、Laptop、MCS、STA、Cloud、FRSW
- **24 个型号按官方接口描述推断**：AR2240/AR3260、AP 系列、AD9430、AC6605、USG5500、HUB 等
- **10 个型号用保守默认值**（NE40E/NE5000E/NE9000/CX/CE6800/CE12800/USG6000V 等插件类设备，官方描述里没有接口数量）

`topo_models` 会如实标出每个型号的来源；来源不是 `sample` 的，生成后请在 eNSP 里打开确认接口。特殊型号可在 `topo_create` 的 `spec.devices[].slots` 里显式给出槽位结构。

已知限制：重新保存 Cloud 设备会丢失它的接口映射（`interfaceMap`）；拓扑生成不写子卡（只写主板槽位）；STA/PC 等终端没有 CLI，只能在 eNSP 图形界面配置。

---

## 八、安全设计

- **不执行外部程序**：源码中没有 `os/exec`（`dev/check.mjs` 每次检查都会扫描）
- **不联网**：所有 telnet 拨号都硬编码 `127.0.0.1`
- **文件沙箱**：拓扑文件只能在 `--workdir` 内读写，拒绝 `..` 逃逸与符号链接/junction 逃逸；写文件默认不覆盖
- **凭据不落盘**：console 账号密码只在单次调用里使用，不写入日志与文件；下发的配置命令会记入留痕，但口令类参数（`pass-phrase`/`password`/`secret`/`cipher`/`community`）自动脱敏为 `******`（工具回显里仍可能出现原文，请自行注意）
- **留痕可控**：命令日志在 `data/trace/`，可 `--no-trace` 关闭，8 MB 自动轮转

---

## 九、代码结构（教科书式注释）

源码采用统一的教学式注释约定：**文件头说明职责与设计要点 → 分区注释（`// ---------- 分区名 ----------`）→ 函数/类型文档注释 → 关键步骤行内注释**。

```
cmd/ensp-mcp/       入口与工具层（设备/拓扑/验收三组，共 15 个工具）
internal/vrp/       telnet 客户端（IAC、GBK、分页、确认框、保存重试）+ 进程内模拟设备
internal/envcheck/  环境体检（只读系统查询）
internal/registry/  设备注册表（端口主键、别名、GUI-only 终端、SyncFromTopo）
internal/topo/      .topo 解析/生成 + 型号表（models_gen.go 自动生成，勿手改）
internal/export/    Mermaid / CSV 导出
internal/batch/     并发下发
internal/trace/     命令留痕（脱敏、按端口汇总）
internal/verify/    规则式验收
internal/tasks/     配置草案（含 WLAN）与实验模板
internal/safefile/  路径沙箱（词法 + 真实路径）
internal/mcp/       stdio JSON-RPC 服务器与工具注册表
dev/                一键检查脚本、型号表生成器
test/               冒烟测试、真机联调、实验用例、模拟设备
```

更细的开发约定与真机行为事实见 `docs/开发指南.md`。

---

## 十、开发与检查

环境（本机已就绪）：Go 1.27 在 `D:\Ai area\.tools\go`，依赖已缓存在 `D:\Ai area\.tools\gopath`，可完全离线构建。

```bash
node dev/check.mjs          # 一条命令：格式 → 静态检查 → 测试 → 构建 → 冒烟 → 体积 → 安全扫描
node dev/gen-models.mjs     # 需要时重新生成型号表（读取 eNSP 安装目录，只读）
```

硬约束（`dev/check.mjs` 自动扫描）：不执行外部程序；只连 `127.0.0.1`；写文件只走沙箱/留痕/注册表包；测试全绿；`gofmt -l` 为空；exe < 10 MB；不新增第三方依赖（现有仅 `golang.org/x/text` 用于 GBK 解码）。

---

## 十一、更新日志

- **0.4.1**
  - `device_save`：保存前自动逐级 `return` 回用户视图；兼容 `(y/n)[n]`；`System is busy` 退避重试 3 次；返回 `busy/retryCount/lastError/verified`。
  - `device_push_config` / `device_batch`：进系统视图前自动回用户视图（覆盖 WLAN 子视图）；`[y/n/c]` 三选一明确报错不代答。
  - 登录时自动清理残留的 `---- More ----` 分页；启动期 `#` 回显给出提示。
  - `config_draft` 新增 `structured:true`；`topo_info`/`device_scan(topo)` 的 `guiOnly` 补 MAC；修正 WLAN 验收示例正则与文档路径说明。
- **0.4.0**
  - 支持无 console 终端识别（`guiOnly`/`configVia`/`hint`）与 `device_scan(topo=...)` 名称校正。
  - 新增 `config_draft kind:"wlan-ac"`；新增 `answer_confirm` 确认框代答；`lab_verify` 的 `reachable` 语义修正并支持认证。
  - 修复 `topo_export both` 覆盖、批量留痕、重名查找、沙箱符号链接逃逸、`gofmt` 检查与冒烟隔离等问题。
- **0.3.0**：15 个工具、47 个型号、拓扑解析/生成、验收与留痕基础能力。

---

## 十二、许可

MIT。型号表数据取自 eNSP 安装目录的设备描述与官方示例拓扑（仅用于兼容 eNSP 文件格式）。

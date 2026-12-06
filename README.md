# EnspPV-mcp

轻量化的 eNSP MCP 服务器：单个 exe，解压即用，让 AI 客户端直接操作 eNSP 里的网络设备、生成与解析拓扑文件。

- 面向华为 eNSP 1.3.00（配 VirtualBox 5.2.x）
- 无 Python、无虚拟环境、无安装器；删除 exe 即卸载干净，适合公共电脑
- 不执行外部程序；网络只连本机 `127.0.0.1`；文件读写限定在沙箱内

## 一、能做什么（15 个工具）

| 分类 | 工具 | 说明 |
|---|---|---|
| 设备 | `device_scan` | 扫描 console 端口（2000–2210）发现已开机的设备 |
| 设备 | `device_exec` | 执行查询命令（自动翻页、清理回显；遇确认框即停） |
| 设备 | `device_push_config` | 下发配置（`#` 开头为注释；默认遇错停止；可选保存） |
| 设备 | `device_save` | 保存配置（自动应答 Y/N） |
| 设备 | `device_batch` | 多台设备并发下发，单台失败不影响其他 |
| 设备 | `env_report` | 环境体检：eNSP/VirtualBox 版本、镜像注册、Hyper-V 冲突、运行状态 |
| 设备 | `echo` | 通路调试 |
| 拓扑 | `topo_models` | 列出 47 个设备型号及接口构成与结构来源 |
| 拓扑 | `topo_info` | 解析 `.topo`：设备、console 端口、连线与接口名 |
| 拓扑 | `topo_create` | 按规格生成 `.topo`（自动分配端口/MAC/布局） |
| 拓扑 | `topo_export` | 导出 Mermaid 图 / CSV（设备表 + 连线表） |
| 验收 | `lab_verify` | 规则式验收：包含/不包含/正则/最少次数/ping 通 → PASS/FAIL |
| 验收 | `trace_report` | 命令留痕：最近下发记录 + 按设备汇总 |
| 任务 | `config_draft` | 生成 VLAN/DHCP/OSPF/VRRP/静态路由配置草案 |
| 任务 | `lab_template` | 内置校园网标准拓扑（13 台）一键保存 |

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
4. 在对话里让 AI 先 `env_report` → `device_scan` → 再干活。

常用启动参数：

| 参数 | 作用 |
|---|---|
| `--workdir <目录>` | 拓扑文件沙箱根目录（默认 exe 目录） |
| `--no-trace` | 关闭命令留痕（默认开启，写 `data/trace/commands.jsonl`，8 MB 轮转） |
| `--version` | 打印版本 |

## 三、典型流程

```
topo_create（按任务要求生成拓扑） → 在 eNSP 里打开并启动设备
→ device_scan → device_push_config / device_batch（每台下发）
→ lab_verify（按规则验收，拿到 PASS/FAIL）→ trace_report（留痕备查）
```

`config_draft` 可在下发前生成配置草案供审阅；`topo_export` 可把拓扑导出成 Mermaid 图放进报告。

## 四、型号支持

型号表由 eNSP 自带数据生成（`dev/gen-models.mjs`）：

- **13 个型号有真实样本**（取自官方示例拓扑的槽位结构）：AR201、AR1220、AR2220、S3700、S5700、AC6005、AP6050、PC、Laptop、MCS、STA、Cloud、FRSW
- **24 个型号按官方接口描述推断**：AR2240/AR3260、AP 系列、AD9430、AC6605、USG5500、HUB 等
- **10 个型号用保守默认值**（NE40E/NE5000E/NE9000/CX/CE6800/CE12800/USG6000V 等插件类设备，官方描述里没有接口数量）

`topo_models` 会如实标出每个型号的来源；来源不是 `sample` 的，生成后请在 eNSP 里打开确认接口。特殊型号可在 `topo_create` 的 `spec.devices[].slots` 里显式给出槽位结构。

已知限制：重新保存 Cloud 设备会丢失它的接口映射（`interfaceMap`）；拓扑生成不写子卡（只写主板槽位）。

## 五、安全设计

- **不执行外部程序**：源码中没有 `os/exec`（`dev/check.mjs` 每次检查都会扫描）
- **不联网**：所有 telnet 拨号都硬编码 `127.0.0.1`
- **文件沙箱**：拓扑文件只能在 `--workdir` 内读写，拒绝 `..` 逃逸；写文件默认不覆盖
- **凭据不落盘**：console 账号密码只在单次调用里使用，不写入日志与文件
- **留痕可控**：命令日志在 `data/trace/`，可 `--no-trace` 关闭，8 MB 自动轮转

## 六、开发

环境（本机已就绪）：Go 1.27 在 `D:\Ai area\.tools\go`，依赖已缓存在 `D:\Ai area\.tools\gopath`，可完全离线构建。

```bash
node dev/check.mjs          # 一条命令：格式 → 静态检查 → 测试 → 构建 → 冒烟 → 体积 → 安全扫描
node dev/gen-models.mjs     # 需要时重新生成型号表（读取 eNSP 安装目录，只读）
```

代码结构：

```
cmd/ensp-mcp/       入口与工具层（设备/拓扑/验收三组）
internal/vrp/       telnet 客户端（IAC、GBK、分页、确认框、保存）+ 模拟设备
internal/envcheck/  环境体检（只读系统查询）
internal/registry/  设备注册表
internal/topo/      .topo 解析/生成 + 型号表（models_gen.go 自动生成）
internal/export/    Mermaid / CSV 导出
internal/batch/     并发下发
internal/trace/     命令留痕
internal/verify/    规则式验收
internal/tasks/     配置草案与实验模板
internal/safefile/  路径沙箱
```

更细的开发约定与真机行为事实见 `docs/开发指南.md`。

## 七、许可

MIT。型号表数据取自 eNSP 安装目录的设备描述与官方示例拓扑（仅用于兼容 eNSP 文件格式）。

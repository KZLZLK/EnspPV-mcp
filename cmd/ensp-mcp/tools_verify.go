// 文件职责：注册 4 个"验收/任务类" MCP 工具。
//
// 工具清单：
//   - lab_verify    按规则逐条检查设备回显，输出 PASS/FAIL 与总结论（只读）；
//   - trace_report  读取命令留痕并给出按设备（端口）的汇总；
//   - config_draft  生成配置草案（纯文本，不下发；支持 structured:true 结构化输出）；
//   - lab_template  把内置校园网模板保存为 .topo 文件。
package main

import (
	"fmt"
	"strings"

	"github.com/YZKZK01/EnspPV-mcp/internal/mcp"
	"github.com/YZKZK01/EnspPV-mcp/internal/tasks"
	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
	"github.com/YZKZK01/EnspPV-mcp/internal/trace"
	"github.com/YZKZK01/EnspPV-mcp/internal/verify"
	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

// registerVerifyTools 注册验收类工具：lab_verify / trace_report / config_draft / lab_template。
func registerVerifyTools(r *mcp.Registry, env toolEnv) {
	// ---------- 工具 1：lab_verify（规则式验收） ----------
	r.Register(&mcp.Tool{
		Name:        "lab_verify",
		Description: "按规则判定实验是否做对：checks 每条 = 设备 + 命令 + 期望（contains / notContains / regex / notRegex / minCount / reachable）。逐条给 PASS/FAIL 与回显摘要，最后给总结论。reachable:true 要求能连上并执行成功；reachable:false 要求连不上（设备存在但连不上才算，目标不存在判 FAIL）；不给则不检查。只执行你给的查询命令；需要认证的设备用顶层 username/password。WLAN 验收示例：AP 上线查 AC 的 display ap all（表头与数据行是分开的两行，用 contains \"nor\" 或正则 \"\\\\bnor\\\\b\"，不要写 State[^\\\\n]*nor 这类跨行正则；可再加 contains 检查 AP 名称如 \"AP1\"）；STA 上线查 AC 的 display station all，期望 contains \"gok-student\" 和正则 \"10\\.23\\.101\\.\\d+\"（注意：STA 的图形配置窗口关闭后连接会断开，需让用户在 eNSP 里重新双击 STA 连接再验收）。注意：STA1/STA2 选择 SSID gok-student、密码 Example@123 连接只能在 eNSP 里双击 STA 用图形界面完成，MCP 不能代做；STA/PC 等终端没有 CLI，不能作为 checks 的 target。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"username": map[string]any{"type": "string", "description": "console 用户名（设备需要认证时）"},
				"password": map[string]any{"type": "string", "description": "console 密码（设备需要认证时）"},
				"checks": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"target":  map[string]any{"type": "string", "description": "设备名或 console 端口"},
							"command": map[string]any{"type": "string", "description": "执行的命令（reachable 时可空）"},
							"expect": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"contains":    map[string]any{"type": "string"},
									"notContains": map[string]any{"type": "string"},
									"regex":       map[string]any{"type": "string"},
									"notRegex":    map[string]any{"type": "string"},
									"minCount":    map[string]any{"type": "object", "properties": map[string]any{"pattern": map[string]any{"type": "string"}, "atLeast": map[string]any{"type": "integer"}}},
									"reachable":   map[string]any{"type": "boolean"},
								},
							},
						},
						"required": []string{"target"},
					},
				},
			},
			"required": []string{"checks"},
		},
		Annotations: &mcp.Annotations{ReadOnly: true},
		Handler: func(args map[string]any) (string, bool) {
			// 第 1 步：解析 checks 数组（每条 = target + command + expect）。
			raw, ok := args["checks"]
			if !ok {
				return "缺少 checks 参数", true
			}
			var checks []verify.Check
			if err := decodeInto(raw, &checks); err != nil {
				return "checks 解析失败：" + err.Error(), true
			}
			if len(checks) == 0 {
				return "checks 不能为空", true
			}
			// 第 2 步：顶层 username/password 用于需要 console 认证的设备。
			user, _ := argString(args, "username")
			pass, _ := argString(args, "password")
			// 第 3 步：提供给 verify.Run 的执行器：定位设备 → 连接 → 执行命令。
			// 目标不存在/是 GUI-only 终端时包装成 verify.ErrUnknownTarget，避免被 reachable:false 误判为"不可达 PASS"。
			exec := func(target, command string) (string, error) {
				port, _, err := resolvePort(env.reg, target)
				if err != nil {
					return "", fmt.Errorf("%w：%v", verify.ErrUnknownTarget, err)
				}
				sess, err := vrp.Connect(vrp.Options{Port: port, Username: user, Password: pass})
				if err != nil {
					return "", err
				}
				defer sess.Close()
				if strings.TrimSpace(command) == "" {
					return "", nil // 只检查可达性时不发命令
				}
				return sess.Exec(command)
			}
			// 第 4 步：顺序执行全部规则（控制台不适合并发抢同一端口），输出逐条结果与总结论。
			results := verify.Run(exec, checks)
			passed, total := verify.Summary(results)
			return mustJSON(map[string]any{
				"passed": passed, "total": total, "allPassed": passed == total,
				"results": results,
			})
		},
	})

	// ---------- 工具 2：trace_report（命令留痕报告） ----------
	r.Register(&mcp.Tool{
		Name:        "trace_report",
		Description: "命令留痕报告：返回最近下发过的命令记录，并按设备汇总（总条数、失败条数、最后时间）。留痕文件在 data/trace/commands.jsonl，默认开启（--no-trace 关闭）。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "description": "最多取最近多少条，默认 200"},
			},
		},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			// 留痕未开启（--no-trace 或数据目录不可写）时直接说明原因。
			if env.rec == nil {
				return "命令留痕未开启（启动时加了 --no-trace，或数据目录不可写）", true
			}
			// 读取最近 limit 条记录，再按端口汇总（同一端口的不同写法会合并）。
			limit := argInt(args, "limit", 200)
			entries, err := env.rec.Recent(limit)
			if err != nil {
				return "读取留痕失败：" + err.Error(), true
			}
			stats := trace.Summarize(entries)
			return mustJSON(map[string]any{
				"path": env.rec.Path(), "count": len(entries), "stats": stats, "entries": entries,
			})
		},
	})

	// ---------- 工具 3：config_draft（生成配置草案） ----------
	r.Register(&mcp.Tool{
		Name:        "config_draft",
		Description: "生成配置草案（纯文本，不下发）：kind 取 vlan / dhcp-interface / dhcp-global / dhcp-relay / ospf / vrrp / static-route / wlan-ac，params 是对应参数（示例见 README）。wlan-ac 生成单台 AC 的 WLAN 上线配置（capwap 源接口、域管理模板、安全/SSID/VAP 模板、AP 组、AP 认证、可选漫游组）：每台 AC 各生成一份，aps 只填该 AC 管理的 AP；含 [需确认] 的命令上方有 # [需确认] 注释，文本末尾也会固定提示“下发时必须 answer_confirm=true”。可选 structured:true 返回 JSON {kind,text,needsConfirm,confirmLines}（默认仍返回纯文本，兼容直接复制下发）。生成后可审阅，再交给 device_push_config。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":       map[string]any{"type": "string", "enum": []string{"vlan", "dhcp-interface", "dhcp-global", "dhcp-relay", "ospf", "vrrp", "static-route", "wlan-ac"}},
				"params":     map[string]any{"type": "object", "description": "对应参数对象（见 README 的示例）"},
				"structured": map[string]any{"type": "boolean", "description": "true 时返回 {kind,text,needsConfirm,confirmLines} JSON，默认 false 返回纯文本"},
			},
			"required": []string{"kind"},
		},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			// 按 kind 生成草案文本；参数不合法时返回中文错误。
			kind, _ := argString(args, "kind")
			params := args["params"]
			text, errMsg, bad := draftFor(kind, params)
			if bad {
				return errMsg, true
			}
			// structured:true 时返回结构化对象：confirmLines 是真正会弹 [Y/N] 的命令（取自 # [需确认] 注释之后）。
			// 默认仍返回纯文本，兼容 AI 直接复制去下发的旧用法。
			if argBool(args, "structured", false) {
				confirm := tasks.ConfirmLines(text)
				if confirm == nil {
					confirm = []string{} // 序列化成 [] 而不是 null
				}
				return mustJSON(map[string]any{
					"kind": kind, "text": text, "needsConfirm": len(confirm) > 0, "confirmLines": confirm,
				})
			}
			return text, false
		},
	})

	// ---------- 工具 4：lab_template（内置校园网模板） ----------
	r.Register(&mcp.Tool{
		Name:        "lab_template",
		Description: "把内置实验模板保存成 .topo 文件（工作目录内）：目前有 campus-standard（13 台：2 路由器 + 4 交换机 + 6 PC + 1 服务器）。生成后可在 eNSP 里直接打开。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":      map[string]any{"type": "string", "description": "模板名，默认 campus-standard"},
				"out":       map[string]any{"type": "string", "description": "输出路径（工作目录内），默认 campus-standard.topo"},
				"overwrite": map[string]any{"type": "boolean", "description": "允许覆盖，默认 false"},
			},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			// 目前只有 campus-standard 一个模板；后续可在此扩展更多内置拓扑。
			name, _ := argString(args, "name")
			if name == "" {
				name = "campus-standard"
			}
			if name != "campus-standard" {
				return fmt.Sprintf("未知模板 %q：目前只有 campus-standard", name), true
			}
			out, _ := argString(args, "out")
			if out == "" {
				out = "campus-standard.topo"
			}
			// 用 tasks.CampusStandard 的规格生成拓扑 → 编码 GBK 字节 → 沙箱写入。
			tp, err := topo.Generate(tasks.CampusStandard())
			if err != nil {
				return "生成模板失败：" + err.Error(), true
			}
			data, err := topo.Marshal(tp)
			if err != nil {
				return "写回失败：" + err.Error(), true
			}
			if err := env.sb.WriteFile(out, data, argBool(args, "overwrite", false)); err != nil {
				return err.Error(), true
			}
			devs, links := tp.Summary()
			return mustJSON(map[string]any{
				"path": out, "template": name, "deviceCount": len(devs), "linkCount": len(links),
				"note": "在 eNSP 里 文件 → 打开 这个 .topo，然后全选设备启动",
			})
		},
	})
}

// draftFor 按 kind 生成配置草案文本；返回 (文本, 错误信息, 是否错误)。
// 各 kind 的参数结构见 README 第五节；真正的配置文本生成逻辑在 internal/tasks 包里。
func draftFor(kind string, params any) (string, string, bool) {
	switch kind {
	case "vlan":
		// VLAN 与接入口：需要 id（1–4094），可选 desc / accessPorts。
		var p struct {
			ID          int      `json:"id"`
			Desc        string   `json:"desc"`
			AccessPorts []string `json:"accessPorts"`
		}
		if err := decodeInto(params, &p); err != nil || p.ID <= 0 || p.ID > 4094 {
			return "", "vlan 需要 params.id（1-4094），可选 desc / accessPorts", true
		}
		return tasks.VLAN(p.ID, p.Desc, p.AccessPorts), "", false
	case "dhcp-interface":
		// 接口地址池方式的 DHCP。
		var p tasks.DHCPInterfaceParams
		if err := decodeInto(params, &p); err != nil || p.Iface == "" || p.IP == "" {
			return "", "dhcp-interface 需要 params.iface / ip / mask", true
		}
		return tasks.DHCPInterface(p), "", false
	case "dhcp-global":
		// 全局地址池方式的 DHCP。
		var p tasks.DHCPGlobalParams
		if err := decodeInto(params, &p); err != nil || p.Pool == "" || p.Network == "" {
			return "", "dhcp-global 需要 params.pool / network / mask", true
		}
		return tasks.DHCPGlobal(p), "", false
	case "dhcp-relay":
		// DHCP 中继。
		var p struct {
			Iface    string `json:"iface"`
			ServerIP string `json:"serverIp"`
		}
		if err := decodeInto(params, &p); err != nil || p.Iface == "" || p.ServerIP == "" {
			return "", "dhcp-relay 需要 params.iface / serverIp", true
		}
		return tasks.DHCPRelay(p.Iface, p.ServerIP), "", false
	case "ospf":
		// OSPF 进程与区域网络。
		var p tasks.OSPFParams
		if err := decodeInto(params, &p); err != nil || p.ProcessID <= 0 {
			return "", "ospf 需要 params.processId / area / networks", true
		}
		return tasks.OSPF(p), "", false
	case "vrrp":
		// VRRP 备份组：vrid 必须在 1–255。
		var p tasks.VRRPParams
		if err := decodeInto(params, &p); err != nil || p.Iface == "" || p.VIP == "" {
			return "", "vrrp 需要 params.iface / vrid / vip", true
		}
		if p.VRID < 1 || p.VRID > 255 {
			return "", fmt.Sprintf("vrrp 的 params.vrid 需在 1-255（当前 %d）", p.VRID), true
		}
		return tasks.VRRP(p), "", false
	case "static-route":
		// 静态路由列表。
		var p struct {
			Routes []tasks.Route `json:"routes"`
		}
		if err := decodeInto(params, &p); err != nil || len(p.Routes) == 0 {
			return "", "static-route 需要 params.routes（[{dest, mask, nextHop}]）", true
		}
		return tasks.StaticRoutes(p.Routes), "", false
	case "wlan-ac":
		// 单台 AC 的 WLAN 配置（参数校验与生成都在 tasks.WLAN 里完成）。
		var p tasks.WLANParams
		if err := decodeInto(params, &p); err != nil {
			return "", "wlan-ac 参数解析失败：" + err.Error(), true
		}
		out, err := tasks.WLAN(p)
		if err != nil {
			return "", "wlan-ac 参数不合法：" + err.Error(), true
		}
		return out, "", false
	default:
		return "", fmt.Sprintf("未知 kind %q：支持 vlan / dhcp-interface / dhcp-global / dhcp-relay / ospf / vrrp / static-route / wlan-ac", kind), true
	}
}

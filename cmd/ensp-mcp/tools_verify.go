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
	r.Register(&mcp.Tool{
		Name:        "lab_verify",
		Description: "按规则判定实验是否做对：checks 每条 = 设备 + 命令 + 期望（contains / notContains / regex / notRegex / minCount / reachable）。逐条给 PASS/FAIL 与回显摘要，最后给总结论。只读：只执行你给的查询命令。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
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
			exec := func(target, command string) (string, error) {
				port, _, err := resolvePort(env.reg, target)
				if err != nil {
					return "", err
				}
				sess, err := vrp.Connect(vrp.Options{Port: port})
				if err != nil {
					return "", err
				}
				defer sess.Close()
				if strings.TrimSpace(command) == "" {
					return "", nil
				}
				return sess.Exec(command)
			}
			results := verify.Run(exec, checks)
			passed, total := verify.Summary(results)
			return mustJSON(map[string]any{
				"passed": passed, "total": total, "allPassed": passed == total,
				"results": results,
			})
		},
	})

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
			if env.rec == nil {
				return "命令留痕未开启（启动时加了 --no-trace，或数据目录不可写）", true
			}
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

	r.Register(&mcp.Tool{
		Name:        "config_draft",
		Description: "生成配置草案（纯文本，不下发）：kind 取 vlan / dhcp-interface / dhcp-global / dhcp-relay / ospf / vrrp / static-route，params 是对应参数。生成后可审阅，再交给 device_push_config。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":   map[string]any{"type": "string", "enum": []string{"vlan", "dhcp-interface", "dhcp-global", "dhcp-relay", "ospf", "vrrp", "static-route"}},
				"params": map[string]any{"type": "object", "description": "对应参数对象（见 README 的示例）"},
			},
			"required": []string{"kind"},
		},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			kind, _ := argString(args, "kind")
			params := args["params"]
			switch kind {
			case "vlan":
				var p struct {
					ID          int      `json:"id"`
					Desc        string   `json:"desc"`
					AccessPorts []string `json:"accessPorts"`
				}
				if err := decodeInto(params, &p); err != nil || p.ID <= 0 {
					return "vlan 需要 params.id（1-4094），可选 desc / accessPorts", true
				}
				return tasks.VLAN(p.ID, p.Desc, p.AccessPorts), false
			case "dhcp-interface":
				var p tasks.DHCPInterfaceParams
				if err := decodeInto(params, &p); err != nil || p.Iface == "" || p.IP == "" {
					return "dhcp-interface 需要 params.iface / ip / mask", true
				}
				return tasks.DHCPInterface(p), false
			case "dhcp-global":
				var p tasks.DHCPGlobalParams
				if err := decodeInto(params, &p); err != nil || p.Pool == "" || p.Network == "" {
					return "dhcp-global 需要 params.pool / network / mask", true
				}
				return tasks.DHCPGlobal(p), false
			case "dhcp-relay":
				var p struct {
					Iface    string `json:"iface"`
					ServerIP string `json:"serverIp"`
				}
				if err := decodeInto(params, &p); err != nil || p.Iface == "" || p.ServerIP == "" {
					return "dhcp-relay 需要 params.iface / serverIp", true
				}
				return tasks.DHCPRelay(p.Iface, p.ServerIP), false
			case "ospf":
				var p tasks.OSPFParams
				if err := decodeInto(params, &p); err != nil || p.ProcessID <= 0 {
					return "ospf 需要 params.processId / area / networks", true
				}
				return tasks.OSPF(p), false
			case "vrrp":
				var p tasks.VRRPParams
				if err := decodeInto(params, &p); err != nil || p.Iface == "" || p.VIP == "" {
					return "vrrp 需要 params.iface / vrid / vip", true
				}
				return tasks.VRRP(p), false
			case "static-route":
				var p struct {
					Routes []tasks.Route `json:"routes"`
				}
				if err := decodeInto(params, &p); err != nil || len(p.Routes) == 0 {
					return "static-route 需要 params.routes（[{dest, mask, nextHop}]）", true
				}
				return tasks.StaticRoutes(p.Routes), false
			default:
				return fmt.Sprintf("未知 kind %q：支持 vlan / dhcp-interface / dhcp-global / dhcp-relay / ospf / vrrp / static-route", kind), true
			}
		},
	})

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

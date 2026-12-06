package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/YZKZK01/EnspPV-mcp/internal/batch"
	"github.com/YZKZK01/EnspPV-mcp/internal/envcheck"
	"github.com/YZKZK01/EnspPV-mcp/internal/mcp"
	"github.com/YZKZK01/EnspPV-mcp/internal/registry"
	"github.com/YZKZK01/EnspPV-mcp/internal/trace"
	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

// registerDeviceTools 注册设备类工具：echo / env_report / device_scan / device_exec /
// device_push_config / device_save / device_batch。
func registerDeviceTools(r *mcp.Registry, env toolEnv) {
	reg := env.reg

	r.Register(&mcp.Tool{
		Name:        "echo",
		Description: "回显输入文本。调试用：验证 MCP 客户端到本服务器的通路是否正常。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string", "description": "要回显的文本"},
			},
			"required": []string{"text"},
		},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			t, _ := argString(args, "text")
			if t == "" {
				return "缺少 text 参数", true
			}
			return t, false
		},
	})

	r.Register(&mcp.Tool{
		Name:        "env_report",
		Description: "本机 eNSP 环境体检（只读）：eNSP 与 VirtualBox 的安装/版本、路由器镜像是否注册、是否有 Hyper-V 冲突、eNSP 是否在运行、console 端口 2000-2210 监听情况。checks 逐项给出结论，fix 写明用户该怎么做；note 是最该先处理的一条。扫不到设备或设备开不了机时先调用它。",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			return mustJSON(envcheck.Check())
		},
	})

	r.Register(&mcp.Tool{
		Name:        "device_scan",
		Description: "扫描本地 console 端口（默认 2000-2210）发现运行中的 eNSP 设备，自动写入设备注册表。需要 eNSP 已启动且设备已开机（图标变绿）。发现结果按端口注册：提示符可解析时用设备名，需认证时标记 auth-端口；全新开机的路由器会停在「是否停止 Auto-Config」的首次登录提问上：扫描时替它应答 y 并标记 firstBoot（不答这一句，任何客户端都进不了命令行）；未经扫描直接连接时由连接代答，并在结果 notes 里说明。扫不到设备时返回 hint，说明卡在哪一步、下一步做什么。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from": map[string]any{"type": "integer", "description": "起始端口，默认 2000"},
				"to":   map[string]any{"type": "integer", "description": "结束端口，默认 2210"},
			},
		},
		Annotations: &mcp.Annotations{Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			from := argInt(args, "from", 2000)
			to := argInt(args, "to", 2210)
			if from < 1 || to > 65535 || to < from {
				return "端口区间参数不合法（需 1-65535 且 from <= to）", true
			}
			ports := envcheck.ProbePorts(from, to, 150*time.Millisecond)
			found := []map[string]any{}
			var regErr string
			for _, p := range ports {
				info := vrp.Sniff(p)
				name := info.Name
				if name == "" {
					if info.NeedsAuth {
						name = fmt.Sprintf("auth-%d", p)
					} else {
						name = fmt.Sprintf("port-%d", p)
					}
				}
				if err := reg.Upsert(registry.Device{Name: name, Port: p, Source: "scan"}); err != nil {
					regErr = err.Error()
				}
				found = append(found, map[string]any{
					"port": p, "name": name, "needsAuth": info.NeedsAuth, "firstBoot": info.FirstBoot, "banner": info.Banner,
				})
			}
			note := fmt.Sprintf("发现 %d 台设备（端口 %d-%d）", len(ports), from, to)
			if len(ports) == 0 {
				note = "没有发现 console 端口；原因和下一步见 hint"
			}
			if regErr != "" {
				note += "；注意：注册表写入失败——" + regErr
			}
			out := map[string]any{
				"found": found, "count": len(ports), "note": note,
			}
			if len(ports) == 0 {
				// 顺带做一次环境诊断，把"为什么扫不到"告诉调用方
				out["hint"] = envcheck.Hint()
			}
			return mustJSON(out)
		},
	})

	r.Register(&mcp.Tool{
		Name:        "device_exec",
		Description: "在指定 eNSP 设备上执行命令并返回回显（display/diagnose 等查询命令）。命令若触发 [Y/N] 确认框会立即中止且不代为应答；交互式命令请用 device_save。长输出会自动翻页，回显里的分页痕迹已清理。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target":   map[string]any{"type": "string", "description": "设备名（来自 device_scan 结果）或 console 端口号"},
				"command":  map[string]any{"type": "string", "description": "单条命令"},
				"commands": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "多条命令，逐条执行"},
				"username": map[string]any{"type": "string", "description": "console 用户名（需要认证时）"},
				"password": map[string]any{"type": "string", "description": "console 密码（需要认证时）"},
			},
			"required": []string{"target"},
		},
		Annotations: &mcp.Annotations{},
		Handler: func(args map[string]any) (string, bool) {
			return runSession(env, args, func(sess *vrp.Session) (any, string, bool) {
				cmds := argStringArray(args, "commands", "command")
				if len(cmds) == 0 {
					return nil, "缺少 command 或 commands 参数", true
				}
				type row struct {
					Command string `json:"command"`
					Output  string `json:"output"`
					IsError bool   `json:"isError,omitempty"` // VRP 报错行（命令未生效）
					Err     string `json:"err,omitempty"`     // 通信层错误（超时/断连/等待交互输入）
				}
				rows := []row{}
				aborted := false
				for _, c := range cmds {
					out, e := sess.Exec(c)
					rw := row{Command: c, Output: out, IsError: vrp.IsErrorOutput(out)}
					if e != nil {
						// 会话状态已不可靠，后续命令不再执行
						rw.Err = e.Error()
						rows = append(rows, rw)
						aborted = true
						break
					}
					rows = append(rows, rw)
				}
				out := map[string]any{"results": rows}
				if aborted {
					out["aborted"] = true
					out["note"] = "后续命令未执行；若设备停在确认框上，请到 eNSP 的 CLI 窗口手动处理"
				}
				return out, "", aborted
			})
		},
	})

	r.Register(&mcp.Tool{
		Name:        "device_push_config",
		Description: "向设备批量下发配置（自动进入系统视图，# 开头的行跳过）。默认遇错停止（stop_on_error）；已生效的配置不会自动回滚；save=true 时下发完成后保存（自动应答 Y/N 确认框）。下发的命令会记入命令留痕。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target":        map[string]any{"type": "string", "description": "设备名（来自 device_scan 结果）或 console 端口号"},
				"config":        map[string]any{"type": "string", "description": "多行配置文本"},
				"lines":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "配置行数组（与 config 二选一）"},
				"stop_on_error": map[string]any{"type": "boolean", "description": "遇错停止，默认 true"},
				"save":          map[string]any{"type": "boolean", "description": "下发完成后保存配置，默认 false"},
				"username":      map[string]any{"type": "string", "description": "console 用户名（需要认证时）"},
				"password":      map[string]any{"type": "string", "description": "console 密码（需要认证时）"},
			},
			"required": []string{"target"},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			target, _ := argString(args, "target")
			port, _, _ := resolvePort(reg, target)
			return runSession(env, args, func(sess *vrp.Session) (any, string, bool) {
				lines := argStringArray(args, "config", "lines")
				if len(lines) == 0 {
					return nil, "缺少 config 或 lines 参数", true
				}
				stop := argBool(args, "stop_on_error", true)
				doSave := argBool(args, "save", false)
				results, stopped := sess.PushConfig(lines, stop)
				logTrace(env, target, port, results)
				out := map[string]any{
					"results": results, "stoppedEarly": stopped,
					"note": "已生效的配置不会自动回滚；确认无误后请调用 device_save 或传 save=true",
				}
				if doSave {
					sv, e := sess.Save()
					out["save"] = saveResult(sv, e)
					if e != nil || !vrp.IsSaveSuccess(sv) {
						return out, "", true
					}
				}
				return out, "", false
			})
		},
	})

	r.Register(&mcp.Tool{
		Name:        "device_save",
		Description: "保存设备当前配置（save → flash:/vrpcfg.zip），自动应答 Y/N 确认框并接受默认文件名。结果里的 saved 以回显中的成功标记（successfully/成功）为准。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target":   map[string]any{"type": "string", "description": "设备名（来自 device_scan 结果）或 console 端口号"},
				"username": map[string]any{"type": "string", "description": "console 用户名（需要认证时）"},
				"password": map[string]any{"type": "string", "description": "console 密码（需要认证时）"},
			},
			"required": []string{"target"},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			return runSession(env, args, func(sess *vrp.Session) (any, string, bool) {
				out, e := sess.Save()
				sv := saveResult(out, e)
				return sv, "", e != nil || sv["saved"] != true
			})
		},
	})

	r.Register(&mcp.Tool{
		Name:        "device_batch",
		Description: "向多台设备并发下发配置：configs 给每台一份（键是设备名或端口），或 devices + commands 给同一组命令（devices 省略=注册表里全部设备）。单台失败不影响其他设备；save 默认 true。返回每台的生效条数、失败命令与耗时，并写入命令留痕。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"configs":     map[string]any{"type": "object", "description": "设备名/端口 → 多行配置文本", "additionalProperties": map[string]any{"type": "string"}},
				"devices":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "设备名或端口列表（与 configs 二选一）"},
				"commands":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "对所有目标执行同一组命令"},
				"concurrency": map[string]any{"type": "integer", "description": "并发数，默认 4，上限 16"},
				"save":        map[string]any{"type": "boolean", "description": "下发后保存，默认 true"},
			},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			configs := argStringMap(args, "configs")
			devices := argStringArray(args, "devices")
			commands := argStringArray(args, "commands")
			save := argBool(args, "save", true)
			conc := argInt(args, "concurrency", 4)

			var jobs []batch.Job
			seen := map[int]bool{}
			addJob := func(target, name string, lines []string) (string, bool) {
				port, canonical, err := resolvePort(reg, target)
				if err != nil {
					return err.Error(), true
				}
				if seen[port] {
					return fmt.Sprintf("同一端口 %d 被重复指定（%s）", port, target), true
				}
				seen[port] = true
				if name == "" {
					name = canonical
				}
				jobs = append(jobs, batch.Job{Name: name, Port: port, Config: lines, Save: save})
				return "", false
			}
			switch {
			case len(configs) > 0:
				for target, text := range configs {
					if msg, bad := addJob(target, target, strings.Split(text, "\n")); bad {
						return msg, true
					}
				}
			case len(devices) > 0 && len(commands) > 0:
				for _, d := range devices {
					if msg, bad := addJob(d, d, commands); bad {
						return msg, true
					}
				}
			case len(devices) == 0 && len(commands) > 0:
				all := reg.List()
				if len(all) == 0 {
					return "注册表里还没有设备：请先 device_scan，或在 devices 里直接给端口号", true
				}
				for _, d := range all {
					if msg, bad := addJob(itoa(d.Port), d.Name, commands); bad {
						return msg, true
					}
				}
			default:
				return "请给 configs（每台一份），或 devices + commands（同一组命令）", true
			}

			results := batch.Run(jobs, conc)
			ok := 0
			for _, res := range results {
				if res.OK {
					ok++
				}
			}
			// 留痕：批量下发的每条命令也记录
			for _, res := range results {
				if env.rec == nil {
					break
				}
				for _, j := range jobs {
					if j.Port != res.Port {
						continue
					}
					for _, line := range j.Config {
						line = strings.TrimSpace(line)
						if line == "" || strings.HasPrefix(line, "#") {
							continue
						}
						isErr := res.Stopped && line == res.FailedCommand
						_ = env.rec.Log(trace.Entry{Device: res.Name, Port: res.Port, Command: line, IsError: isErr})
					}
				}
			}
			notes := []string{}
			for _, res := range results {
				for _, n := range res.Notes {
					notes = append(notes, res.Name+"："+n)
				}
			}
			out := map[string]any{
				"ok": ok, "failed": len(results) - ok, "concurrency": conc, "results": results,
				"note": "单台失败不影响其他设备；已生效但未保存的配置不会回滚",
			}
			if len(notes) > 0 {
				out["notes"] = notes
			}
			return mustJSON(out)
		},
	})
}

// logTrace 把一次下发的每条命令写入留痕（未开启时什么也不做）。
func logTrace(env toolEnv, target string, port int, results []vrp.LineResult) {
	if env.rec == nil {
		return
	}
	for _, lr := range results {
		_ = env.rec.Log(trace.Entry{Device: target, Port: port, Command: lr.Command, IsError: lr.IsError, Err: lr.Err})
	}
}

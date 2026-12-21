// 文件职责：注册 7 个"设备类" MCP 工具。
//
// 工具清单：
//   - echo               通路调试，原样回显输入文本；
//   - env_report         本机 eNSP 环境体检（只读）；
//   - device_scan        扫描 console 端口发现设备，写入注册表（可选 topo 校正名称）；
//   - device_exec        执行查询命令（遇确认框即停）；
//   - device_push_config 下发配置（可自动应答确认框、可保存）；
//   - device_save        保存配置（自动回用户视图、busy 重试、dir flash: 校验）；
//   - device_batch       多台设备并发下发。
//
// 阅读提示：每个工具都是 mcp.Tool{Name, Description, InputSchema, Annotations, Handler}；
// Handler 接收 JSON 解码后的参数 map，返回 (文本结果, 是否错误)。需要连接设备时统一走 runSession。
package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/YZKZK01/EnspPV-mcp/internal/batch"
	"github.com/YZKZK01/EnspPV-mcp/internal/envcheck"
	"github.com/YZKZK01/EnspPV-mcp/internal/mcp"
	"github.com/YZKZK01/EnspPV-mcp/internal/registry"
	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
	"github.com/YZKZK01/EnspPV-mcp/internal/trace"
	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

// registerDeviceTools 注册设备类工具：echo / env_report / device_scan / device_exec /
// device_push_config / device_save / device_batch。
// 所有工具共享同一个 toolEnv（注册表、沙箱、留痕）；其中 reg 会被 device_scan 更新。
func registerDeviceTools(r *mcp.Registry, env toolEnv) {
	reg := env.reg // 常用别名，下面闭包里直接引用

	// ---------- 工具 1：echo（通路调试） ----------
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
			// 不做任何加工：原样返回 text，用于确认 stdio JSON-RPC 链路正常。
			t, _ := argString(args, "text")
			if t == "" {
				return "缺少 text 参数", true
			}
			return t, false
		},
	})

	// ---------- 工具 2：env_report（本机 eNSP 环境体检） ----------
	r.Register(&mcp.Tool{
		Name:        "env_report",
		Description: "本机 eNSP 环境体检（只读）：eNSP 与 VirtualBox 的安装/版本、路由器镜像是否注册、是否有 Hyper-V 冲突、eNSP 是否在运行、console 端口 2000-2210 监听情况。checks 逐项给出结论，fix 写明用户该怎么做；note 是最该先处理的一条。扫不到设备或设备开不了机时先调用它。",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			// 体检逻辑全部在 internal/envcheck 包内，这里只负责调用并序列化。
			return mustJSON(envcheck.Check())
		},
	})

	// ---------- 工具 3：device_scan（扫描 console 端口发现设备） ----------
	r.Register(&mcp.Tool{
		Name:        "device_scan",
		Description: "扫描本地 console 端口（默认 2000-2210）发现运行中的 eNSP 设备，自动写入设备注册表。只扫得到带 console 口的设备：STA/PC/Laptop/Server 等终端没有 console，不会出现在扫描结果里，只能在 eNSP 图形界面配置（先用 topo_info 看拓扑里有哪些设备、哪些是 guiOnly）。可选 topo 参数：传工作目录内的 .topo 路径，按拓扑里的设备名/型号校正注册表（例如把 AP 的默认提示符 Huawei 改成 AP1/AP2，旧名保留为别名），并把无 console 的终端记入 guiOnly。需要 eNSP 已启动且设备已开机（图标变绿）。发现结果按端口注册：提示符可解析时用设备名，需认证时标记 auth-端口；全新开机的路由器会停在「是否停止 Auto-Config」的首次登录提问上：扫描时替它应答 y 并标记 firstBoot（不答这一句，任何客户端都进不了命令行）；未经扫描直接连接时由连接代答，并在结果 notes 里说明。扫不到设备时返回 hint，说明卡在哪一步、下一步做什么。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from": map[string]any{"type": "integer", "description": "起始端口，默认 2000"},
				"to":   map[string]any{"type": "integer", "description": "结束端口，默认 2210"},
				"topo": map[string]any{"type": "string", "description": "可选：工作目录内的 .topo 路径；按拓扑校正设备名/型号并记录 guiOnly 终端"},
			},
		},
		Annotations: &mcp.Annotations{Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			// 第 1 步：读取并校验端口区间。
			from := argInt(args, "from", 2000)
			to := argInt(args, "to", 2210)
			if from < 1 || to > 65535 || to < from {
				return "端口区间参数不合法（需 1-65535 且 from <= to）", true
			}

			// ---------- 第 2 步：可选的拓扑校正（topo 参数） ----------
			// 传了 topo 就先解析拓扑，把带 console 口的设备名/型号和 GUI-only 终端同步进注册表；
			// 这样随后扫描到的 "Huawei" 之类默认提示符就不会覆盖拓扑里的真实设备名（如 AP1/AP2）。
			var syncInfo map[string]any
			if topoPath, _ := argString(args, "topo"); topoPath != "" {
				data, err := env.sb.ReadFile(topoPath) // 走工作目录沙箱读取 .topo
				if err != nil {
					return "读取拓扑失败：" + err.Error(), true
				}
				tp, err := topo.Parse(data)
				if err != nil {
					return "解析拓扑失败：" + err.Error(), true
				}
				devs, _ := tp.Summary()
				tds := make([]registry.Device, 0, len(devs))
				for _, d := range devs {
					// ComPort>0 的设备按端口登记；ComPort==0 的终端（STA/PC 等）以 GUIOnly 条目保存。
					tds = append(tds, registry.Device{Name: d.Name, Port: d.ComPort, Model: d.Model, MAC: d.MAC})
				}
				added, renamed, err := reg.SyncFromTopo(tds)
				if err != nil {
					return "同步注册表失败：" + err.Error(), true
				}
				syncInfo = map[string]any{"path": topoPath, "added": added, "renamed": renamed}
			}

			// ---------- 第 3 步：探测端口并逐个嗅探提示符 ----------
			ports := envcheck.ProbePorts(from, to, 150*time.Millisecond)
			found := []map[string]any{}
			var regErr string
			for _, p := range ports {
				info := vrp.Sniff(p) // 只连不登录，读取约 1.2 秒回显解析提示符/认证/Auto-Config
				existing, hasExisting := reg.ByPort(p)
				name := info.Name
				if name == "" {
					// 提示符解析不出来时用占位名：auth-端口 或 port-端口。
					if info.NeedsAuth {
						name = fmt.Sprintf("auth-%d", p)
					} else {
						name = fmt.Sprintf("port-%d", p)
					}
				}
				model := ""
				source := "scan"
				var aliases []string
				if hasExisting {
					// 该端口之前登记过：按优先级决定保留哪个名字，并把另一个名字记作别名。
					model = existing.Model
					aliases = append(aliases, existing.Aliases...)
					switch {
					case existing.Source == "topo":
						// 拓扑名优先；提示符名记为别名
						aliases = addAlias(aliases, name, existing.Name)
						name = existing.Name
						source = "topo"
					case isGenericPrompt(name) && !isGenericPrompt(existing.Name):
						// 默认提示符（如 AP 的 Huawei）不覆盖已有的真实设备名
						aliases = addAlias(aliases, name, existing.Name)
						name = existing.Name
					default:
						// 其它情况以本次嗅探到的提示符名为准，旧名进别名。
						aliases = addAlias(aliases, existing.Name, name)
					}
				}
				// 与其他端口重名时用 name@port 消歧义（例如未传 topo 时的两台 AP 都叫 Huawei）。
				if !strings.Contains(name, "@") {
					for _, od := range reg.List() {
						if od.Port != p && od.Name == name {
							name = fmt.Sprintf("%s@%d", name, p)
							break
						}
					}
				}
				// 写回注册表（按端口为主键覆盖），并收集本次扫描结果。
				if err := reg.Upsert(registry.Device{Name: name, Port: p, Model: model, Source: source, Aliases: aliases}); err != nil {
					regErr = err.Error()
				}
				found = append(found, map[string]any{
					"port": p, "name": name, "model": model, "needsAuth": info.NeedsAuth, "firstBoot": info.FirstBoot, "banner": info.Banner,
				})
			}

			// ---------- 第 4 步：汇总 guiOnly 终端（无 console 口，扫描不到，只能图形界面配置） ----------
			gui := []map[string]any{}
			for _, d := range reg.ListGUIOnly() {
				item := map[string]any{"name": d.Name, "model": d.Model, "hint": guiHint(d.Model)}
				if d.MAC != "" {
					item["mac"] = d.MAC // MAC 来自拓扑 settings（-simsta_mac/-simpc_mac），方便用户在 eNSP 里核对
				}
				gui = append(gui, item)
			}
			// 第 5 步：拼装 note 与输出对象。
			note := fmt.Sprintf("发现 %d 台设备（端口 %d-%d）", len(ports), from, to)
			if len(ports) == 0 {
				note = "没有发现 console 端口；原因和下一步见 hint"
			}
			if regErr != "" {
				note += "；注意：注册表写入失败——" + regErr
			}
			if len(gui) > 0 {
				note += fmt.Sprintf("；另有 %d 台无 console 口的终端（只能在 eNSP 图形界面配置，不在扫描结果里）", len(gui))
			}
			out := map[string]any{
				"found": found, "count": len(ports), "note": note,
			}
			if len(gui) > 0 {
				out["guiOnly"] = gui
			}
			if syncInfo != nil {
				out["topoSync"] = syncInfo
			}
			if len(ports) == 0 {
				// 顺带做一次环境诊断，把"为什么扫不到"告诉调用方
				out["hint"] = envcheck.Hint()
			}
			return mustJSON(out)
		},
	})

	// ---------- 工具 4：device_exec（执行查询命令） ----------
	r.Register(&mcp.Tool{
		Name:        "device_exec",
		Description: "在指定 eNSP 设备上执行命令并返回回显（display/diagnose 等查询命令）。命令若触发 [Y/N] 确认框会立即中止且不代为应答；交互式命令请用 device_save。长输出会自动翻页，回显里的分页痕迹已清理。注意：STA/PC/Laptop/Server 等终端没有 console 口、没有 CLI，不能用本工具配置（会提示去 eNSP 图形界面操作）。",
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
				// command 是单条字符串，commands 是数组；两个键都接受。
				cmds := argStringArray(args, "commands", "command")
				if len(cmds) == 0 {
					return nil, "缺少 command 或 commands 参数", true
				}
				// 每条命令的结果结构：Output 是回显，IsError 是 VRP 报错行，Err 是通信层错误。
				type row struct {
					Command string `json:"command"`
					Output  string `json:"output"`
					IsError bool   `json:"isError,omitempty"` // VRP 报错行（命令未生效）
					Err     string `json:"err,omitempty"`     // 通信层错误（超时/断连/等待交互输入）
				}
				rows := []row{}
				aborted := false
				// 逐条执行：任何一条出现通信层错误（超时/断连/停在确认框）就立即停止后续命令，
				// 因为此时会话状态已不可靠，继续发命令可能拿到错位的回显。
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

	// ---------- 工具 5：device_push_config（下发配置） ----------
	r.Register(&mcp.Tool{
		Name:        "device_push_config",
		Description: "向设备批量下发配置（自动进入系统视图，# 开头的行跳过）。下发前自动逐级 return 回用户视图（即使上次停在系统视图或 WLAN 子视图）；默认遇错停止（stop_on_error）；已生效的配置不会自动回滚；中途停止时不会保存。save=true 时下发完成后保存（自动应答 Y/N 确认框，含 (y/n)[n]；遇 System is busy 退避重试）。遇到 [Y/N] 确认框默认中止并报告；传 answer_confirm=true 可自动答 y 继续（只对 [y/n] 这类二选一确认框生效；[y/n/c] 三选一会明确报“无法自动代答，请人工处理”；每条命令最多应答 3 次）。下发的命令会记入命令留痕（口令类参数自动脱敏）。注意：STA/PC 等终端没有 CLI，不能用本工具配置。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target":         map[string]any{"type": "string", "description": "设备名（来自 device_scan 结果）、name@port 或 console 端口号"},
				"config":         map[string]any{"type": "string", "description": "多行配置文本"},
				"lines":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "配置行数组（与 config 二选一）"},
				"stop_on_error":  map[string]any{"type": "boolean", "description": "遇错停止，默认 true"},
				"answer_confirm": map[string]any{"type": "boolean", "description": "遇到 [y/n] 确认框自动答 y 继续，默认 false（中止并报告）"},
				"save":           map[string]any{"type": "boolean", "description": "下发完成后保存配置，默认 false（中途停止时不保存）"},
				"username":       map[string]any{"type": "string", "description": "console 用户名（需要认证时）"},
				"password":       map[string]any{"type": "string", "description": "console 密码（需要认证时）"},
			},
			"required": []string{"target"},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			// 先解析一次目标，拿到规范设备名与端口，用于留痕（runSession 内部还会再解析一次）。
			target, _ := argString(args, "target")
			port, canonical, _ := resolvePort(reg, target)
			if canonical == "" {
				canonical = target
			}
			return runSession(env, args, func(sess *vrp.Session) (any, string, bool) {
				// ---------- 读取配置与选项 ----------
				lines := argStringArray(args, "config", "lines")
				if len(lines) == 0 {
					return nil, "缺少 config 或 lines 参数", true
				}
				stop := argBool(args, "stop_on_error", true)            // 遇 VRP 报错行是否停止
				doSave := argBool(args, "save", false)                  // 下发完成后是否保存
				answerConfirm := argBool(args, "answer_confirm", false) // 遇到 [y/n] 是否自动答 y

				// ---------- 下发配置（PushConfigOpts 内部会先回用户视图再 system-view） ----------
				results, stopped := sess.PushConfigOpts(lines, vrp.PushOptions{StopOnError: stop, AllowConfirm: answerConfirm})
				// 每条实际执行过的命令写入留痕（口令类参数在 trace.Log 里自动脱敏）。
				logTrace(env, canonical, port, results)
				out := map[string]any{
					"results": results, "stoppedEarly": stopped,
					"note": "已生效的配置不会自动回滚；确认无误后请调用 device_save 或传 save=true",
				}
				if stopped {
					// 中途停止（报错或停在确认框）：明确告知后续命令未下发、也不会保存。
					out["note"] = "已中途停止（命令报错或停在确认框）：后续命令未下发，且不会保存；已生效的配置不会自动回滚"
				}
				if doSave {
					if stopped {
						// 半截配置不保存：避免把未完成的配置固化到 flash。
						out["save"] = map[string]any{"saved": false, "skipped": true, "note": "下发中途停止，未执行保存"}
						return out, "", true
					}
					// 保存走 SaveWithRetry：自动回用户视图 + 确认框应答 + System is busy 退避重试。
					so := sess.SaveWithRetry(3, 2*time.Second)
					out["save"] = saveOutcomeResult(so)
					if !so.Saved {
						return out, "", true
					}
				}
				return out, "", stopped
			})
		},
	})

	// ---------- 工具 6：device_save（保存配置） ----------
	r.Register(&mcp.Tool{
		Name:        "device_save",
		Description: "保存设备当前配置（save → flash:/vrpcfg.zip）。保存前自动检查提示符：若停在系统视图或 WLAN 子视图（[xxx]），先逐级 return 回用户视图再 save；自动应答 Y/N 确认框（兼容 [Y/N] 与 (y/n)[n]）并接受默认文件名；遇到 AC 的 \"System is busy\" 会退避重试（最多 3 次）。结果：saved 以回显成功标记为准，busy/retryCount/lastError 说明 busy 情况，verified 是保存后用 dir flash: 确认到 vrpcfg.zip。",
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
				// SaveWithRetry：回用户视图 → save → 应答确认/文件名 → busy 退避重试 → dir flash: 校验。
				so := sess.SaveWithRetry(3, 2*time.Second)
				return saveOutcomeResult(so), "", !so.Saved
			})
		},
	})

	// ---------- 工具 7：device_batch（多台设备并发下发） ----------
	r.Register(&mcp.Tool{
		Name:        "device_batch",
		Description: "向多台设备并发下发配置：configs 给每台一份（键是设备名、name@port 或端口），或 devices + commands 给同一组命令（devices 省略=注册表里全部带 console 口的设备）。单台失败不影响其他设备；save 默认 true（某台中途停止时该台不保存）；遇到 [Y/N] 确认框默认中止，传 answer_confirm=true 自动答 y（[y/n/c] 不代答）。需要认证时传 username/password。返回每台的生效条数、失败命令、自动应答次数与耗时；命令留痕只记录实际执行过的行。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"configs":        map[string]any{"type": "object", "description": "设备名/端口 → 多行配置文本", "additionalProperties": map[string]any{"type": "string"}},
				"devices":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "设备名或端口列表（与 configs 二选一）"},
				"commands":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "对所有目标执行同一组命令"},
				"concurrency":    map[string]any{"type": "integer", "description": "并发数，默认 4，上限 16"},
				"save":           map[string]any{"type": "boolean", "description": "下发后保存，默认 true"},
				"answer_confirm": map[string]any{"type": "boolean", "description": "遇到 [y/n] 确认框自动答 y，默认 false"},
				"username":       map[string]any{"type": "string", "description": "console 用户名（需要认证时）"},
				"password":       map[string]any{"type": "string", "description": "console 密码（需要认证时）"},
			},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			// ---------- 读取参数 ----------
			configs := argStringMap(args, "configs")
			devices := argStringArray(args, "devices")
			commands := argStringArray(args, "commands")
			save := argBool(args, "save", true)
			conc := argInt(args, "concurrency", 4)
			answerConfirm := argBool(args, "answer_confirm", false)
			username, _ := argString(args, "username")
			password, _ := argString(args, "password")

			// ---------- 第 1 步：把各种入参形式统一转成 batch.Job 列表 ----------
			// configs：每台一份配置（map 遍历无序，先排序保证输出与留痕顺序稳定）；
			// devices + commands：对指定设备执行同一组命令；
			// 只有 commands：对注册表里所有带 console 口的设备执行（GUI-only 终端不在 List 里）。
			var jobs []batch.Job
			seen := map[int]bool{} // 防止同一个端口被 configs 和 devices 重复指定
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
				jobs = append(jobs, batch.Job{
					Name: name, Port: port, Username: username, Password: password,
					Config: lines, Save: save, AnswerConfirm: answerConfirm,
				})
				return "", false
			}
			switch {
			case len(configs) > 0:
				// configs 是 map：排序键，保证输出与留痕顺序可复现。
				keys := make([]string, 0, len(configs))
				for k := range configs {
					keys = append(keys, k)
				}
				sort.Strings(keys) // 固定顺序，保证结果与留痕可复现
				for _, target := range keys {
					if msg, bad := addJob(target, target, strings.Split(configs[target], "\n")); bad {
						return msg, true
					}
				}
			case len(devices) > 0 && len(commands) > 0:
				// 指定设备列表 + 同一组命令。
				for _, d := range devices {
					if msg, bad := addJob(d, d, commands); bad {
						return msg, true
					}
				}
			case len(devices) == 0 && len(commands) > 0:
				// 没给 devices：对注册表里全部带 console 口的设备执行。
				all := reg.List()
				if len(all) == 0 {
					return "注册表里还没有带 console 口的设备：请先 device_scan，或在 devices 里直接给端口号（STA/PC 等终端没有 console，不能批量下发）", true
				}
				for _, d := range all {
					if msg, bad := addJob(itoa(d.Port), d.Name, commands); bad {
						return msg, true
					}
				}
			default:
				return "请给 configs（每台一份），或 devices + commands（同一组命令）", true
			}

			// ---------- 第 2 步：并发执行（单台失败不影响其他设备） ----------
			results := batch.Run(jobs, conc)
			ok := 0
			for _, res := range results {
				if res.OK {
					ok++
				}
			}
			// 留痕：只记录实际执行过的行（连接失败或提前停止后没下发的行不记）
			if env.rec != nil {
				for _, res := range results {
					for _, lr := range res.Lines {
						_ = env.rec.Log(trace.Entry{Device: res.Name, Port: res.Port, Command: lr.Command, IsError: lr.IsError, Err: lr.Err, Confirmed: lr.Confirmed})
					}
				}
			}
			// 汇总每台设备登录时替调用方应答过的固定提问（如停止 Auto-Config）。
			notes := []string{}
			for _, res := range results {
				for _, n := range res.Notes {
					notes = append(notes, res.Name+"："+n)
				}
			}
			// ---------- 第 3 步：拼装汇总结果 ----------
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
// 注意：命令里的口令类参数会在 trace.Recorder.Log 内部自动脱敏。
func logTrace(env toolEnv, device string, port int, results []vrp.LineResult) {
	if env.rec == nil {
		return
	}
	for _, lr := range results {
		_ = env.rec.Log(trace.Entry{Device: device, Port: port, Command: lr.Command, IsError: lr.IsError, Err: lr.Err, Confirmed: lr.Confirmed})
	}
}

// addAlias 把 name 加入别名列表（去重；与当前名相同则不加）。
func addAlias(aliases []string, name, current string) []string {
	if name == "" || name == current {
		return aliases
	}
	for _, a := range aliases {
		if a == name {
			return aliases
		}
	}
	return append(aliases, name)
}

// isGenericPrompt 判断提示符里的名字是否是设备默认名/占位名（不能当作真实设备名）。
// 例如未上线 AP 的默认提示符是 <Huawei>，扫描结果里不能让它覆盖拓扑里的 AP1/AP2。
func isGenericPrompt(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "huawei", "quidway":
		return true
	}
	return strings.HasPrefix(name, "port-") || strings.HasPrefix(name, "auth-")
}

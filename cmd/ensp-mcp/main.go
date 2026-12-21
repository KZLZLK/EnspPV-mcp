// EnspPV-mcp —— 轻量化 eNSP MCP 服务器（单二进制，stdio 传输）。
//
// 文件职责：
//   - 程序入口：解析命令行参数、初始化运行数据目录与沙箱、启动 MCP stdio 循环；
//   - 公共辅助：设备定位（resolvePort）、会话执行（runSession）、JSON 参数解析等。
//
// 设计约束（改代码前务必遵守，dev/check.mjs 会自动扫描）：
//   - 只通过 stdio 与 MCP 客户端通信；stdout 仅输出协议 JSON，日志一律走 stderr
//   - telnet 连接目标固定 127.0.0.1 的 eNSP console 端口，host 不接受外部参数
//   - 不执行外部程序；对系统的读取仅限只读查询（卸载注册表项、进程名、VirtualBox 配置）
//   - 写文件仅限两个沙箱：exe 同目录的 data/（运行数据），以及 --workdir 指定的工作目录（拓扑文件）
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/YZKZK01/EnspPV-mcp/internal/mcp"
	"github.com/YZKZK01/EnspPV-mcp/internal/registry"
	"github.com/YZKZK01/EnspPV-mcp/internal/safefile"
	"github.com/YZKZK01/EnspPV-mcp/internal/trace"
	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

// 服务身份常量：MCP initialize 握手时回给客户端，--version 也会打印。
const (
	ServerName    = "EnspPV-mcp"
	ServerVersion = "0.4.1"
)

// toolEnv 是工具层用到的共享依赖，由 main 创建一次后传给三组工具的注册函数。
type toolEnv struct {
	reg *registry.Registry // 设备注册表（扫描/拓扑同步后按名字找端口）
	sb  *safefile.Sandbox  // 拓扑文件的工作目录沙箱（所有拓扑路径读写都经它校验）
	rec *trace.Recorder    // 命令留痕记录器（--no-trace 或数据目录不可写时为 nil）
}

// main 是程序入口：解析参数 → 准备数据目录/注册表/沙箱/留痕 → 启动 MCP stdio 服务。
func main() {
	// 日志统一走 stderr，并加固定前缀，方便在 MCP 客户端日志里辨认。
	log.SetFlags(0)
	log.SetPrefix("[EnspPV-mcp] ")

	// ---------- 第 1 步：解析命令行参数 ----------
	workdir := ""
	noTrace := false
	for i := 1; i < len(os.Args); i++ {
		a := os.Args[i]
		switch {
		case a == "--version" || a == "version":
			// 打印版本后立即退出，不启动服务。
			fmt.Printf("%s %s\n", ServerName, ServerVersion)
			return
		case a == "--workdir" && i+1 < len(os.Args):
			// 支持 "--workdir 目录" 两个参数的形式。
			i++
			workdir = os.Args[i]
		case strings.HasPrefix(a, "--workdir="):
			// 也支持 "--workdir=目录" 这种等号形式。
			workdir = strings.TrimPrefix(a, "--workdir=")
		case a == "--no-trace":
			// 关闭命令留痕（适合公共电脑或不想留日志的场景）。
			noTrace = true
		default:
			// 未知参数直接报错退出，避免静默忽略造成误用。
			log.Fatalf("未知参数: %s（支持：--workdir <目录>、--no-trace、--version）", a)
		}
	}
	if workdir == "" {
		// 没指定工作目录时默认用 exe 所在目录，保证开箱即用。
		workdir = exeDir()
	}

	// ---------- 第 2 步：准备运行数据目录（exe 同目录 data/） ----------
	// 运行数据包括设备注册表 registry.json 和命令留痕 trace/commands.jsonl。
	// 若目录不可写（如只读介质），注册表退化为仅内存，留痕自动关闭，服务仍可运行。
	dataDir := filepath.Join(exeDir(), "data")
	regPath := filepath.Join(dataDir, "registry.json")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Printf("警告: 数据目录不可写（%v），设备注册表改为仅内存保存", err)
		regPath = ""
	}
	reg, err := registry.Load(regPath)
	if err != nil {
		// 注册表文件损坏时不让服务起不来：打印警告并以空表重启。
		log.Printf("警告: 设备注册表装载失败: %v（以空表重启）", err)
		reg = registry.New(regPath)
	}

	// ---------- 第 3 步：初始化工作目录沙箱 ----------
	// 所有拓扑文件的读写都要先通过 safefile.Sandbox 的路径校验（防 ../ 与符号链接逃逸）。
	sb, err := safefile.New(workdir)
	if err != nil {
		log.Fatalf("工作目录不可用: %v", err)
	}

	// ---------- 第 4 步：初始化命令留痕（可选） ----------
	var rec *trace.Recorder
	if !noTrace && regPath != "" {
		if r, terr := trace.Open(filepath.Join(dataDir, "trace", "commands.jsonl")); terr == nil {
			rec = r
		} else {
			log.Printf("警告: 命令留痕不可用（%v），继续运行", terr)
		}
	}

	// ---------- 第 5 步：注册 15 个工具并进入 stdio 主循环 ----------
	srv := &mcp.Server{Name: ServerName, Version: ServerVersion, Tools: buildTools(toolEnv{reg: reg, sb: sb, rec: rec})}
	if err := srv.Run(os.Stdin, os.Stdout); err != nil {
		log.Fatalf("stdio 循环异常退出: %v", err)
	}
}

// buildTools 注册全部工具：设备 7 个 + 拓扑 4 个 + 验收 4 个，共 15 个。
func buildTools(env toolEnv) *mcp.Registry {
	r := mcp.NewRegistry()
	registerDeviceTools(r, env) // echo / env_report / device_scan / device_exec / device_push_config / device_save / device_batch
	registerTopoTools(r, env)   // topo_models / topo_info / topo_create / topo_export
	registerVerifyTools(r, env) // lab_verify / trace_report / config_draft / lab_template
	return r
}

// exeDir 返回本程序所在目录（取不到时退化为当前目录 "."）。
// 运行数据目录 data/ 就是基于这个目录计算的，确保"数据跟着 exe 走"。
func exeDir() string {
	if p, err := os.Executable(); err == nil {
		return filepath.Dir(p)
	}
	return "."
}

// runSession 是设备类工具的统一执行模板：
// 定位设备（resolvePort）→ 建立 console 会话（vrp.Connect）→ 执行业务回调 fn → 统一序列化输出。
// 回调 fn 返回 (结果对象, 错误文本, 是否错误)；返回非空错误文本时直接作为工具错误输出。
func runSession(env toolEnv, args map[string]any,
	fn func(*vrp.Session) (any, string, bool)) (string, bool) {
	// 1) 读取并校验 target 参数（设备名 / 别名 / name@port / 端口号）。
	target, _ := argString(args, "target")
	if target == "" {
		return "缺少 target 参数（设备名或 console 端口号）", true
	}
	// 2) 把 target 解析成 console 端口；GUI-only 终端会在这里被明确拒绝并给出图形界面提示。
	port, name, err := resolvePort(env.reg, target)
	if err != nil {
		return err.Error(), true
	}
	// 3) 可选的 console 认证凭据：只在本次连接使用，不落盘、不写日志。
	user, _ := argString(args, "username")
	pass, _ := argString(args, "password")
	sess, err := vrp.Connect(vrp.Options{Port: port, Username: user, Password: pass})
	if err != nil {
		return err.Error(), true
	}
	defer sess.Close() // 工具返回前务必关闭 telnet 会话

	// 4) 执行业务回调（查询、下发、保存等）。
	result, errMsg, isErr := fn(sess)
	if errMsg != "" {
		return errMsg, true
	}
	// 5) 登录时替调用方应答过固定提问（如停止 Auto-Config）：如实带进结果，便于审计。
	if m, ok := result.(map[string]any); ok && len(sess.Notes()) > 0 {
		m["notes"] = sess.Notes()
	}
	// 6) 统一序列化成缩进 JSON 文本；fn 给出结构化错误结果时同样标记 isError。
	text, bad := mustJSON(result)
	_ = name // 保留 name 返回值供未来使用（当前 trace 由调用方自行记录规范名）
	return text, isErr || bad
}

// resolvePort 把"设备名 / 别名 / name@port / 端口号 / port:N"解析成 console 端口。
//   - 找到 GUI-only 终端（STA/PC 等）或 Port<=0 的条目：报错并提示去 eNSP 图形界面操作；
//   - 重名（ErrAmbiguous）：原样返回错误，提示调用方用 name@port 或端口号消歧义；
//   - 没登记过的纯端口号：允许直接连接（保持"不扫描也能按端口操作"的旧行为）；
//   - 其它情况：报"未找到设备"并附下一步提示。
func resolvePort(reg *registry.Registry, target string) (port int, name string, err error) {
	d, ferr := reg.Find(target)
	if ferr == nil {
		if d.GUIOnly || d.Port <= 0 {
			return 0, "", fmt.Errorf("设备 %q 没有 console 口，不能用命令行配置：%s", target, guiHint(d.Model))
		}
		return d.Port, d.Name, nil
	}
	if errors.Is(ferr, registry.ErrAmbiguous) {
		return 0, "", ferr
	}
	// 没登记过的纯端口号：允许直接连接（旧行为：不扫描也能按端口操作）
	if p, ok := registry.ParsePort(target); ok {
		return p, target, nil
	}
	return 0, "", fmt.Errorf("未找到设备 %q：请先运行 device_scan（可用 topo 参数按拓扑校正设备名）；若它是 STA/PC 等终端，它们没有 console 口，不能通过命令行配置，请在 eNSP 拓扑里双击设备用图形界面操作", target)
}

// guiHint 按设备型号返回无 console 终端的图形界面操作提示。
func guiHint(model string) string {
	switch model {
	case "STA":
		return "STA 没有 CLI 配置入口：请在 eNSP 拓扑里双击该设备，选择 SSID 并输入密码连接（这一步只能人工完成）"
	case "PC", "Laptop", "Server", "MCS":
		return "终端没有 CLI 配置入口：请在 eNSP 里双击该设备，用图形界面配置 IP/DHCP 等参数"
	default:
		return "请在 eNSP 拓扑里双击该设备用图形界面配置"
	}
}

// saveOutcomeResult 把 vrp.SaveOutcome 整理成工具输出的 map：
// saved（是否成功）/ busy（是否遇到 System is busy）/ retryCount（重试次数）/ lastError（失败原因）/
// verified（dir flash: 是否确认到 vrpcfg.zip）/ output（最后一次 save 原始回显）。
func saveOutcomeResult(o vrp.SaveOutcome) map[string]any {
	m := map[string]any{
		"output":     o.Output,
		"saved":      o.Saved,
		"retryCount": o.RetryCount,
		"verified":   o.Verified,
	}
	if o.Busy {
		m["busy"] = true
	}
	if o.LastError != "" {
		m["lastError"] = o.LastError
	}
	return m
}

// ---------- 参数辅助 ----------
// MCP 工具参数是从 JSON 解码出来的 map[string]any，下面的辅助函数负责安全地取各种类型。

// argString 读取字符串参数；不存在或类型不符时返回 ("", false)。
func argString(args map[string]any, key string) (string, bool) {
	if v, ok := args[key]; ok {
		if s, ok2 := v.(string); ok2 {
			return s, true
		}
	}
	return "", false
}

// argInt 读取整数参数（JSON 数字解码后是 float64，这里转成 int）；缺省时返回 def。
func argInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		if f, ok2 := v.(float64); ok2 {
			return int(f)
		}
	}
	return def
}

// argBool 读取布尔参数；缺省或类型不符时返回 def。
func argBool(args map[string]any, key string, def bool) bool {
	if v, ok := args[key]; ok {
		if b, ok2 := v.(bool); ok2 {
			return b
		}
	}
	return def
}

// argStringArray 依次尝试多个键，把值解析成字符串数组：
// 值可以是数组，也可以是（多行）字符串（按 \n 拆行）；都取不到时返回 nil。
func argStringArray(args map[string]any, keys ...string) []string {
	for _, k := range keys {
		v, ok := args[k]
		if !ok {
			continue
		}
		switch vv := v.(type) {
		case string:
			// 多行配置文本：去掉首尾空白后按行拆分。
			if s := strings.TrimSpace(vv); s != "" {
				return strings.Split(s, "\n")
			}
		case []any:
			// JSON 数组：逐个取非空字符串项。
			var out []string
			for _, item := range vv {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, s)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

// argStringMap 读取"名字 → 字符串"的对象（如 device_batch 的 configs 参数）。
func argStringMap(args map[string]any, key string) map[string]string {
	v, ok := args[key]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for k, vv := range m {
		if s, ok := vv.(string); ok {
			out[k] = s
		}
	}
	return out
}

// decodeInto 用 JSON 往返把 map/数组参数解到具体 Go 结构体（工具参数本身就是 JSON）。
// 这样各工具可以直接用带 json tag 的结构体接收参数，避免手写一堆类型断言。
func decodeInto(v any, dst any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// mustJSON 把结果序列化成带缩进的 JSON 文本；失败时返回错误文本并把第二个返回值置为 true。
func mustJSON(v any) (string, bool) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "结果序列化失败: " + err.Error(), true
	}
	return string(b), false
}

// itoa 是 strconv.Itoa 的短别名，供工具描述/错误信息里拼端口号用。
func itoa(n int) string { return strconv.Itoa(n) }

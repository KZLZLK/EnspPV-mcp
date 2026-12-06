// EnspPV-mcp —— 轻量化 eNSP MCP 服务器（单二进制，stdio 传输）。
//
// 设计约束：
//   - 只通过 stdio 与 MCP 客户端通信；stdout 仅输出协议 JSON，日志一律走 stderr
//   - telnet 连接目标固定 127.0.0.1 的 eNSP console 端口，host 不接受外部参数
//   - 不执行外部程序；对系统的读取仅限只读查询（卸载注册表项、进程名、VirtualBox 配置）
//   - 写文件仅限两个沙箱：exe 同目录的 data/（运行数据），以及 --workdir 指定的工作目录（拓扑文件）
package main

import (
	"encoding/json"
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

const (
	ServerName    = "EnspPV-mcp"
	ServerVersion = "0.3.0"
)

// toolEnv 是工具层用到的共享依赖。
type toolEnv struct {
	reg *registry.Registry // 设备注册表（扫描后按名字找端口）
	sb  *safefile.Sandbox  // 拓扑文件的工作目录沙箱
	rec *trace.Recorder    // 命令留痕（可为 nil）
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("[EnspPV-mcp] ")

	workdir := ""
	noTrace := false
	for i := 1; i < len(os.Args); i++ {
		a := os.Args[i]
		switch {
		case a == "--version" || a == "version":
			fmt.Printf("%s %s\n", ServerName, ServerVersion)
			return
		case a == "--workdir" && i+1 < len(os.Args):
			i++
			workdir = os.Args[i]
		case strings.HasPrefix(a, "--workdir="):
			workdir = strings.TrimPrefix(a, "--workdir=")
		case a == "--no-trace":
			noTrace = true
		default:
			log.Fatalf("未知参数: %s（支持：--workdir <目录>、--no-trace、--version）", a)
		}
	}
	if workdir == "" {
		workdir = exeDir()
	}

	// 运行数据目录：exe 同目录下的 data/（注册表、留痕）。不可写时退化为仅内存。
	dataDir := filepath.Join(exeDir(), "data")
	regPath := filepath.Join(dataDir, "registry.json")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Printf("警告: 数据目录不可写（%v），设备注册表改为仅内存保存", err)
		regPath = ""
	}
	reg, err := registry.Load(regPath)
	if err != nil {
		log.Printf("警告: 设备注册表装载失败: %v（以空表重启）", err)
		reg = registry.New(regPath)
	}

	sb, err := safefile.New(workdir)
	if err != nil {
		log.Fatalf("工作目录不可用: %v", err)
	}

	var rec *trace.Recorder
	if !noTrace && regPath != "" {
		if r, terr := trace.Open(filepath.Join(dataDir, "trace", "commands.jsonl")); terr == nil {
			rec = r
		} else {
			log.Printf("警告: 命令留痕不可用（%v），继续运行", terr)
		}
	}

	srv := &mcp.Server{Name: ServerName, Version: ServerVersion, Tools: buildTools(toolEnv{reg: reg, sb: sb, rec: rec})}
	if err := srv.Run(os.Stdin, os.Stdout); err != nil {
		log.Fatalf("stdio 循环异常退出: %v", err)
	}
}

// buildTools 注册全部工具：设备 7 个 + 拓扑 4 个 + 验收 4 个。
func buildTools(env toolEnv) *mcp.Registry {
	r := mcp.NewRegistry()
	registerDeviceTools(r, env)
	registerTopoTools(r, env)
	registerVerifyTools(r, env)
	return r
}

// exeDir 返回本程序所在目录（取不到时退化为当前目录）。
func exeDir() string {
	if p, err := os.Executable(); err == nil {
		return filepath.Dir(p)
	}
	return "."
}

// runSession 定位设备 → 建立会话 → 执行 fn → 统一输出。
// fn 返回 (结果对象, 错误文本, 是否错误)。
func runSession(env toolEnv, args map[string]any,
	fn func(*vrp.Session) (any, string, bool)) (string, bool) {
	target, _ := argString(args, "target")
	if target == "" {
		return "缺少 target 参数（设备名或 console 端口号）", true
	}
	port, name, err := resolvePort(env.reg, target)
	if err != nil {
		return err.Error(), true
	}
	user, _ := argString(args, "username")
	pass, _ := argString(args, "password")
	sess, err := vrp.Connect(vrp.Options{Port: port, Username: user, Password: pass})
	if err != nil {
		return err.Error(), true
	}
	defer sess.Close()
	result, errMsg, isErr := fn(sess)
	if errMsg != "" {
		return errMsg, true
	}
	// 登录时替调用方应答过固定提问（如停止 Auto-Config）：如实带进结果
	if m, ok := result.(map[string]any); ok && len(sess.Notes()) > 0 {
		m["notes"] = sess.Notes()
	}
	text, bad := mustJSON(result)
	_ = name
	return text, isErr || bad // fn 给出结构化错误结果时同样标记 isError
}

// resolvePort 把"设备名 / 端口号 / port:N"解析成 console 端口。
func resolvePort(reg *registry.Registry, target string) (port int, name string, err error) {
	if d, ok := reg.Find(target); ok {
		return d.Port, d.Name, nil
	}
	if p, ok := registry.ParsePort(target); ok {
		return p, target, nil
	}
	return 0, "", fmt.Errorf("未找到设备 %q：请先运行 device_scan，或直接用 console 端口号（如 \"2000\"）", target)
}

// saveResult 把 save 的回显整理成结构化结果；saved 以回显中的成功标记为准。
func saveResult(out string, err error) map[string]any {
	sv := map[string]any{"output": out, "saved": vrp.IsSaveSuccess(out)}
	if err != nil {
		sv["error"] = err.Error()
		sv["saved"] = false
	}
	return sv
}

// ---------- 参数辅助 ----------

func argString(args map[string]any, key string) (string, bool) {
	if v, ok := args[key]; ok {
		if s, ok2 := v.(string); ok2 {
			return s, true
		}
	}
	return "", false
}

func argInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		if f, ok2 := v.(float64); ok2 {
			return int(f)
		}
	}
	return def
}

func argBool(args map[string]any, key string, def bool) bool {
	if v, ok := args[key]; ok {
		if b, ok2 := v.(bool); ok2 {
			return b
		}
	}
	return def
}

// argStringArray 依次尝试多个键：数组或（多行）字符串。
func argStringArray(args map[string]any, keys ...string) []string {
	for _, k := range keys {
		v, ok := args[k]
		if !ok {
			continue
		}
		switch vv := v.(type) {
		case string:
			if s := strings.TrimSpace(vv); s != "" {
				return strings.Split(s, "\n")
			}
		case []any:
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

// argStringMap 读取"名字 → 字符串"的对象（如 device_batch 的 configs）。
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

// decodeInto 用 JSON 往返把 map/数组参数解到具体类型（工具参数本身就是 JSON）。
func decodeInto(v any, dst any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// mustJSON 序列化为缩进 JSON；失败时返回错误文本。
func mustJSON(v any) (string, bool) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "结果序列化失败: " + err.Error(), true
	}
	return string(b), false
}

// itoa 是 strconv.Itoa 的短别名，供工具描述里拼端口用。
func itoa(n int) string { return strconv.Itoa(n) }

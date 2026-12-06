package main

// 端到端测试：模拟设备 → device_scan → device_exec → device_push_config(save) → device_save，
// 走完整 MCP 工具层（参数解析、注册表、会话管理、JSON 输出）。

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/YZKZK01/EnspPV-mcp/internal/mcp"
	"github.com/YZKZK01/EnspPV-mcp/internal/registry"
	"github.com/YZKZK01/EnspPV-mcp/internal/safefile"
	"github.com/YZKZK01/EnspPV-mcp/internal/trace"
	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

type rpcResp struct {
	ID     int `json:"id"`
	Result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

const initReq = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}`

// newEnv 为测试构造工具环境（沙箱用临时目录）。
func newEnv(t *testing.T, reg *registry.Registry) toolEnv {
	t.Helper()
	sb, err := safefile.New(t.TempDir())
	if err != nil {
		t.Fatalf("创建测试沙箱失败: %v", err)
	}
	return toolEnv{reg: reg, sb: sb}
}

// runRPC 把一串 tools/call 请求（第 1 条固定为 initialize）喂给服务器，返回按 id 索引的应答。
func runRPC(t *testing.T, reg *registry.Registry, reqs ...string) map[int]rpcResp {
	t.Helper()
	return runRPCEnv(t, newEnv(t, reg), reqs...)
}

// runRPCEnv 与 runRPC 相同，但可指定工具环境（拓扑类测试要拿到沙箱目录）。
func runRPCEnv(t *testing.T, env toolEnv, reqs ...string) map[int]rpcResp {
	t.Helper()
	srv := &mcp.Server{Name: ServerName, Version: ServerVersion, Tools: buildTools(env)}
	var out strings.Builder
	in := strings.Join(append([]string{initReq}, reqs...), "\n") + "\n"
	if err := srv.Run(strings.NewReader(in), &out); err != nil {
		t.Fatalf("stdio 循环失败: %v", err)
	}

	resps := map[int]rpcResp{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var r rpcResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("应答行无法解析: %q (%v)", line, err)
		}
		resps[r.ID] = r
	}
	return resps
}

// toolText 返回某次 tools/call 的文本结果（JSON-RPC 层错误即测试失败）。
func toolText(t *testing.T, resps map[int]rpcResp, id int) string {
	t.Helper()
	r := resps[id]
	if r.Error != nil {
		t.Fatalf("id=%d 返回错误: %s", id, r.Error.Message)
	}
	if len(r.Result.Content) == 0 {
		t.Fatalf("id=%d 无 content", id)
	}
	return r.Result.Content[0].Text
}

func call(id int, tool, argsJSON string) string {
	return `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + argsJSON + `}}`
}

func TestDeviceToolsE2E(t *testing.T) {
	ms := vrp.NewMockServer(vrp.MockConfig{Name: "R1"})
	defer ms.Close()

	reg := registry.New(filepath.Join(t.TempDir(), "registry.json"))
	p := strconv.Itoa(ms.Port())
	resps := runRPC(t, reg,
		call(2, "device_scan", `{"from":`+p+`,"to":`+p+`}`),
		call(3, "device_exec", `{"target":"R1","commands":["display version"]}`),
		call(4, "device_push_config", `{"target":"R1","config":"interface GigabitEthernet0/0/1\nip address 10.1.1.1 24\nbad-cmd","stop_on_error":false,"save":true}`),
		call(5, "device_exec", `{"target":"R1","command":"display current-configuration"}`),
		call(6, "device_save", `{"target":"R1"}`),
	)

	// device_scan：发现并注册 R1
	var scan struct {
		Found []struct {
			Name      string `json:"name"`
			Port      int    `json:"port"`
			NeedsAuth bool   `json:"needsAuth"`
		} `json:"found"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 2)), &scan); err != nil {
		t.Fatalf("device_scan 结果解析失败: %v (%s)", err, toolText(t, resps, 2))
	}
	if scan.Count != 1 || len(scan.Found) != 1 || scan.Found[0].Name != "R1" || scan.Found[0].NeedsAuth {
		t.Fatalf("device_scan 应发现 1 台名为 R1 的无认证设备: %s", toolText(t, resps, 2))
	}
	if scan.Found[0].Port != ms.Port() {
		t.Fatalf("端口不一致: %d != %d", scan.Found[0].Port, ms.Port())
	}

	// device_exec
	var exec struct {
		Results []struct {
			Output  string `json:"output"`
			IsError bool   `json:"isError"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 3)), &exec); err != nil {
		t.Fatalf("device_exec 结果解析失败: %v", err)
	}
	if len(exec.Results) != 1 || !strings.Contains(exec.Results[0].Output, "Version 5.160") || exec.Results[0].IsError {
		t.Fatalf("device_exec 回显异常: %+v", exec.Results)
	}

	// device_push_config：三行（第三行错误），不停止，末尾 save 成功
	var push struct {
		Results []struct {
			Command string `json:"command"`
			IsError bool   `json:"isError"`
		} `json:"results"`
		Save struct {
			Output string `json:"output"`
			Saved  bool   `json:"saved"`
		} `json:"save"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 4)), &push); err != nil {
		t.Fatalf("device_push_config 结果解析失败: %v (%s)", err, toolText(t, resps, 4))
	}
	if len(push.Results) != 3 || !push.Results[2].IsError || push.Results[0].IsError {
		t.Fatalf("第三行 bad-cmd 应标记错误、前两行正常: %+v", push.Results)
	}
	if !push.Save.Saved || !ms.Saved() {
		t.Fatalf("save=true 应保存成功: %+v", push.Save)
	}
	if resps[4].Result.IsError {
		t.Fatalf("下发+保存成功时不应标记 isError: %s", toolText(t, resps, 4))
	}

	// 跨调用读回：下发的配置留在设备上，新会话能读到，且不混入提示符/命令回显
	cfg := toolText(t, resps, 5)
	if !strings.Contains(cfg, "ip address 10.1.1.1 24") || strings.Contains(cfg, "<R1>") {
		t.Fatalf("读回结果异常: %s", cfg)
	}

	// device_save：saved 判定落到结果里
	var sv struct {
		Saved bool `json:"saved"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 6)), &sv); err != nil {
		t.Fatalf("device_save 结果解析失败: %v", err)
	}
	if !sv.Saved || resps[6].Result.IsError {
		t.Fatalf("device_save 应返回 saved=true: %s", toolText(t, resps, 6))
	}
}

// 没扫描过也能用：纯数字 / "port:N" 直接连接；设备名必须先扫描注册。
func TestDeviceExecByPortWithoutScan(t *testing.T) {
	ms := vrp.NewMockServer(vrp.MockConfig{Name: "R1"})
	defer ms.Close()

	reg := registry.New("") // 未扫描：空注册表
	p := strconv.Itoa(ms.Port())
	resps := runRPC(t, reg,
		call(2, "device_exec", `{"target":"`+p+`","command":"display version"}`),
		call(3, "device_exec", `{"target":"port:`+p+`","command":"display version"}`),
		call(4, "device_exec", `{"target":"R1","command":"display version"}`),
	)
	for _, id := range []int{2, 3} {
		if out := toolText(t, resps, id); !strings.Contains(out, "Version 5.160") || resps[id].Result.IsError {
			t.Fatalf("id=%d 按端口直连应成功: %s", id, out)
		}
	}
	if out := toolText(t, resps, 4); !resps[4].Result.IsError || !strings.Contains(out, "未找到设备") {
		t.Fatalf("未注册的设备名应提示先扫描: %s", out)
	}
}

// 全新开机的路由器：扫描时替它应答"停止 Auto-Config"并标出 firstBoot；
// 未经扫描直接下发时，结果里如实带上应答说明。
func TestFirstBootRouterNotes(t *testing.T) {
	scanned := vrp.NewMockServer(vrp.MockConfig{Name: "AR1", Silent: true, FirstBoot: true})
	defer scanned.Close()
	direct := vrp.NewMockServer(vrp.MockConfig{Name: "AR2", Silent: true, FirstBoot: true})
	defer direct.Close()

	ps, pd := strconv.Itoa(scanned.Port()), strconv.Itoa(direct.Port())
	resps := runRPC(t, registry.New(""),
		call(2, "device_scan", `{"from":`+ps+`,"to":`+ps+`}`),
		call(3, "device_push_config", `{"target":"`+pd+`","config":"sysname R2"}`),
	)
	if out := toolText(t, resps, 2); !strings.Contains(out, `"firstBoot": true`) || !strings.Contains(out, `"name": "AR1"`) || resps[2].Result.IsError {
		t.Fatalf("device_scan 应标出 firstBoot 并解析出设备名: %s", out)
	}
	if out := toolText(t, resps, 3); !strings.Contains(out, "Auto-Config") || resps[3].Result.IsError {
		t.Fatalf("device_push_config 结果应带上 Auto-Config 应答说明: %s", out)
	}
}

// 拓扑工具：生成 → 解析 → 导出；越界路径与覆盖都要被拦住。
func TestTopoToolsE2E(t *testing.T) {
	env := newEnv(t, registry.New(""))
	spec := `{"devices":[{"name":"R1","model":"AR2220"},{"name":"SW1","model":"S5700"}],"links":[{"from":"R1","to":"SW1","fromIndex":0,"toIndex":0}]}`
	resps := runRPCEnv(t, env,
		call(2, "topo_create", `{"spec":`+spec+`,"out":"lab.topo"}`),
		call(3, "topo_info", `{"path":"lab.topo"}`),
		call(4, "topo_export", `{"path":"lab.topo","format":"mermaid"}`),
		call(5, "topo_export", `{"path":"lab.topo","format":"csv","out":"lab.csv"}`),
		call(6, "topo_info", `{"path":"../escape.topo"}`),
		call(7, "topo_create", `{"spec":`+spec+`,"out":"lab.topo"}`),
	)
	var created struct {
		Path        string `json:"path"`
		DeviceCount int    `json:"deviceCount"`
		LinkCount   int    `json:"linkCount"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 2)), &created); err != nil || created.DeviceCount != 2 || created.LinkCount != 1 {
		t.Fatalf("topo_create 结果异常: %v %s", err, toolText(t, resps, 2))
	}
	if b, err := os.ReadFile(filepath.Join(env.sb.Root(), "lab.topo")); err != nil || !strings.Contains(string(b), "R1") {
		t.Fatalf("生成的 .topo 应存在且包含设备: %v", err)
	}
	if out := toolText(t, resps, 3); !strings.Contains(out, `"deviceCount": 2`) || !strings.Contains(out, "GE0/0/0") {
		t.Fatalf("topo_info 应返回设备与接口名: %s", out)
	}
	if out := toolText(t, resps, 4); !strings.Contains(out, "flowchart LR") || !strings.Contains(out, "R1") {
		t.Fatalf("topo_export mermaid 输出不对: %s", out)
	}
	if out := toolText(t, resps, 5); !strings.Contains(out, "lab-links.csv") {
		t.Fatalf("CSV 导出应写两个文件: %s", out)
	}
	if out := toolText(t, resps, 6); !resps[6].Result.IsError || !strings.Contains(out, "工作目录") {
		t.Fatalf("越界路径应被拒绝: %s", out)
	}
	if out := toolText(t, resps, 7); !resps[7].Result.IsError || !strings.Contains(out, "已存在") {
		t.Fatalf("默认不应覆盖已有文件: %s", out)
	}
}

// 批量下发、规则验收、命令留痕三个工具串起来跑。
func TestBatchVerifyTraceTools(t *testing.T) {
	d1 := vrp.NewMockServer(vrp.MockConfig{Name: "R1"})
	d2 := vrp.NewMockServer(vrp.MockConfig{Name: "R2"})
	defer d1.Close()
	defer d2.Close()
	env := newEnv(t, registry.New(""))
	rec, err := trace.Open(filepath.Join(t.TempDir(), "commands.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	env.rec = rec
	p1, p2 := strconv.Itoa(d1.Port()), strconv.Itoa(d2.Port())
	resps := runRPCEnv(t, env,
		call(2, "device_batch", `{"configs":{"`+p1+`":"sysname R1","`+p2+`":"sysname R2"},"save":false}`),
		call(3, "lab_verify", `{"checks":[{"target":"`+p1+`","command":"display version","expect":{"contains":"Version 5.160"}},{"target":"`+p2+`","command":"display version","expect":{"contains":"不存在的内容"}}]}`),
		call(4, "trace_report", `{"limit":100}`),
	)
	var br struct {
		OK     int `json:"ok"`
		Failed int `json:"failed"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 2)), &br); err != nil || br.OK != 2 || br.Failed != 0 {
		t.Fatalf("device_batch 应两台都成功: %v %s", err, toolText(t, resps, 2))
	}
	var vr struct {
		Passed    int  `json:"passed"`
		Total     int  `json:"total"`
		AllPassed bool `json:"allPassed"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 3)), &vr); err != nil || vr.Passed != 1 || vr.Total != 2 || vr.AllPassed {
		t.Fatalf("lab_verify 应为 1/2 不通过: %v %s", err, toolText(t, resps, 3))
	}
	var tr struct {
		Count int `json:"count"`
		Stats []struct {
			Total int `json:"total"`
		} `json:"stats"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 4)), &tr); err != nil || tr.Count < 2 || len(tr.Stats) != 2 {
		t.Fatalf("trace_report 应有两台设备的留痕: %v %s", err, toolText(t, resps, 4))
	}
}

// 配置草案与内置模板。
func TestConfigDraftAndTemplate(t *testing.T) {
	env := newEnv(t, registry.New(""))
	resps := runRPCEnv(t, env,
		call(2, "config_draft", `{"kind":"dhcp-interface","params":{"iface":"GigabitEthernet0/0/1","ip":"192.168.2.1","mask":"255.255.255.0","dns":"114.114.114.114"}}`),
		call(3, "lab_template", `{"out":"campus.topo"}`),
		call(4, "topo_info", `{"path":"campus.topo"}`),
	)
	if out := toolText(t, resps, 2); !strings.Contains(out, "dhcp select interface") || !strings.Contains(out, "dns-list 114.114.114.114") {
		t.Fatalf("配置草案不对: %s", out)
	}
	var tr struct {
		DeviceCount int `json:"deviceCount"`
		LinkCount   int `json:"linkCount"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 3)), &tr); err != nil || tr.DeviceCount != 13 || tr.LinkCount != 12 {
		t.Fatalf("模板应为 13 台 12 条连线: %v %s", err, toolText(t, resps, 3))
	}
	if out := toolText(t, resps, 4); !strings.Contains(out, `"deviceCount": 13`) {
		t.Fatalf("模板文件应能读回 13 台设备: %s", out)
	}
}

// 扫不到设备：不算错误，但要说明下一步。hint 来自环境诊断（内容随本机环境变化，只断言非空）。
func TestScanEmptyGivesHint(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close() // 刚释放的端口：确定没有监听

	resps := runRPC(t, registry.New(""), call(2, "device_scan", `{"from":`+p+`,"to":`+p+`}`))
	var scan struct {
		Count int    `json:"count"`
		Hint  string `json:"hint"`
	}
	out := toolText(t, resps, 2)
	if err := json.Unmarshal([]byte(out), &scan); err != nil {
		t.Fatalf("device_scan 结果解析失败: %v (%s)", err, out)
	}
	if scan.Count != 0 || scan.Hint == "" || resps[2].Result.IsError {
		t.Fatalf("扫不到设备时应 count=0、带非空 hint、且不算错误: %s", out)
	}
}

func TestDeviceAuthAndConfirm(t *testing.T) {
	ms := vrp.NewMockServer(vrp.MockConfig{Name: "SW1", User: "admin", Pass: "huawei@123"})
	defer ms.Close()

	reg := registry.New("")
	p := strconv.Itoa(ms.Port())
	resps := runRPC(t, reg,
		call(2, "device_scan", `{"from":`+p+`,"to":`+p+`}`),
		call(3, "device_exec", `{"target":"`+p+`","command":"display version"}`),
		call(4, "device_exec", `{"target":"`+p+`","command":"display version","username":"admin","password":"huawei@123"}`),
		call(5, "device_exec", `{"target":"`+p+`","commands":["reset-saved","display version"],"username":"admin","password":"huawei@123"}`),
	)

	var scan struct {
		Found []struct {
			Name      string `json:"name"`
			NeedsAuth bool   `json:"needsAuth"`
		} `json:"found"`
	}
	if err := json.Unmarshal([]byte(toolText(t, resps, 2)), &scan); err != nil || len(scan.Found) != 1 {
		t.Fatalf("device_scan 结果异常: %v (%s)", err, toolText(t, resps, 2))
	}
	if !scan.Found[0].NeedsAuth || scan.Found[0].Name != "auth-"+p {
		t.Fatalf("认证设备应标记 needsAuth 并以 auth-端口 命名: %+v", scan.Found[0])
	}

	// 缺凭据：明确报错，告诉调用方要传 username/password
	if out := toolText(t, resps, 3); !resps[3].Result.IsError || !strings.Contains(out, "username") {
		t.Fatalf("缺凭据应明确提示需要认证: %s", out)
	}

	// 带凭据：成功
	if out := toolText(t, resps, 4); resps[4].Result.IsError || !strings.Contains(out, "Version 5.160") {
		t.Fatalf("带凭据应执行成功: %s", out)
	}

	// 确认框：立即中止，后续命令不执行，整体标记 isError
	var exec struct {
		Results []struct {
			Command string `json:"command"`
			Err     string `json:"err"`
		} `json:"results"`
		Aborted bool `json:"aborted"`
	}
	out := toolText(t, resps, 5)
	if err := json.Unmarshal([]byte(out), &exec); err != nil {
		t.Fatalf("device_exec 结果解析失败: %v (%s)", err, out)
	}
	if !exec.Aborted || len(exec.Results) != 1 || !strings.Contains(exec.Results[0].Err, "确认框") || !resps[5].Result.IsError {
		t.Fatalf("确认框应立即中止且不执行后续命令: %s", out)
	}
}

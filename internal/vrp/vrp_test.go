package vrp

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExecDisplayVersion(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()

	out, err := s.Exec("display version")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "Version 5.160") {
		t.Errorf("回显缺少版本行: %q", out)
	}
	if strings.Contains(out, "<R1>") {
		t.Errorf("输出未剥离提示符: %q", out)
	}
}

// GBK 解码：mock 用 GBK 发送中文，客户端应解码为 UTF-8。
func TestExecGBKDecoding(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()

	out, err := s.Exec("display version")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "华为路由器") {
		t.Errorf("GBK 中文未正确解码: %q", out)
	}
}

func TestAuthLogin(t *testing.T) {
	m := newMock(t, "SW1", "admin", "huawei@123")
	s, err := Connect(Options{Port: m.Port(), Username: "admin", Password: "huawei@123", ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("带认证连接失败: %v", err)
	}
	defer s.Close()

	out, err := s.Exec("display current-configuration")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "sysname SW1") {
		t.Errorf("回显缺少 sysname: %q", out)
	}
}

func TestPushStopOnError(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()

	lines := []string{"sysname NEWNAME", "bad-cmd", "ip address 10.1.1.1 24"}
	results, stopped := s.PushConfig(lines, true)
	if !stopped {
		t.Errorf("应触发 stop_on_error")
	}
	if len(results) != 2 {
		t.Fatalf("应在第 2 行后停止，得到 %d 条结果", len(results))
	}
	if results[0].IsError {
		t.Errorf("第 1 行不应报错: %+v", results[0])
	}
	if !results[1].IsError {
		t.Errorf("第 2 行（bad-cmd）应识别为错误: %+v", results[1])
	}
	if !strings.Contains(results[1].Output, "错误") {
		t.Errorf("错误行 GBK 解码失败: %q", results[1].Output)
	}
}

func TestSaveFlow(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()

	out, err := s.Save()
	if err != nil {
		t.Fatalf("save 失败: %v（输出: %s）", err, out)
	}
	if !strings.Contains(out, "successfully") {
		t.Errorf("save 回显缺少成功标记: %q", out)
	}
	if !m.Saved() {
		t.Errorf("mock 未进入已保存状态（Y/默认文件名应答未生效）")
	}
}

func TestSniffNoAuth(t *testing.T) {
	m := newMock(t, "R1", "", "")
	info := Sniff(m.Port())
	if info.NeedsAuth {
		t.Errorf("无认证设备不应标记 NeedsAuth: %+v", info)
	}
	if info.Name != "R1" {
		t.Errorf("未从提示符解析出设备名: %+v", info)
	}
}

func TestSniffAuth(t *testing.T) {
	m := newMock(t, "SW1", "admin", "huawei@123")
	info := Sniff(m.Port())
	if !info.NeedsAuth {
		t.Errorf("认证设备应标记 NeedsAuth: %+v", info)
	}
}

func TestStripIACFraming(t *testing.T) {
	// IAC DO 终端类型 → 应回 WONT
	raw := []byte{'a', 'b', iac, do, 24, 'c'}
	data, reply, consumed := stripIAC(raw)
	if string(data) != "abc" {
		t.Errorf("IAC 剥离后数据错误: %q", data)
	}
	if len(reply) != 3 || reply[0] != iac || reply[1] != wont || reply[2] != 24 {
		t.Errorf("DO 应回 WONT: % x", reply)
	}
	if consumed != len(raw) {
		t.Errorf("consumed=%d 应为 %d", consumed, len(raw))
	}
	// 尾部不完整的 IAC（两字节）应保留
	raw2 := []byte{'x', iac, do}
	_, _, consumed2 := stripIAC(raw2)
	if consumed2 != 1 {
		t.Errorf("不完整 IAC 应只消费 1 字节，得到 %d", consumed2)
	}
}

// ---------- 真机行为适配 ----------

func newMockCfg(t *testing.T, cfg MockConfig) *MockServer {
	t.Helper()
	m := NewMockServer(cfg)
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// 真机常见行为：连接后控制台静默，收到回车才出现提示符。客户端应自动补发回车。
func TestConnectSilentConsole(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "SW1", Silent: true})

	start := time.Now()
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("静默控制台登录失败: %v", err)
	}
	defer s.Close()
	if time.Since(start) > 4*time.Second {
		t.Errorf("唤醒提示符耗时过长: %v", time.Since(start))
	}
	out, err := s.Exec("display version")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "Version 5.160") {
		t.Errorf("回显缺少版本行: %q", out)
	}
	if strings.Contains(out, "display version") {
		t.Errorf("命令回显未剥离: %q", out)
	}
	if info := Sniff(m.Port()); info.Name != "SW1" {
		t.Errorf("嗅探静默控制台应解析出设备名: %+v", info)
	}
}

func TestAuthRequiredWithoutPassword(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "SW1", User: "admin", Pass: "huawei@123"})

	start := time.Now()
	_, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err == nil || !strings.Contains(err.Error(), "username") {
		t.Fatalf("缺凭据应立即报明确的认证错误，得到: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("缺凭据不应空等到超时: %v", time.Since(start))
	}
}

func TestAuthWrongPassword(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "SW1", User: "admin", Pass: "huawei@123"})

	start := time.Now()
	_, err := Connect(Options{Port: m.Port(), Username: "admin", Password: "wrong", ReadTimeout: 8 * time.Second})
	if err == nil || !strings.Contains(err.Error(), "认证失败") {
		t.Fatalf("错误密码应报认证失败，得到: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("错误密码不应空等到超时: %v", time.Since(start))
	}
}

// 真机最常见的报错格式（Unrecognized command ... found at '^' position）必须被识别。
func TestPushStopsOnUnrecognizedCommand(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()

	lines := []string{"sysname NEWNAME", "dispaly", "ip address 10.1.1.1 24"}
	results, stopped := s.PushConfig(lines, true)
	if !stopped {
		t.Fatalf("打错的命令应触发 stop_on_error: %+v", results)
	}
	if len(results) != 2 || !results[1].IsError {
		t.Fatalf("应在第 2 行后停止且标记错误，得到 %+v", results)
	}
	if !strings.Contains(results[1].Output, "Unrecognized command") {
		t.Errorf("错误行回显异常: %q", results[1].Output)
	}
}

func TestExecAbortsOnInteractivePrompt(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}

	start := time.Now()
	_, err = s.Exec("reset-saved")
	s.Close()
	if !errors.Is(err, ErrNeedsInput) {
		t.Fatalf("确认框应立即返回 ErrNeedsInput，得到: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("确认框不应空等到超时: %v", time.Since(start))
	}

	// 下发中途遇到确认框：停止，且后续行不再下发
	s2, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("重连失败: %v", err)
	}
	defer s2.Close()
	start = time.Now()
	results, stopped := s2.PushConfig([]string{"sysname A", "reset-saved", "sysname B"}, true)
	if !stopped || len(results) != 2 || results[1].Err == "" {
		t.Fatalf("确认框处应停止下发: stopped=%v results=%+v", stopped, results)
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("确认框处停止不应空等到超时: %v", time.Since(start))
	}
}

// 下发 → 新连接读回（每次工具调用都是新会话，配置必须留在设备上）。
func TestPushThenReadback(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	lines := []string{"interface GigabitEthernet0/0/1", "ip address 10.1.1.1 24"}
	results, stopped := s.PushConfig(lines, true)
	s.Close()
	if stopped {
		t.Fatalf("正常配置不应停止: %+v", results)
	}

	s2, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("重连失败: %v", err)
	}
	defer s2.Close()
	out, err := s2.Exec("display current-configuration")
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	if !strings.Contains(out, "ip address 10.1.1.1 24") {
		t.Errorf("读回缺少已下发的配置: %q", out)
	}
	if strings.Contains(out, "<R1>") || strings.Contains(out, "display current-configuration") {
		t.Errorf("读回结果混入提示符或命令回显: %q", out)
	}
}

// 全新开机的 AR 路由器：给出命令行之前先问"是否停止 Auto-Config"。
// 客户端应答 y（唯一可行的选择）并把这件事记入 Notes；停止过之后不再询问。
func TestFirstBootAutoConfigOnConnect(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AR1", Silent: true, FirstBoot: true})

	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("首次登录失败: %v", err)
	}
	defer s.Close()
	if len(s.Notes()) != 1 || !strings.Contains(s.Notes()[0], "Auto-Config") {
		t.Errorf("应记录'已应答停止 Auto-Config': %v", s.Notes())
	}
	if s.Prompt() != "<AR1>" {
		t.Errorf("应答后应进入命令行: %q", s.Prompt())
	}
	out, err := s.Exec("display version")
	if err != nil || !strings.Contains(out, "Version 5.160") {
		t.Fatalf("应答后应能正常执行命令: %v %q", err, out)
	}

	// 停止过之后，再次连接不再提问、Notes 为空
	s2, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("再次登录失败: %v", err)
	}
	defer s2.Close()
	if len(s2.Notes()) != 0 || s2.Prompt() != "<AR1>" {
		t.Errorf("Auto-Config 已停止后不应再应答: notes=%v prompt=%q", s2.Notes(), s2.Prompt())
	}
	if info := Sniff(m.Port()); info.FirstBoot || info.Name != "AR1" {
		t.Errorf("停止后嗅探应解析出设备名: %+v", info)
	}
}

// 扫描先于连接遇到这句提问：由嗅探代答（否则提问一直挂在设备上，之后的连接拿不到命令行），
// 结果用 FirstBoot 标明；随后的连接不再需要应答。
func TestFirstBootAutoConfigOnSniff(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AR1", Silent: true, FirstBoot: true})

	if info := Sniff(m.Port()); !info.FirstBoot || info.Name != "AR1" {
		t.Errorf("嗅探应标出 FirstBoot 并在代答后解析出设备名: %+v", info)
	}
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("嗅探代答后登录失败: %v", err)
	}
	defer s.Close()
	if len(s.Notes()) != 0 || s.Prompt() != "<AR1>" {
		t.Errorf("嗅探已代答，连接时不应再应答: notes=%v prompt=%q", s.Notes(), s.Prompt())
	}
}

// 真机（eNSP 的 AR 路由器）上 CR 和 LF 各算一次回车，所以客户端的行结束只能是 CR。
// 发 CR+LF 时设备会多出一个提示符，使每条命令拿到的都是上一条的回显（2026-11-26 真机上踩到）。
func TestLineEndingBareCR(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AR1", Silent: true, Console: true})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()
	for i := 0; i < 3; i++ {
		out, err := s.Exec("display version")
		if err != nil {
			t.Fatalf("第 %d 次执行失败: %v", i+1, err)
		}
		if !strings.Contains(out, "Version 5.160") || strings.Contains(out, "VTY") || strings.Contains(out, "screen-length") {
			t.Errorf("第 %d 条命令应拿到自己的回显，实际: %q", i+1, out)
		}
	}
	if s.Prompt() != "<AR1>" {
		t.Errorf("提示符应为 <AR1>，实际 %q", s.Prompt())
	}
}

// AR 路由器的控制台不接受 screen-length 0 temporary，长输出会分页停在 ---- More ----。
// 客户端应自动发空格翻页，并把分页痕迹（标记行、擦除用的终端控制序列）清干净。
func TestPagingMore(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AR1", Silent: true, Console: true})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()
	out, err := s.Exec("display long")
	if err != nil {
		t.Fatalf("分页输出应自动翻页读完: %v", err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 60 {
		t.Fatalf("应读回 60 行，实际 %d 行: %q", len(lines), out)
	}
	for i, l := range lines {
		if want := "line " + strconv.Itoa(i+1); l != want {
			t.Errorf("第 %d 行应为 %q，实际 %q", i+1, want, l)
		}
	}
	if strings.Contains(out, "More") || strings.Contains(out, "\x1b") {
		t.Errorf("分页痕迹没有清干净: %q", out)
	}
}

// 真机：命令比终端一行的宽度长时，设备把回显折成多行（续行以空格开头）。
// 输出里不应残留任何回显，更不能因此把真正的输出行吃掉。
func TestLongCommandEchoWrapped(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "DHCP-Server2", Silent: true, Console: true})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()
	if _, stopped := s.PushConfig([]string{
		"sysname A-Very-Long-System-Name-For-Wrap-Testing",
		"interface GigabitEthernet0/0/0",
		"ip address 10.1.1.1 24",
	}, true); stopped {
		t.Fatal("下发不应停止")
	}
	// 提示符 42 个字符 + 这条命令 66 个字符，超过一行宽度（81），回显必然折行
	cmd := "display current-configuration | include sysname|interface|address"
	out, err := s.Exec(cmd)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	for _, want := range []string{"sysname A-Very-Long-System-Name-For-Wrap-Testing", "interface GigabitEthernet0/0/0", "ip address 10.1.1.1 24"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q: %q", want, out)
		}
	}
	for _, leftover := range []string{"display", "include"} {
		if strings.Contains(out, leftover) {
			t.Errorf("输出里残留了命令回显（含 %q）: %q", leftover, out)
		}
	}
}

// ---------- 确认框自动应答（answer_confirm） ----------

func TestPushConfigAllowConfirm(t *testing.T) {
	m := newMock(t, "AC1", "", "")

	// 默认不代答：遇到 [Y/N] 立即中止
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	results, stopped := s.PushConfig([]string{"confirm-cmd", "sysname X"}, true)
	s.Close()
	if !stopped || len(results) != 1 || results[0].Err == "" || results[0].Confirmed {
		t.Fatalf("默认不应代答确认框: stopped=%v results=%+v", stopped, results)
	}
	if m.Confirms() != 0 {
		t.Errorf("默认不应答 y，实际应答 %d 次", m.Confirms())
	}

	// 打开 AllowConfirm：自动答 y，后续行继续执行
	s2, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("重连失败: %v", err)
	}
	defer s2.Close()
	results, stopped = s2.PushConfigOpts([]string{"confirm-cmd", "sysname AC-NEW"}, PushOptions{StopOnError: true, AllowConfirm: true})
	if stopped || len(results) != 2 {
		t.Fatalf("允许代答后应继续执行: stopped=%v results=%+v", stopped, results)
	}
	if !results[0].Confirmed || !strings.Contains(results[0].ConfirmPrompt, "Continue?[Y/N]") {
		t.Errorf("第 1 行应标记已应答确认框: %+v", results[0])
	}
	if !strings.Contains(results[0].Output, "Warning: Modifying the country code") {
		t.Errorf("回显应保留确认框原文: %q", results[0].Output)
	}
	if results[1].IsError || results[1].Err != "" {
		t.Errorf("确认后的后续命令应正常执行: %+v", results[1])
	}
	if m.Confirms() != 1 {
		t.Errorf("mock 应收到 1 次 y，实际 %d", m.Confirms())
	}
}

func TestConfirmTwiceAndLimit(t *testing.T) {
	m := newMock(t, "AC1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()
	results, stopped := s.PushConfigOpts([]string{"confirm-twice"}, PushOptions{StopOnError: true, AllowConfirm: true})
	if stopped || len(results) != 1 || results[0].Err != "" || !results[0].Confirmed {
		t.Fatalf("连续两次确认应都能自动应答: stopped=%v results=%+v", stopped, results)
	}
	if m.Confirms() != 2 {
		t.Errorf("应应答 2 次，实际 %d", m.Confirms())
	}
	if !strings.Contains(results[0].Output, "confirmed twice") {
		t.Errorf("回显缺少确认后的输出: %q", results[0].Output)
	}

	// 超过上限（每条命令最多 3 次）：停止并报告确认框
	s2, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("重连失败: %v", err)
	}
	defer s2.Close()
	before := m.Confirms()
	results, stopped = s2.PushConfigOpts([]string{"confirm-many"}, PushOptions{StopOnError: true, AllowConfirm: true})
	if !stopped || len(results) != 1 || results[0].Err == "" {
		t.Fatalf("连续 5 次确认应在第 4 次中止: stopped=%v results=%+v", stopped, results)
	}
	if got := m.Confirms() - before; got != 3 {
		t.Errorf("最多自动应答 3 次，实际 %d 次", got)
	}
}

func TestConfirmSkipsThreeChoice(t *testing.T) {
	m := newMock(t, "AC1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()
	results, stopped := s.PushConfigOpts([]string{"confirm-ync"}, PushOptions{StopOnError: true, AllowConfirm: true})
	if !stopped || len(results) != 1 || results[0].Err == "" {
		t.Fatalf("[Y/N/C] 三选一不应代答: stopped=%v results=%+v", stopped, results)
	}
	if m.Confirms() != 0 {
		t.Errorf("三选一不应答 y，实际应答 %d 次", m.Confirms())
	}
}

func TestConfirmThenPaging(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AR1", Silent: true, Console: true})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer s.Close()
	results, stopped := s.PushConfigOpts([]string{"confirm-long"}, PushOptions{StopOnError: true, AllowConfirm: true})
	if stopped || len(results) != 1 || results[0].Err != "" || !results[0].Confirmed {
		t.Fatalf("确认后应能继续翻页读完: stopped=%v results=%+v", stopped, results)
	}
	out := results[0].Output
	if !strings.Contains(out, "line 1") || !strings.Contains(out, "line 60") {
		t.Errorf("确认后应读回完整 60 行输出: %q", out)
	}
	if strings.Contains(out, "More") || strings.Contains(out, "\x1b") {
		t.Errorf("分页痕迹没有清干净: %q", out)
	}
}

// ---------- 0.4.1：保存重试 / 视图处理 / 分页残留 ----------

func TestSaveWithRetryFromSystemView(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// 模拟控制台上次停在系统视图（视图跨连接保留）
	if _, err := s.Exec("system-view"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Prompt(), "[") {
		t.Fatalf("应处于系统视图，实际提示符 %q", s.Prompt())
	}
	so := s.SaveWithRetry(3, 10*time.Millisecond)
	if !so.Saved || !so.Verified || so.RetryCount != 0 || so.LastError != "" {
		t.Fatalf("系统视图下应先 return 再保存成功并确认到 vrpcfg.zip: %+v", so)
	}
	if !m.Saved() || s.Prompt() != "<R1>" {
		t.Errorf("保存后应回到用户视图且设备已保存: prompt=%q saved=%v", s.Prompt(), m.Saved())
	}
}

func TestSaveWithRetryBusy(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AC1", SaveBusyTimes: 2})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	so := s.SaveWithRetry(3, 10*time.Millisecond)
	if !so.Saved || !so.Verified || so.Busy || so.RetryCount != 2 {
		t.Fatalf("前两次 busy 后第 3 次应成功且 retryCount=2: %+v", so)
	}

	// 一直 busy：重试 3 次后返回 busy 状态与最后错误
	m2 := newMockCfg(t, MockConfig{Name: "AC2", SaveBusyTimes: 5})
	s2, err := Connect(Options{Port: m2.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	so2 := s2.SaveWithRetry(3, 5*time.Millisecond)
	if so2.Saved || !so2.Busy || so2.RetryCount != 2 || !strings.Contains(so2.LastError, "System is busy") {
		t.Fatalf("持续 busy 应返回 busy/retryCount=2/lastError: %+v", so2)
	}
	if m2.Saved() {
		t.Error("持续 busy 时不应真正保存")
	}
}

// AC6605 的保存确认文字是 (y/n)[n]，没有 Are you sure 前缀。
func TestSaveACConfirmStyle(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "AC1", ACSave: true})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	so := s.SaveWithRetry(1, 0)
	if !so.Saved || !m.Saved() {
		t.Fatalf("(y/n)[n] 确认框应被应答并保存成功: %+v", so)
	}
}

// 上次长输出停在 ---- More ----：新连接登录时应自动发 q 清理并拿到提示符。
func TestLoginCleansResidualMore(t *testing.T) {
	m := newMockCfg(t, MockConfig{Name: "SW1", StuckAtMore: true})
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("残留 More 时应自动清理并登录成功: %v", err)
	}
	defer s.Close()
	notes := strings.Join(s.Notes(), "|")
	if !strings.Contains(notes, "More") {
		t.Errorf("应在 notes 里说明清理了 More 分页: %v", s.Notes())
	}
	if out, err := s.Exec("display version"); err != nil || !strings.Contains(out, "Version 5.160") {
		t.Fatalf("清理后应能正常执行命令: %v %q", err, out)
	}
}

// 视图跨连接保留：停在系统视图/子视图时，PushConfig 应先 return 再 system-view。
func TestPushConfigFromSystemView(t *testing.T) {
	m := newMock(t, "R1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec("interface GigabitEthernet0/0/1"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Prompt(), "[") {
		t.Fatalf("应处于子视图，实际 %q", s.Prompt())
	}
	results, stopped := s.PushConfig([]string{"sysname NEW"}, true)
	if stopped || len(results) != 1 || results[0].IsError || results[0].Err != "" {
		t.Fatalf("从子视图下发时应先回到用户视图再进系统视图: stopped=%v results=%+v", stopped, results)
	}
	if s.Prompt() != "<NEW>" {
		t.Errorf("下发结束应回到用户视图，实际提示符 %q", s.Prompt())
	}
}

func TestConfirmThreeChoiceMessage(t *testing.T) {
	m := newMock(t, "AC1", "", "")
	s, err := Connect(Options{Port: m.Port(), ReadTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	results, stopped := s.PushConfigOpts([]string{"confirm-ync"}, PushOptions{StopOnError: true, AllowConfirm: true})
	if !stopped || len(results) != 1 || results[0].Err == "" {
		t.Fatalf("[Y/N/C] 应停止并报错: %+v", results)
	}
	if !strings.Contains(results[0].Err, "三选一") || !strings.Contains(results[0].Err, "人工处理") {
		t.Errorf("三选一确认框的错误信息应明确说明无法代答、请人工处理: %q", results[0].Err)
	}
}

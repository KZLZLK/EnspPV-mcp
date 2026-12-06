package envcheck

// 诊断逻辑的单元测试：只测"事实 → 结论"这一层，不依赖本机装了什么。

import (
	"encoding/json"
	"strings"
	"testing"
)

func findByID(fs []Finding, id string) *Finding {
	for i := range fs {
		if fs[i].ID == id {
			return &fs[i]
		}
	}
	return nil
}

// 一台完全正常的机器（按 2026-11-26 实测的本机环境构造）：5 项全 ok。
func TestBuildReportHealthy(t *testing.T) {
	s := sysInfo{
		EnspInstall: `C:\Program Files\Huawei\eNSP`, EnspVersion: "1.3.00.100",
		VBoxManage: `C:\Program Files\Oracle\VirtualBox\VBoxManage.exe`, VBoxVersion: "5.2.44",
		Images: []string{"AR_Base", "WLAN_AP_Base"}, ImagesKnown: true,
		EnspRunning: true, EnspRunningKnown: true,
	}
	r := buildReport(s, []int{2000, 2001})
	if len(r.Checks) != 5 {
		t.Fatalf("应有 5 项检查，得到 %d: %+v", len(r.Checks), r.Checks)
	}
	for _, f := range r.Checks {
		if f.Status != "ok" || f.Fix != "" {
			t.Errorf("正常机器上 %s 应为 ok 且无 fix: %+v", f.ID, f)
		}
	}
	if !strings.Contains(r.Note, "2 台设备在线") {
		t.Errorf("note 应说明有 2 台设备在线: %q", r.Note)
	}
}

func TestBuildReportFindings(t *testing.T) {
	base := sysInfo{
		EnspInstall: `C:\Program Files\Huawei\eNSP`, EnspVersion: "1.3.00.100",
		VBoxManage: `C:\Program Files\Oracle\VirtualBox\VBoxManage.exe`, VBoxVersion: "5.2.44",
		Images: []string{"AR_Base"}, ImagesKnown: true,
		EnspRunning: true, EnspRunningKnown: true,
	}
	cases := []struct {
		name   string
		tweak  func(*sysInfo)
		ports  []int
		id     string
		status string
		want   string // Title 里应包含的关键词
	}{
		{"VirtualBox 7.x 不兼容", func(s *sysInfo) { s.VBoxVersion = "7.1.4" }, nil, "vbox", "warn", "错误 40"},
		{"VirtualBox 6.x 不兼容", func(s *sysInfo) { s.VBoxVersion = "6.1.50" }, nil, "vbox", "warn", "错误 40"},
		{"VirtualBox 版本读不到", func(s *sysInfo) { s.VBoxVersion = ""; s.VBoxUnknown = true }, nil, "vbox", "warn", "读不到版本"},
		{"路由器镜像未注册", func(s *sysInfo) { s.Images = []string{"WLAN_AP_Base"} }, nil, "images", "warn", "错误 41"},
		{"镜像列表读不到（是未知，不是没有）", func(s *sysInfo) { s.Images, s.ImagesKnown = nil, false }, nil, "images", "info", "读不到"},
		{"有虚拟机监控程序", func(s *sysInfo) { s.Hypervisor = true }, nil, "hypervisor", "warn", "错误 40"},
		{"eNSP 没运行", func(s *sysInfo) { s.EnspRunning = false }, nil, "devices", "info", "没有在运行"},
		{"eNSP 是否在运行查不出来", func(s *sysInfo) { s.EnspRunning, s.EnspRunningKnown = false, false }, nil, "devices", "info", "无法确认"},
		{"eNSP 运行但没有设备开机", func(s *sysInfo) {}, nil, "devices", "info", "没有已开机的设备"},
		{"没装 eNSP", func(s *sysInfo) { s.EnspInstall, s.EnspVersion = "", "" }, nil, "ensp", "fail", "没有检测到 eNSP"},
		{"没装 VirtualBox", func(s *sysInfo) { s.VBoxManage = "" }, nil, "vbox", "fail", "没有检测到 VirtualBox"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := base
			c.tweak(&s)
			r := buildReport(s, c.ports)
			f := findByID(r.Checks, c.id)
			if f == nil {
				t.Fatalf("缺少 %s 检查项: %+v", c.id, r.Checks)
			}
			if f.Status != c.status || !strings.Contains(f.Title, c.want) {
				t.Fatalf("%s 应为 %s 且含 %q，得到 %+v", c.id, c.status, c.want, *f)
			}
			if f.Status != "ok" && f.Fix == "" {
				t.Errorf("非 ok 的结论必须告诉用户怎么办: %+v", *f)
			}
		})
	}

	// 进程查询受限（eNSP 是否在运行查不出来）但有设备在线：以端口为准，结论是 ok
	restricted := base
	restricted.EnspRunning, restricted.EnspRunningKnown = false, false
	if f := findByID(buildReport(restricted, []int{2000}).Checks, "devices"); f == nil || f.Status != "ok" {
		t.Errorf("有设备在线时应为 ok，得到 %+v", f)
	}

	// 装了 eNSP 才查运行状态；装了 VirtualBox 才查镜像注册
	s := base
	s.EnspInstall, s.EnspVersion = "", ""
	if findByID(buildReport(s, nil).Checks, "devices") != nil {
		t.Error("没装 eNSP 时不应有 devices 检查项")
	}
	s = base
	s.VBoxManage = ""
	if findByID(buildReport(s, nil).Checks, "images") != nil {
		t.Error("没装 VirtualBox 时不应有 images 检查项")
	}
}

// note 取"最该先处理"的一条：fail > warn > info。
func TestSummarizePriority(t *testing.T) {
	s := sysInfo{VBoxManage: "v", VBoxVersion: "7.0.0"} // 没装 eNSP + VBox 版本不对
	note := buildReport(s, nil).Note
	if !strings.HasPrefix(note, "环境有问题——没有检测到 eNSP") {
		t.Errorf("fail 应排在 warn 前面: %q", note)
	}

	s = sysInfo{EnspVersion: "1.3.00.100", VBoxManage: "v", VBoxVersion: "7.0.0"} // 版本不对 + 没运行
	note = buildReport(s, nil).Note
	if !strings.Contains(note, "不兼容") || strings.HasSuffix(note, "启动，等图标变绿") {
		t.Errorf("warn 应排在 info 前面: %q", note)
	}

	s = sysInfo{EnspVersion: "1.3.00.100", VBoxVersion: "5.2.44", VBoxManage: "v", Images: []string{"AR_Base"}, ImagesKnown: true, EnspRunningKnown: true}
	note = buildReport(s, nil).Note
	if !strings.Contains(note, "eNSP 没有在运行") || !strings.Contains(note, "下一步：") {
		t.Errorf("只剩 info 时应给出下一步操作: %q", note)
	}

	// 运行状态查不出来：不能说成"没在运行"（2026-11-26 真机上误报过）
	s.EnspRunningKnown = false
	note = buildReport(s, nil).Note
	if !strings.Contains(note, "无法确认") || strings.Contains(note, "没有在运行") || !strings.Contains(note, "下一步：") {
		t.Errorf("运行状态未知时应如实说无法确认并给出下一步: %q", note)
	}
}

// 输出形态：checks / consolePortsOpen 永远是数组（不能是 null），note 永远有值。
func TestReportJSONShape(t *testing.T) {
	b, err := json.Marshal(buildReport(sysInfo{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"checks", "consolePortsOpen"} {
		if _, ok := m[k].([]any); !ok {
			t.Errorf("%s 应输出为数组，实际: %v", k, m[k])
		}
	}
	if m["note"] == "" {
		t.Error("note 不应为空")
	}
}

func TestBaseImagesFromXML(t *testing.T) {
	sample := `<?xml version="1.0" encoding="UTF-8"?>
<VirtualBox xmlns="http://www.innotek.de/VirtualBox-settings" version="1.12-windows">
  <Global>
    <ExtraData/>
    <MachineRegistry>
      <MachineEntry uuid="{5aa4275f-3791-41f1-aa74-ffc1e93b01fb}" src="C:\Users\ZK\VirtualBox VMs\AR_Base\AR_Base.vbox"/>
      <MachineEntry uuid="{8778881a-f9bd-4ae0-bf40-f1ef8a0bdc56}" src="C:\Users\ZK\VirtualBox VMs\WLAN_AP_Base\WLAN_AP_Base.vbox"/>
    </MachineRegistry>
  </Global>
</VirtualBox>`
	got := baseImagesFromXML([]byte(sample))
	if len(got) != 2 || got[0] != "AR_Base" || got[1] != "WLAN_AP_Base" {
		t.Errorf("解析结果不对: %v", got)
	}

	if baseImagesFromXML([]byte("not xml")) != nil {
		t.Error("解析失败应返回 nil（未知）")
	}
	empty := baseImagesFromXML([]byte(`<VirtualBox><Global><MachineRegistry/></Global></VirtualBox>`))
	if empty == nil || len(empty) != 0 {
		t.Errorf("没有注册任何镜像时应返回空切片（已知、为空），得到 %v", empty)
	}
}

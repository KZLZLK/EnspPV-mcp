package topo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 型号表：应覆盖 eNSP 面板里的全部型号，且大部分有真实样本。
func TestModelTable(t *testing.T) {
	names := ModelNames()
	if len(names) < 46 {
		t.Fatalf("型号数应 >= 46，实际 %d", len(names))
	}
	samples := 0
	defaults := 0
	unknown := 0
	for _, m := range Models() {
		switch m.Source {
		case "sample":
			samples++
		case "default":
			defaults++
		case "unknown":
			unknown++
		}
		if m.Source != "unknown" && m.Name != "STA" && m.Name != "Cellphone" && m.Name != "Cloud" && m.Category != "CLIENT" && IfaceCount(m.Name) == 0 {
			t.Errorf("型号 %s 的接口数为 0", m.Name)
		}
	}
	if samples < 13 {
		t.Errorf("有真实样本的型号应 >= 13，实际 %d", samples)
	}
	if unknown != 0 {
		t.Errorf("所有型号都应有接口信息（来源可以是默认值），实际还有 %d 个未知", unknown)
	}
	if defaults > 10 {
		t.Errorf("默认值型号应只是少数（<= 10），实际 %d", defaults)
	}
	for _, want := range []string{"AR2220", "S5700", "S3700", "USG5500", "AC6005", "AP6050", "PC", "NE40E", "CE12800"} {
		if _, ok := LookupModel(want); !ok {
			t.Errorf("型号表缺少 %s", want)
		}
	}
}

func TestIfaceName(t *testing.T) {
	cases := []struct {
		model string
		index int
		want  string
	}{
		{"AR2220", 0, "GE0/0/0"},
		{"AR2220", 1, "GE0/0/1"},
		{"AR2220", 2, "GE0/0/2"},
		{"S5700", 0, "GE0/0/1"},
		{"S5700", 23, "GE0/0/24"},
		{"S3700", 0, "Ethernet0/0/1"},
		{"S3700", 21, "Ethernet0/0/22"},
		{"S3700", 22, "GE0/0/23"},
		{"PC", 0, "Ethernet0/0/1"},
	}
	for _, c := range cases {
		got, err := IfaceName(c.model, c.index)
		if err != nil || got != c.want {
			t.Errorf("%s[%d] = %q, %v；应为 %q", c.model, c.index, got, err, c.want)
		}
	}
	if _, err := IfaceName("AR2220", 3); err == nil {
		t.Error("越界序号应报错")
	}
	if _, err := IfaceName("NOPE", 0); err == nil {
		t.Error("未知型号应报错")
	}
}

// 生成 → 写回 → 重新解析，内容一致；console 端口按顺序分配，终端不占端口。
func TestGenerateRoundTrip(t *testing.T) {
	spec := Spec{Devices: []SpecDevice{
		{Name: "R1", Model: "AR2220"},
		{Name: "SW1", Model: "S5700"},
		{Name: "PC1", Model: "PC"},
		{Name: "FW1", Model: "USG5500"},
	}, Links: []SpecLink{
		{From: "R1", To: "SW1", FromIndex: 1, ToIndex: 0},
		{From: "SW1", To: "PC1", FromIndex: 1, ToIndex: 0},
		{From: "R1", To: "FW1", FromIndex: 2, ToIndex: 0},
	}}
	tp, err := Generate(spec)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	if tp.Devices[0].ComPort != 2000 || tp.Devices[1].ComPort != 2001 || tp.Devices[3].ComPort != 2002 {
		t.Errorf("console 端口分配不对: %d %d %d", tp.Devices[0].ComPort, tp.Devices[1].ComPort, tp.Devices[3].ComPort)
	}
	if tp.Devices[2].ComPort != 0 {
		t.Errorf("PC 不应占 console 端口，实际 %d", tp.Devices[2].ComPort)
	}
	if !strings.HasPrefix(tp.Devices[2].SysMAC, "54-89-98") {
		t.Errorf("终端 MAC 应为 54-89-98 开头，实际 %s", tp.Devices[2].SysMAC)
	}
	if !strings.Contains(tp.Devices[2].Settings, tp.Devices[2].SysMAC) {
		t.Errorf("终端 settings 里的 MAC 未同步: %q", tp.Devices[2].Settings)
	}

	data, err := Marshal(tp)
	if err != nil {
		t.Fatalf("写回失败: %v", err)
	}
	if !strings.HasPrefix(string(data), `<?xml version="1.0" encoding="UNICODE" ?>`) {
		t.Errorf("文件头不对: %.60q", data)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("重新解析失败: %v", err)
	}
	if len(back.Devices) != 4 || len(back.Links) != 3 {
		t.Fatalf("往返后数量不对: %d 台设备, %d 条连线", len(back.Devices), len(back.Links))
	}
	for i := range tp.Devices {
		if back.Devices[i].Name != tp.Devices[i].Name || back.Devices[i].Model != tp.Devices[i].Model ||
			back.Devices[i].ComPort != tp.Devices[i].ComPort || back.Devices[i].SysMAC != tp.Devices[i].SysMAC {
			t.Errorf("第 %d 台设备往返不一致: %+v vs %+v", i+1, tp.Devices[i], back.Devices[i])
		}
	}
	_, links := back.Summary()
	want := []LinkInfo{
		{From: "R1", FromIface: "GE0/0/1", To: "SW1", ToIface: "GE0/0/1"},
		{From: "SW1", FromIface: "GE0/0/2", To: "PC1", ToIface: "Ethernet0/0/1"},
		{From: "R1", FromIface: "GE0/0/2", To: "FW1", ToIface: "GE0/0/0"},
	}
	for i, w := range want {
		if links[i] != w {
			t.Errorf("第 %d 条连线应为 %+v，实际 %+v", i+1, w, links[i])
		}
	}
}

func TestGenerateRejects(t *testing.T) {
	cases := []struct {
		name string
		spec Spec
	}{
		{"没有设备", Spec{}},
		{"重名", Spec{Devices: []SpecDevice{{Name: "A", Model: "AR2220"}, {Name: "A", Model: "S5700"}}}},
		{"未知型号", Spec{Devices: []SpecDevice{{Name: "A", Model: "NOPE"}}}},
		{"连线指向不存在的设备", Spec{Devices: []SpecDevice{{Name: "A", Model: "AR2220"}}, Links: []SpecLink{{From: "A", To: "B"}}}},
		{"接口序号越界", Spec{Devices: []SpecDevice{{Name: "A", Model: "AR2220"}}, Links: []SpecLink{{From: "A", To: "A", FromIndex: 9, ToIndex: 0}}}},
	}
	for _, c := range cases {
		if _, err := Generate(c.spec); err == nil {
			t.Errorf("%s：应报错", c.name)
		}
	}
}

func TestDecodeGBK(t *testing.T) {
	// 模拟 eNSP 的写法：声明 UNICODE，实际 GBK
	raw := []byte("<?xml version=\"1.0\" encoding=\"UNICODE\" ?>\n<topo version=\"1.3.00.100\"><devices><dev id=\"1\" name=\"")
	gbkName, err := Encode("中文设备")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, gbkName...)
	raw = append(raw, []byte("\" model=\"PC\" com_port=\"0\"></dev></devices><lines/><shapes/><txttips/></topo>")...)
	tp, err := Parse(raw)
	if err != nil {
		t.Fatalf("GBK 解析失败: %v", err)
	}
	if tp.Devices[0].Name != "中文设备" {
		t.Errorf("中文设备名解析错误: %q", tp.Devices[0].Name)
	}
}

// 官方示例回归：解析 → 写回 → 再解析，语义一致。只在装了 eNSP 的机器上运行。
func TestExamplesRoundTrip(t *testing.T) {
	root := `C:\Program Files\Huawei\eNSP\examples`
	if _, err := os.Stat(root); err != nil {
		t.Skip("没有 eNSP 示例目录，跳过")
	}
	var files []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(strings.ToLower(p), ".topo") {
			files = append(files, p)
		}
		return nil
	})
	if len(files) == 0 {
		t.Skip("示例目录里没有 .topo 文件")
	}
	bad := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("%s 读取失败: %v", f, err)
		}
		tp, err := Parse(data)
		if err != nil {
			t.Errorf("%s 解析失败: %v", f, err)
			bad++
			continue
		}
		if len(tp.Devices) == 0 {
			t.Errorf("%s 没有解析出设备", f)
			bad++
			continue
		}
		out, err := Marshal(tp)
		if err != nil {
			t.Errorf("%s 写回失败: %v", f, err)
			bad++
			continue
		}
		back, err := Parse(out)
		if err != nil {
			t.Errorf("%s 写回后再解析失败: %v", f, err)
			bad++
			continue
		}
		if !sameTopo(tp, back) {
			t.Errorf("%s 往返后语义不一致", f)
			bad++
		}
	}
	t.Logf("官方示例 %d 个，失败 %d 个", len(files), bad)
}

func TestSummaryConfigMethodAndAPUnique(t *testing.T) {
	tp, err := Generate(Spec{Devices: []SpecDevice{
		{Name: "AC1", Model: "AC6605"},
		{Name: "AP1", Model: "AP6050"},
		{Name: "AP2", Model: "AP6050"},
		{Name: "STA1", Model: "STA"},
		{Name: "PC1", Model: "PC"},
		{Name: "AC9", Model: "AC6005"},
	}})
	if err != nil {
		t.Fatalf("含 STA 的拓扑应能生成: %v", err)
	}
	devs, _ := tp.Summary()
	by := map[string]DeviceInfo{}
	for _, d := range devs {
		by[d.Name] = d
	}
	if d := by["AC1"]; !d.Console || !d.CLI || d.ConfigVia != "cli" || d.GUIOnly {
		t.Errorf("AC1 应为命令行设备: %+v", d)
	}
	if d := by["AP1"]; !d.Console || d.ConfigVia != "ac" || d.GUIOnly || d.Hint == "" {
		t.Errorf("AP1 应由 AC 管理: %+v", d)
	}
	if d := by["STA1"]; d.Console || d.CLI || d.ConfigVia != "gui" || !d.GUIOnly || !strings.Contains(d.Hint, "双击") {
		t.Errorf("STA1 应标为 GUI-only 并提示双击配置: %+v", d)
	}
	if d := by["STA1"]; !strings.HasPrefix(d.MAC, "54-89-98-") || !strings.Contains(tp.Devices[3].Settings, d.MAC) {
		t.Errorf("STA1 的 MAC 应取自 settings 的 -simsta_mac: %+v", d)
	}
	if d := by["PC1"]; !d.GUIOnly || d.ConfigVia != "gui" || d.Hint == "" || !strings.HasPrefix(d.MAC, "54-89-98-") {
		t.Errorf("PC1 应标为 GUI-only 并带 MAC: %+v", d)
	}
	if d := by["AC9"]; d.ComPort == 0 || !d.Console {
		t.Errorf("AC9 应有 console 口: %+v", d)
	}

	// AP 的 apMac / apSN 按设备名唯一生成，不再沿用官方样例值
	ap1, ap2 := tp.Devices[1], tp.Devices[2]
	if ap1.Settings == ap2.Settings {
		t.Errorf("两台同型号 AP 的 settings 不应相同: %q", ap1.Settings)
	}
	for _, d := range []Device{ap1, ap2} {
		if strings.Contains(d.Settings, "00-E0-FC-72-14-40") || strings.Contains(d.Settings, "210235448310D2176025") {
			t.Errorf("%s 仍沿用样例 apMac/apSN: %q", d.Name, d.Settings)
		}
		if !strings.Contains(d.Settings, "-apMac "+strings.ToUpper(genMAC(d.Name, false))) {
			t.Errorf("%s 的 apMac 未按设备名生成: %q", d.Name, d.Settings)
		}
		if !strings.Contains(d.Settings, "-apSN "+genAPSN(d.Name)) {
			t.Errorf("%s 的 apSN 未按设备名生成: %q", d.Name, d.Settings)
		}
	}
	// BootMode 取自型号 Attrs（AC6005 为 0）
	if got := tp.Devices[5].BootMode; got != "0" {
		t.Errorf("AC6005 的 bootmode 应取自 Attrs 为 0，实际 %q", got)
	}
}

func sameTopo(a, b *Topo) bool {
	if len(a.Devices) != len(b.Devices) || len(a.Links) != len(b.Links) {
		return false
	}
	for i := range a.Devices {
		x, y := a.Devices[i], b.Devices[i]
		if x.ID != y.ID || x.Name != y.Name || x.Model != y.Model || x.ComPort != y.ComPort || x.SysMAC != y.SysMAC {
			return false
		}
	}
	for i := range a.Links {
		x, y := a.Links[i], b.Links[i]
		if x.SrcID != y.SrcID || x.DstID != y.DstID || len(x.Pairs) != len(y.Pairs) {
			return false
		}
		for j := range x.Pairs {
			if x.Pairs[j].SrcIndex != y.Pairs[j].SrcIndex || x.Pairs[j].DstIndex != y.Pairs[j].DstIndex {
				return false
			}
		}
	}
	return true
}

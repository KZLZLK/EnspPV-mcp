package export

import (
	"strings"
	"testing"

	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
)

func sampleTopo(t *testing.T) *topo.Topo {
	t.Helper()
	tp, err := topo.Generate(topo.Spec{
		Devices: []topo.SpecDevice{
			{Name: "R1", Model: "AR2220"},
			{Name: "SW1", Model: "S5700"},
			{Name: "PC1", Model: "PC"},
		},
		Links: []topo.SpecLink{
			{From: "R1", To: "SW1", FromIndex: 1, ToIndex: 0},
			{From: "SW1", To: "PC1", FromIndex: 1, ToIndex: 0},
		},
	})
	if err != nil {
		t.Fatalf("构造拓扑失败: %v", err)
	}
	return tp
}

func TestMermaid(t *testing.T) {
	out := Mermaid(sampleTopo(t))
	for _, want := range []string{
		"flowchart LR",
		`n0["R1<br/>AR2220<br/>console 2000"]`,
		`n1["SW1<br/>S5700<br/>console 2001"]`,
		`n2["PC1<br/>PC"]`,
		`n0 ---|"GE0/0/1 ↔ GE0/0/1"| n1`,
		`n1 ---|"GE0/0/2 ↔ Ethernet0/0/1"| n2`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Mermaid 输出缺少 %q\n---\n%s", want, out)
		}
	}
}

func TestCSV(t *testing.T) {
	devices, links := CSV(sampleTopo(t))
	if !strings.HasPrefix(devices, "\uFEFF") || !strings.HasPrefix(links, "\uFEFF") {
		t.Error("CSV 应带 UTF-8 BOM（Excel 打开中文不乱码）")
	}
	for _, want := range []string{"设备名称,型号,console端口,接口数,X,Y", "R1,AR2220,2000,3,", "PC1,PC,0,1,"} {
		if !strings.Contains(devices, want) {
			t.Errorf("设备表缺少 %q\n%s", want, devices)
		}
	}
	for _, want := range []string{"源设备,源接口,目标设备,目标接口", "R1,GE0/0/1,SW1,GE0/0/1", "SW1,GE0/0/2,PC1,Ethernet0/0/1"} {
		if !strings.Contains(links, want) {
			t.Errorf("连线表缺少 %q\n%s", want, links)
		}
	}
}

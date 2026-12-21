// Package export 把拓扑导出成 Mermaid 图与 CSV 表格（纯文本，不依赖外部程序）。
// 文件职责：把解析后的拓扑导出成 Mermaid 流程图或 CSV 表格（纯文本，不依赖外部程序）。
//
//   - Mermaid：flowchart LR 图，节点标注设备名/型号/console 端口，连线标注两端接口名；
//   - CSV：返回两份文本（设备表 + 连线表），都带 UTF-8 BOM，方便 Excel 直接打开不乱码。
package export

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"

	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
)

// Mermaid 生成 Mermaid 流程图文本。
func Mermaid(t *topo.Topo) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	id := map[string]string{}
	for i, d := range t.Devices {
		n := fmt.Sprintf("n%d", i)
		id[d.ID] = n
		label := d.Name
		if d.Model != "" {
			label += "<br/>" + d.Model
		}
		if d.ComPort > 0 {
			label += fmt.Sprintf("<br/>console %d", d.ComPort)
		}
		fmt.Fprintf(&b, "  %s[\"%s\"]\n", n, label)
	}
	_, links := t.Summary()
	for i, l := range links {
		from := id[l.From]
		to := id[l.To]
		if from == "" || to == "" {
			// 摘要里的 From/To 是设备名；用名字反查
			for _, d := range t.Devices {
				if d.Name == l.From {
					from = id[d.ID]
				}
				if d.Name == l.To {
					to = id[d.ID]
				}
			}
		}
		label := l.FromIface + " ↔ " + l.ToIface
		fmt.Fprintf(&b, "  %s ---|\"%s\"| %s\n", from, label, to)
		_ = i
	}
	return b.String()
}

// CSV 生成两份 CSV 文本（带 UTF-8 BOM，方便 Excel 直接打开）：设备表、连线表。
func CSV(t *topo.Topo) (devices string, links string) {
	var db bytes.Buffer
	db.WriteString("\uFEFF")
	w := csv.NewWriter(&db)
	_ = w.Write([]string{"设备名称", "型号", "console端口", "接口数", "X", "Y"})
	devs, ls := t.Summary()
	for _, d := range devs {
		_ = w.Write([]string{d.Name, d.Model, fmt.Sprint(d.ComPort), fmt.Sprint(d.IfaceCount), fmt.Sprintf("%.0f", d.X), fmt.Sprintf("%.0f", d.Y)})
	}
	w.Flush()

	var lb bytes.Buffer
	lb.WriteString("\uFEFF")
	w2 := csv.NewWriter(&lb)
	_ = w2.Write([]string{"源设备", "源接口", "目标设备", "目标接口"})
	for _, l := range ls {
		_ = w2.Write([]string{l.From, l.FromIface, l.To, l.ToIface})
	}
	w2.Flush()
	return db.String(), lb.String()
}

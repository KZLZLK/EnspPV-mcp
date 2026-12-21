// 文件职责：注册 4 个"拓扑类" MCP 工具。
//
// 工具清单：
//   - topo_models  列出支持的 47 个设备型号（分类、接口构成、console 口、来源）；
//   - topo_info    解析 .topo，返回设备/连线/guiOnly 终端（只读，不写注册表）；
//   - topo_create  按规格生成 .topo 文件（自动分配 console 端口、MAC、网格布局）；
//   - topo_export  导出 Mermaid 图或 CSV（设备表 + 连线表）。
//
// 安全约定：所有文件路径都必须先经过 env.sb（工作目录沙箱）校验，禁止读写 --workdir 之外的文件。
package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/YZKZK01/EnspPV-mcp/internal/export"
	"github.com/YZKZK01/EnspPV-mcp/internal/mcp"
	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
)

// registerTopoTools 注册拓扑类工具：topo_models / topo_info / topo_create / topo_export。
// 所有文件路径都限制在 --workdir 指定的工作目录内（默认 exe 目录）。
func registerTopoTools(r *mcp.Registry, env toolEnv) {
	// ---------- 工具 1：topo_models（型号表） ----------
	r.Register(&mcp.Tool{
		Name:        "topo_models",
		Description: "列出拓扑生成支持的全部设备型号：分类、接口构成（槽位/接口类型/名称/数量）、console 端口数、是否支持命令行（console）、结构来源（sample=真实样本 / inferred=按描述推断 / default=默认值）。生成拓扑前先查这个，选型号名。",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			// 接口条目：槽位编号、接口类型（Ethernet/Serial...）、接口名前缀（GE/Ethernet...）、数量。
			type ifaceItem struct {
				Slot  string `json:"slot"`
				Type  string `json:"type"`
				Name  string `json:"name"`
				Count int    `json:"count"`
			}
			// 型号条目：名称、分类、来源、是否有 console 口、接口总数与明细、官方描述。
			type item struct {
				Name       string      `json:"name"`
				Category   string      `json:"category"`
				Source     string      `json:"source"`
				Console    bool        `json:"console"`
				IfaceCount int         `json:"ifaceCount"`
				Ifaces     []ifaceItem `json:"ifaces,omitempty"`
				Desc       string      `json:"desc,omitempty"`
			}
			items := []item{}
			// 遍历型号表（Models 已按名字排序），把槽位结构展开成 ifaces 列表。
			for _, m := range topo.Models() {
				var ifaces []ifaceItem
				for _, sl := range m.Slots {
					for _, g := range sl.Ifaces {
						ifaces = append(ifaces, ifaceItem{Slot: sl.Number, Type: g.SZType, Name: g.Name, Count: g.Count})
					}
				}
				items = append(items, item{
					Name: m.Name, Category: m.Category, Source: m.Source,
					Console: m.Console == 1, IfaceCount: topo.IfaceCount(m.Name), Ifaces: ifaces, Desc: m.Desc,
				})
			}
			return mustJSON(map[string]any{
				"count": len(items), "models": items,
				"note": "生成拓扑时型号名照抄；source 不是 sample 的型号，接口结构是推断值；console=false 的型号（STA/PC/Laptop/Server 等终端）没有 CLI，只能在 eNSP 图形界面配置",
			})
		},
	})

	// ---------- 工具 2：topo_info（解析拓扑，只读） ----------
	r.Register(&mcp.Tool{
		Name:        "topo_info",
		Description: "读取并解析 .topo 拓扑文件（只读）：返回版本、设备清单（名称/型号/mac/console 端口/接口数/坐标，以及 console 是否有 console 口、cli 是否支持命令行、configVia=cli|gui|ac、guiOnly 是否只能图形界面配置、hint 操作提示）与连线清单（两端设备与接口名）。STA/PC 等终端 guiOnly=true 且带 MAC（取自 settings 的 -simsta_mac/-simpc_mac）：没有 CLI，需在 eNSP 里双击设备用图形界面配置（STA 要选 SSID 并输入密码连接）。想用拓扑名校正设备注册表（例如 AP 默认提示符 Huawei → AP1/AP2），调用 device_scan 并传 topo=该文件。路径必须在工作目录（--workdir）内。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "拓扑文件路径（相对工作目录或工作目录内的绝对路径）"},
			},
			"required": []string{"path"},
		},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			// 第 1 步：校验参数并从沙箱读取文件（越界路径会直接报错）。
			p, _ := argString(args, "path")
			if p == "" {
				return "缺少 path 参数", true
			}
			data, err := env.sb.ReadFile(p)
			if err != nil {
				return err.Error(), true
			}
			// 第 2 步：解析 GBK 编码的 .topo 文件，生成设备/连线摘要。
			tp, err := topo.Parse(data)
			if err != nil {
				return "解析失败：" + err.Error(), true
			}
			devs, links := tp.Summary()
			// 第 3 步：挑出无 console 口的终端（STA/PC 等），单独列在 guiOnly 并给出操作提示。
			gui := []topo.DeviceInfo{}
			names := []string{}
			for _, d := range devs {
				if d.GUIOnly {
					gui = append(gui, d)
					names = append(names, d.Name)
				}
			}
			out := map[string]any{
				"path": p, "version": tp.Version,
				"deviceCount": len(devs), "linkCount": len(links),
				"devices": devs, "links": links,
			}
			if len(gui) > 0 {
				out["guiOnly"] = gui
				out["note"] = fmt.Sprintf("有 %d 台设备没有 console 口（%s）：MCP 无法通过命令行配置，需在 eNSP 里双击设备用图形界面操作；如需用拓扑里的设备名校正注册表（如把 AP 的默认名 Huawei 改成 AP1/AP2），调用 device_scan 并传 topo=%q", len(gui), strings.Join(names, "、"), p)
			}
			return mustJSON(out)
		},
	})

	// ---------- 工具 3：topo_create（生成拓扑文件） ----------
	r.Register(&mcp.Tool{
		Name:        "topo_create",
		Description: "按规格生成 .topo 拓扑文件：spec 给设备（名称+型号，可选坐标/槽位）与连线（两端设备名 + 接口序号，序号从 0 开始按接口顺序数）。自动分配 console 端口、生成设备 ID/MAC、网格布局。out 是输出文件（工作目录内），默认不覆盖。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"spec": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"version": map[string]any{"type": "string", "description": "拓扑版本，默认 1.3.00.100"},
						"devices": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "设备列表：{name, model, x?, y?, slots?}"},
						"links":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "连线列表：{from, to, fromIndex, toIndex}"},
					},
				},
				"specFile":  map[string]any{"type": "string", "description": "也可以把 spec 写在工作目录的 JSON 文件里"},
				"out":       map[string]any{"type": "string", "description": "输出 .topo 路径（工作目录内）"},
				"overwrite": map[string]any{"type": "boolean", "description": "允许覆盖已存在的文件，默认 false"},
			},
			"required": []string{"out"},
		},
		Annotations: &mcp.Annotations{Destructive: true},
		Handler: func(args map[string]any) (string, bool) {
			// 第 1 步：检查输出路径参数。
			out, _ := argString(args, "out")
			if out == "" {
				return "缺少 out 参数", true
			}
			// 第 2 步：读取 spec —— 可以直接给 spec 对象，也可以给工作目录里的 specFile JSON 文件。
			var spec topo.Spec
			if v, ok := args["spec"]; ok {
				if err := decodeInto(v, &spec); err != nil {
					return "spec 解析失败：" + err.Error(), true
				}
			} else if f, ok := argString(args, "specFile"); ok && f != "" {
				data, err := env.sb.ReadFile(f)
				if err != nil {
					return err.Error(), true
				}
				if err := json.Unmarshal(data, &spec); err != nil {
					return "specFile 解析失败：" + err.Error(), true
				}
			} else {
				return "请给 spec（对象）或 specFile（工作目录里的 JSON 文件）", true
			}
			// 第 3 步：生成拓扑结构 → 编码成 GBK 字节 → 通过沙箱写入（默认不覆盖）。
			tp, err := topo.Generate(spec)
			if err != nil {
				return "生成失败：" + err.Error(), true
			}
			data, err := topo.Marshal(tp)
			if err != nil {
				return "写回失败：" + err.Error(), true
			}
			if err := env.sb.WriteFile(out, data, argBool(args, "overwrite", false)); err != nil {
				return err.Error(), true
			}
			// 第 4 步：对来源不是真实样本（sample）的型号给出警告，提醒用户在 eNSP 里核对接口。
			warns := []string{}
			seen := map[string]bool{}
			for _, d := range tp.Devices {
				if seen[d.Model] {
					continue
				}
				seen[d.Model] = true
				if m, ok := topo.LookupModel(d.Model); ok && m.Source != "sample" {
					warns = append(warns, fmt.Sprintf("型号 %s 的接口结构来源是 %s（不是真实样本），请在 eNSP 里打开确认", d.Model, m.Source))
				}
			}
			// 第 5 步：返回生成结果摘要（设备/连线清单 + 可选警告）。
			devs, links := tp.Summary()
			out2 := map[string]any{"path": out, "deviceCount": len(devs), "linkCount": len(links), "devices": devs, "links": links}
			if len(warns) > 0 {
				out2["warnings"] = warns
			}
			return mustJSON(out2)
		},
	})

	// ---------- 工具 4：topo_export（导出 Mermaid / CSV） ----------
	r.Register(&mcp.Tool{
		Name:        "topo_export",
		Description: "把 .topo 导出成 Mermaid 拓扑图或 CSV 表格（设备表 + 连线表）。不写 out 时直接返回文本；写 out 时保存到工作目录：format=mermaid 写到 out，format=csv 写设备表到 out、连线表到 <out去扩展名>-links.csv，format=both 写 <out去扩展名>.mmd、<out去扩展名>-devices.csv、<out去扩展名>-links.csv（三个文件互不覆盖）。CSV 带 BOM，Excel 打开中文不乱码。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":      map[string]any{"type": "string", "description": "拓扑文件路径（工作目录内）"},
				"format":    map[string]any{"type": "string", "enum": []string{"mermaid", "csv", "both"}, "description": "导出格式，默认 both"},
				"out":       map[string]any{"type": "string", "description": "保存路径（工作目录内，可省略：省略时直接返回文本）"},
				"overwrite": map[string]any{"type": "boolean", "description": "允许覆盖已存在的文件，默认 false"},
			},
			"required": []string{"path"},
		},
		Annotations: &mcp.Annotations{},
		Handler: func(args map[string]any) (string, bool) {
			// 第 1 步：校验参数（path 必填，format 只支持 mermaid/csv/both）。
			p, _ := argString(args, "path")
			if p == "" {
				return "缺少 path 参数", true
			}
			format, _ := argString(args, "format")
			if format == "" {
				format = "both"
			}
			if format != "mermaid" && format != "csv" && format != "both" {
				return "format 只支持 mermaid / csv / both", true
			}
			// 第 2 步：从沙箱读入并解析拓扑。
			data, err := env.sb.ReadFile(p)
			if err != nil {
				return err.Error(), true
			}
			tp, err := topo.Parse(data)
			if err != nil {
				return "解析失败：" + err.Error(), true
			}
			overwrite := argBool(args, "overwrite", false)
			out, _ := argString(args, "out")

			// 第 3 步：没给 out 时直接把导出文本放进 JSON 返回（不写文件）。
			if out == "" {
				res := map[string]any{"path": p}
				if format == "mermaid" || format == "both" {
					res["mermaid"] = export.Mermaid(tp)
				}
				if format == "csv" || format == "both" {
					d, l := export.CSV(tp)
					res["devicesCsv"] = d
					res["linksCsv"] = l
				}
				return mustJSON(res)
			}

			// 第 4 步：给了 out 时写文件。base 是去掉扩展名后的路径前缀。
			base := strings.TrimSuffix(out, filepath.Ext(out))
			write := func(path string, content []byte) error {
				if err := env.sb.WriteFile(path, content, overwrite); err != nil {
					return fmt.Errorf("写入 %s 失败：%w", path, err)
				}
				return nil
			}
			files := []string{}
			switch format {
			case "mermaid":
				// 只导出 Mermaid：直接写 out。
				if err := write(out, []byte(export.Mermaid(tp))); err != nil {
					return err.Error(), true
				}
				files = append(files, out)
			case "csv":
				// 只导出 CSV：设备表写 out，连线表写 <base>-links.csv。
				d, l := export.CSV(tp)
				if err := write(out, []byte(d)); err != nil {
					return err.Error(), true
				}
				linkPath := base + "-links.csv"
				if err := write(linkPath, []byte(l)); err != nil {
					return err.Error(), true
				}
				files = append(files, out, linkPath)
			case "both":
				// 三种内容写三个互不相同的路径，避免互相覆盖：
				// Mermaid → <base>.mmd；设备表 → <base>-devices.csv；连线表 → <base>-links.csv。
				mermaidPath := base + ".mmd"
				devPath := base + "-devices.csv"
				linkPath := base + "-links.csv"
				d, l := export.CSV(tp)
				if err := write(mermaidPath, []byte(export.Mermaid(tp))); err != nil {
					return err.Error(), true
				}
				if err := write(devPath, []byte(d)); err != nil {
					return err.Error(), true
				}
				if err := write(linkPath, []byte(l)); err != nil {
					return err.Error(), true
				}
				files = append(files, mermaidPath, devPath, linkPath)
			}
			return mustJSON(map[string]any{"path": p, "files": files})
		},
	})
}

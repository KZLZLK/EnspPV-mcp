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
	r.Register(&mcp.Tool{
		Name:        "topo_models",
		Description: "列出拓扑生成支持的全部设备型号：分类、接口构成、console 端口数、结构来源（sample=真实样本 / inferred=按描述推断 / default=默认值）。生成拓扑前先查这个，选型号名。",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			type item struct {
				Name       string `json:"name"`
				Category   string `json:"category"`
				Source     string `json:"source"`
				Console    bool   `json:"console"`
				IfaceCount int    `json:"ifaceCount"`
				Desc       string `json:"desc,omitempty"`
			}
			items := []item{}
			for _, m := range topo.Models() {
				items = append(items, item{
					Name: m.Name, Category: m.Category, Source: m.Source,
					Console: m.Console == 1, IfaceCount: topo.IfaceCount(m.Name), Desc: m.Desc,
				})
			}
			return mustJSON(map[string]any{
				"count": len(items), "models": items,
				"note": "生成拓扑时型号名照抄；source 不是 sample 的型号，接口结构是推断值",
			})
		},
	})

	r.Register(&mcp.Tool{
		Name:        "topo_info",
		Description: "读取并解析 .topo 拓扑文件（只读）：返回版本、设备清单（名称/型号/console 端口/接口数/坐标）与连线清单（两端设备与接口名）。路径必须在工作目录（--workdir）内。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "拓扑文件路径（相对工作目录或工作目录内的绝对路径）"},
			},
			"required": []string{"path"},
		},
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
			p, _ := argString(args, "path")
			if p == "" {
				return "缺少 path 参数", true
			}
			data, err := env.sb.ReadFile(p)
			if err != nil {
				return err.Error(), true
			}
			tp, err := topo.Parse(data)
			if err != nil {
				return "解析失败：" + err.Error(), true
			}
			devs, links := tp.Summary()
			return mustJSON(map[string]any{
				"path": p, "version": tp.Version,
				"deviceCount": len(devs), "linkCount": len(links),
				"devices": devs, "links": links,
			})
		},
	})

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
			out, _ := argString(args, "out")
			if out == "" {
				return "缺少 out 参数", true
			}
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
			devs, links := tp.Summary()
			out2 := map[string]any{"path": out, "deviceCount": len(devs), "linkCount": len(links), "devices": devs, "links": links}
			if len(warns) > 0 {
				out2["warnings"] = warns
			}
			return mustJSON(out2)
		},
	})

	r.Register(&mcp.Tool{
		Name:        "topo_export",
		Description: "把 .topo 导出成 Mermaid 拓扑图或 CSV 表格（设备表 + 连线表）。不写 out 时直接返回文本；写 out 时保存到工作目录。CSV 带 BOM，Excel 打开中文不乱码。",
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
		Annotations: &mcp.Annotations{ReadOnly: true, Idempotent: true},
		Handler: func(args map[string]any) (string, bool) {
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

			files := []string{}
			if format == "mermaid" || format == "both" {
				if err := env.sb.WriteFile(out, []byte(export.Mermaid(tp)), overwrite); err != nil {
					return err.Error(), true
				}
				files = append(files, out)
			}
			if format == "csv" || format == "both" {
				d, l := export.CSV(tp)
				devPath := out
				linkPath := strings.TrimSuffix(out, filepath.Ext(out)) + "-links.csv"
				if err := env.sb.WriteFile(devPath, []byte(d), overwrite); err != nil {
					return err.Error(), true
				}
				if err := env.sb.WriteFile(linkPath, []byte(l), overwrite); err != nil {
					return err.Error(), true
				}
				files = append(files, devPath, linkPath)
			}
			return mustJSON(map[string]any{"path": p, "files": files})
		},
	})
}

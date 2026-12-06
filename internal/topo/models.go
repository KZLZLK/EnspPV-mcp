// Package topo 负责 eNSP 拓扑文件（.topo）的解析与生成。
//
// 格式事实（来自 eNSP 1.3.00 的真实文件）：
//   - XML；文件头声明 encoding="UNICODE"，但实际字节是 GBK，行结束是 CRLF
//   - 设备：<dev id name poe model settings system_mac com_port bootmode cx cy edit_left edit_top>
//     内部按 <slot number isMainBoard> 列出 <interface sztype interfacename count>
//   - 连线：<line srcDeviceID destDeviceID><interfacePair lineName srcIndex tarIndex .../>
//     其中序号是"该设备第几个接口"，从 0 开始按槽位顺序数
//   - 型号表在 models_gen.go（由 dev/gen-models.mjs 从 eNSP 自身的数据生成）
package topo

import "sort"

// ModelInfo 描述一个设备型号（生成拓扑时用）。
type ModelInfo struct {
	Name       string
	Category   string // AR / LSW / WLAN / FW / CLIENT / OTHER
	Source     string // sample（真实样本）/ inferred（按接口描述推断）/ default（默认值）/ unknown
	IfaceStart int    // 接口序号起点：路由器从 0、交换机从 1
	Console    int    // 1 = 带 console 端口
	Desc       string
	Slots      []SlotSpec
	Attrs      string // 设备固定属性（原样拼进 <dev ...>）
	Settings   string // 终端类设备的默认 settings
}

// SlotSpec 是型号的一个槽位。
type SlotSpec struct {
	Number      string
	IsMainBoard int
	Ifaces      []IfaceSpec
}

// IfaceSpec 是槽位里的一组接口。
type IfaceSpec struct {
	SZType string // Ethernet / Serial ...
	Name   string // GE / Ethernet / Serial
	Count  int
}

// LookupModel 查型号表。
func LookupModel(name string) (ModelInfo, bool) {
	m, ok := modelTable[name]
	return m, ok
}

// Models 返回全部型号（按名字排序）。
func Models() []ModelInfo {
	names := ModelNames()
	out := make([]ModelInfo, 0, len(names))
	for _, n := range names {
		out = append(out, modelTable[n])
	}
	return out
}

// ModelNames 返回全部型号名（排序）。
func ModelNames() []string {
	names := make([]string, 0, len(modelTable))
	for n := range modelTable {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

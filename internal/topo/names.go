// 文件职责：接口序号 ↔ 接口名的换算。
//
// .topo 连线里记录的是"该设备第几个接口"（从 0 开始的序号），而配置里需要的是
// 接口名（如 GE0/0/1、Ethernet0/0/1）。换算规则由型号表的槽位顺序与 IfaceStart 决定：
//   - 路由器从 0 开始编号，交换机从 1 开始；
//   - 同一槽位里多个接口组的编号连续（如 S3700：22 个 Ethernet 后接 GE 从 23 开始）。
package topo

import "fmt"

// IfaceName 把"该设备第几个接口"换算成接口名（如 GE0/0/1）。
// 规则：按槽位与接口组的顺序数序号；同名接口（GE/Ethernet/Serial）的编号连续；
// 起点由型号决定（路由器从 0、交换机从 1，见型号表的 IfaceStart）。
func IfaceName(model string, index int) (string, error) {
	m, ok := LookupModel(model)
	if !ok {
		return "", fmt.Errorf("未知型号 %q（可用 topo_models 查看支持的型号）", model)
	}
	return ifaceNameIn(m.Slots, m.IfaceStart, model, index)
}

func ifaceNameIn(slots []SlotSpec, start int, model string, index int) (string, error) {
	if index < 0 {
		return "", fmt.Errorf("接口序号不能为负: %d", index)
	}
	pos := 0
	num := start // 编号跨接口组连续：如 S3700 先 22 个 Ethernet（1–22），GE 从 23 接着编
	for _, s := range slots {
		for _, g := range s.Ifaces {
			for i := 0; i < g.Count; i++ {
				if pos == index {
					return fmt.Sprintf("%s0/0/%d", g.Name, num), nil
				}
				pos++
				num++
			}
		}
	}
	return "", fmt.Errorf("接口序号 %d 超出型号 %s 的范围（共 %d 个接口）", index, model, pos)
}

// IfaceCount 返回型号的接口总数（按型号表；没有接口信息时返回 0）。
func IfaceCount(model string) int {
	m, ok := LookupModel(model)
	if !ok {
		return 0
	}
	return ifaceCountIn(m.Slots)
}

func ifaceCountIn(slots []SlotSpec) int {
	n := 0
	for _, s := range slots {
		for _, g := range s.Ifaces {
			n += g.Count
		}
	}
	return n
}

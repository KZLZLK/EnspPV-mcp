// Package tasks 生成常见实验的配置草案与内置拓扑模板（纯文本，不碰设备）。
// 文件职责：常见实验配置草案生成（VLAN / DHCP / OSPF / VRRP / 静态路由）与内置拓扑模板。
//
// 本包是纯文本生成器：不连接设备、不读写文件、不依赖网络；生成的草案由工具层返回给 AI 审阅，
// 再由 AI 决定是否通过 device_push_config 下发。所有函数都只做字符串拼接，便于单元测试。
package tasks

import (
	"fmt"
	"strings"

	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
)

// VLAN 生成 VLAN 与接入口配置草案。
func VLAN(id int, desc string, accessPorts []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "vlan %d\n", id)
	if desc != "" {
		fmt.Fprintf(&b, " description %s\n", desc)
	}
	b.WriteString("quit\n")
	for _, p := range accessPorts {
		fmt.Fprintf(&b, "interface %s\n port link-type access\n port default vlan %d\nquit\n", p, id)
	}
	return b.String()
}

// DHCPInterfaceParams 是"接口地址池"的参数。
type DHCPInterfaceParams struct {
	Iface      string   // 例：GigabitEthernet0/0/1
	IP         string   // 例：192.168.2.1
	Mask       string   // 例：255.255.255.0
	DNS        string   // 例：114.114.114.114
	Excluded   []string // 例：["192.168.2.10","192.168.2.20"]（起止，两个一组）
	StaticIP   string   // 固定分配的地址（可空）
	StaticMAC  string   // 固定分配的 MAC（可空，HH-HH-HH 形式）
	LeaseHours int      // 0 = 不写租期
}

// DHCPInterface 生成"接口方式"DHCP 配置草案。
func DHCPInterface(p DHCPInterfaceParams) string {
	var b strings.Builder
	b.WriteString("dhcp enable\n")
	fmt.Fprintf(&b, "interface %s\n", p.Iface)
	fmt.Fprintf(&b, " ip address %s %s\n", p.IP, p.Mask)
	b.WriteString(" dhcp select interface\n")
	if p.DNS != "" {
		fmt.Fprintf(&b, " dhcp server dns-list %s\n", p.DNS)
	}
	if len(p.Excluded) >= 2 {
		fmt.Fprintf(&b, " dhcp server excluded-ip-address %s %s\n", p.Excluded[0], p.Excluded[1])
	}
	if p.StaticIP != "" && p.StaticMAC != "" {
		fmt.Fprintf(&b, " dhcp server static-bind ip-address %s mac-address %s\n", p.StaticIP, p.StaticMAC)
	}
	if p.LeaseHours > 0 {
		fmt.Fprintf(&b, " dhcp server lease day 0 hour %d minute 0\n", p.LeaseHours)
	}
	b.WriteString("quit\n")
	return b.String()
}

// DHCPGlobalParams 是"全局地址池"的参数。
type DHCPGlobalParams struct {
	Pool        string   // 地址池名
	Network     string   // 例：192.168.3.0
	Mask        string   // 例：255.255.255.0
	Gateway     string   // 例：192.168.3.1
	DNS         string   // 例：114.114.114.114
	Excluded    []string // 起止地址（两个一组）
	LeaseHours  int      // 0 = 不写租期
	ServerIface string   // 在这台设备的哪个接口上启用全局池（例：GigabitEthernet0/0/0）
}

// DHCPGlobal 生成"全局地址池"DHCP 配置草案。
func DHCPGlobal(p DHCPGlobalParams) string {
	var b strings.Builder
	b.WriteString("dhcp enable\n")
	fmt.Fprintf(&b, "ip pool %s\n", p.Pool)
	if p.Gateway != "" {
		fmt.Fprintf(&b, " gateway-list %s\n", p.Gateway)
	}
	fmt.Fprintf(&b, " network %s mask %s\n", p.Network, p.Mask)
	if p.DNS != "" {
		fmt.Fprintf(&b, " dns-list %s\n", p.DNS)
	}
	if len(p.Excluded) >= 2 {
		fmt.Fprintf(&b, " excluded-ip-address %s %s\n", p.Excluded[0], p.Excluded[1])
	}
	if p.LeaseHours > 0 {
		fmt.Fprintf(&b, " lease day 0 hour %d minute 0\n", p.LeaseHours)
	}
	b.WriteString("quit\n")
	if p.ServerIface != "" {
		fmt.Fprintf(&b, "interface %s\n dhcp select global\nquit\n", p.ServerIface)
	}
	return b.String()
}

// DHCPRelay 生成 DHCP 中继配置草案。
func DHCPRelay(iface, serverIP string) string {
	return fmt.Sprintf("dhcp enable\ninterface %s\n dhcp select relay\n dhcp relay server-ip %s\nquit\n", iface, serverIP)
}

// OSPFParams 是 OSPF 参数。
type OSPFParams struct {
	ProcessID int
	RouterID  string   // 可空
	Area      string   // 例：0.0.0.0
	Networks  []string // 每项形如 "192.168.1.0 0.0.0.255"
}

// OSPF 生成 OSPF 配置草案。
func OSPF(p OSPFParams) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ospf %d\n", p.ProcessID)
	if p.RouterID != "" {
		fmt.Fprintf(&b, " router-id %s\n", p.RouterID)
	}
	fmt.Fprintf(&b, " area %s\n", p.Area)
	for _, n := range p.Networks {
		fmt.Fprintf(&b, "  network %s\n", n)
	}
	b.WriteString(" quit\nquit\n")
	return b.String()
}

// VRRPParams 是 VRRP 参数。
type VRRPParams struct {
	Iface    string
	VRID     int
	VIP      string
	Priority int // 0 = 不写
	Preempt  bool
}

// VRRP 生成 VRRP 配置草案。
func VRRP(p VRRPParams) string {
	var b strings.Builder
	fmt.Fprintf(&b, "interface %s\n", p.Iface)
	fmt.Fprintf(&b, " vrrp vrid %d virtual-ip %s\n", p.VRID, p.VIP)
	if p.Priority > 0 {
		fmt.Fprintf(&b, " vrrp vrid %d priority %d\n", p.VRID, p.Priority)
	}
	if p.Preempt {
		fmt.Fprintf(&b, " vrrp vrid %d preempt-mode timer delay 20\n", p.VRID)
	}
	b.WriteString("quit\n")
	return b.String()
}

// Route 是一条静态路由。
type Route struct {
	Dest    string // 例：192.168.2.0
	Mask    string // 例：255.255.255.0
	NextHop string // 例：192.168.1.1
}

// StaticRoutes 生成静态路由配置草案。
func StaticRoutes(routes []Route) string {
	var b strings.Builder
	for _, r := range routes {
		fmt.Fprintf(&b, "ip route-static %s %s %s\n", r.Dest, r.Mask, r.NextHop)
	}
	return b.String()
}

// CampusStandard 返回一套 13 台设备的校园网标准拓扑（2 路由器 + 4 交换机 + 6 PC + 1 服务器）。
// 结构：R1/R2 为出口，SW1/SW2 为核心，SW3/SW4 为接入，PC 与服务器接在接入交换机上。
func CampusStandard() topo.Spec {
	devices := []topo.SpecDevice{
		{Name: "R1", Model: "AR2220"},
		{Name: "R2", Model: "AR2220"},
		{Name: "SW1", Model: "S5700"},
		{Name: "SW2", Model: "S5700"},
		{Name: "SW3", Model: "S5700"},
		{Name: "SW4", Model: "S5700"},
		{Name: "PC1", Model: "PC"},
		{Name: "PC2", Model: "PC"},
		{Name: "PC3", Model: "PC"},
		{Name: "PC4", Model: "PC"},
		{Name: "PC5", Model: "PC"},
		{Name: "PC6", Model: "PC"},
		{Name: "Server1", Model: "Server"},
	}
	links := []topo.SpecLink{
		{From: "R1", To: "SW1", FromIndex: 0, ToIndex: 0},
		{From: "R2", To: "SW2", FromIndex: 0, ToIndex: 0},
		{From: "SW1", To: "SW2", FromIndex: 1, ToIndex: 1},
		{From: "SW1", To: "SW3", FromIndex: 2, ToIndex: 0},
		{From: "SW2", To: "SW4", FromIndex: 2, ToIndex: 0},
		{From: "SW3", To: "PC1", FromIndex: 1, ToIndex: 0},
		{From: "SW3", To: "PC2", FromIndex: 2, ToIndex: 0},
		{From: "SW3", To: "PC3", FromIndex: 3, ToIndex: 0},
		{From: "SW4", To: "PC4", FromIndex: 1, ToIndex: 0},
		{From: "SW4", To: "PC5", FromIndex: 2, ToIndex: 0},
		{From: "SW4", To: "PC6", FromIndex: 3, ToIndex: 0},
		{From: "SW4", To: "Server1", FromIndex: 4, ToIndex: 0},
	}
	return topo.Spec{Devices: devices, Links: links}
}

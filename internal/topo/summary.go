// 文件职责：把解析后的 Topo 转成"给人看"的摘要（设备清单 + 连线清单）。
//
// 每个设备摘要（DeviceInfo）除了名称/型号/端口/坐标，还会计算配置方式：
//   - configVia="cli"：路由器/交换机/AC 等，可通过 MCP 命令行配置；
//   - configVia="ac" ：AP，由 AC 上线管理（MAC 认证），一般无需直接 CLI 配置；
//   - configVia="gui"：STA/PC/Laptop/Server/MCS 等无 console 终端，GUIOnly=true，
//     必须由用户在 eNSP 里双击设备用图形界面配置（hint 给出具体提示，MAC 取自 settings）。
package topo

import (
	"fmt"
	"strings"
)

// DeviceInfo 是给人看的设备摘要。
type DeviceInfo struct {
	Name       string  `json:"name"`
	Model      string  `json:"model"`
	MAC        string  `json:"mac,omitempty"` // 终端/设备的 MAC（终端取自 settings 里的 -simsta_mac/-simpc_mac，其余取 system_mac）
	ComPort    int     `json:"comPort"`
	Console    bool    `json:"console"`   // 是否有 console 口（能通过 MCP 的 telnet 会话操作）
	CLI        bool    `json:"cli"`       // 型号是否支持命令行配置
	ConfigVia  string  `json:"configVia"` // cli（命令行）| gui（只能在 eNSP 图形界面配置）| ac（由 AC 上线管理）
	GUIOnly    bool    `json:"guiOnly"`   // true = 无 CLI 入口，必须由用户在 eNSP 里双击设备操作
	Hint       string  `json:"hint,omitempty"`
	IfaceCount int     `json:"ifaceCount"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
}

// LinkInfo 是给人看的连线摘要（接口序号已换算成接口名）。
type LinkInfo struct {
	From      string `json:"from"`
	FromIface string `json:"fromIface"`
	To        string `json:"to"`
	ToIface   string `json:"toIface"`
}

// Summary 返回设备与连线清单（接口名按文件里的槽位结构换算）。
func (t *Topo) Summary() ([]DeviceInfo, []LinkInfo) {
	byID := map[string]Device{}
	devs := make([]DeviceInfo, 0, len(t.Devices))
	for _, d := range t.Devices {
		byID[d.ID] = d
		info := DeviceInfo{Name: d.Name, Model: d.Model, MAC: settingsMAC(d.Settings, d.SysMAC), ComPort: d.ComPort, Console: d.ComPort > 0, IfaceCount: deviceIfaceCount(d), X: d.X, Y: d.Y}
		fillConfigMethod(&info)
		devs = append(devs, info)
	}
	links := []LinkInfo{}
	for _, l := range t.Links {
		src, ok1 := byID[l.SrcID]
		dst, ok2 := byID[l.DstID]
		for _, p := range l.Pairs {
			li := LinkInfo{From: l.SrcID, To: l.DstID}
			if ok1 {
				li.From = src.Name
				li.FromIface = ifaceNameOf(src, p.SrcIndex)
			}
			if ok2 {
				li.To = dst.Name
				li.ToIface = ifaceNameOf(dst, p.DstIndex)
			}
			links = append(links, li)
		}
	}
	return devs, links
}

// fillConfigMethod 标注设备的配置方式：终端类没有 CLI，AP 由 AC 管理，其余走命令行。
func fillConfigMethod(info *DeviceInfo) {
	mi, known := LookupModel(info.Model)
	if info.Console && (!known || mi.Console == 1) {
		if known && mi.Category == "WLAN" && isAPModel(info.Model) {
			info.CLI = true
			info.ConfigVia = "ac"
			info.Hint = "AP 由 AC 上线管理（MAC 认证），一般无需直接 CLI 配置；上线后可在 AC 上用 display ap all 查看"
			return
		}
		info.CLI = true
		info.ConfigVia = "cli"
		return
	}
	// 无 console 口的终端（STA/PC/Laptop/Server/MCS 等）：只能在 eNSP 图形界面里配置
	info.CLI = false
	info.ConfigVia = "gui"
	info.GUIOnly = true
	switch {
	case info.Model == "STA":
		info.Hint = "STA 没有 CLI 配置入口：需在 eNSP 拓扑里双击该设备，选择 SSID 并输入密码连接；MCP 不能代为配置"
	case known && mi.Category == "CLIENT":
		info.Hint = "该终端没有 CLI 配置入口：需在 eNSP 里双击设备，用图形界面配置 IP/DHCP 等参数"
	default:
		info.Hint = "该设备没有 console 口，MCP 无法通过命令行操作"
	}
}

// isAPModel 判断型号是否为 AP（WLAN 分类里排除 AC/AD 等）。
func isAPModel(model string) bool {
	return len(model) >= 2 && model[0] == 'A' && model[1] == 'P'
}

// settingsMAC 取终端/设备的 MAC：终端在 settings 里有 -simsta_mac / -simpc_mac / -eth，
// 取不到时退回 <dev> 的 system_mac。
func settingsMAC(settings, sysMAC string) string {
	for _, key := range []string{"-simsta_mac ", "-simpc_mac ", "-eth "} {
		idx := strings.Index(settings, key)
		if idx < 0 {
			continue
		}
		rest := settings[idx+len(key):]
		end := strings.IndexByte(rest, ' ')
		if end < 0 {
			end = len(rest)
		}
		if v := strings.TrimSpace(rest[:end]); v != "" {
			return v
		}
	}
	return strings.TrimSpace(sysMAC)
}

func deviceIfaceCount(d Device) int {
	n := 0
	for _, s := range d.Slots {
		for _, i := range s.Ifaces {
			n += i.Count
		}
	}
	return n
}

// ifaceNameOf 用设备自己的槽位结构换算接口名（解析来的文件以文件为准，不查型号表）。
func ifaceNameOf(d Device, index int) string {
	slots := make([]SlotSpec, 0, len(d.Slots))
	for _, s := range d.Slots {
		spec := SlotSpec{Number: s.Number, IsMainBoard: s.IsMainBoard}
		for _, i := range s.Ifaces {
			spec.Ifaces = append(spec.Ifaces, IfaceSpec{SZType: i.SZType, Name: i.Name, Count: i.Count})
		}
		slots = append(slots, spec)
	}
	start := 0
	if m, ok := LookupModel(d.Model); ok {
		start = m.IfaceStart
	}
	if name, err := ifaceNameIn(slots, start, d.Model, index); err == nil {
		return name
	}
	return fmt.Sprintf("接口#%d", index)
}

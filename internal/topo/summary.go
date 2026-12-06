package topo

import "fmt"

// DeviceInfo 是给人看的设备摘要。
type DeviceInfo struct {
	Name       string  `json:"name"`
	Model      string  `json:"model"`
	ComPort    int     `json:"comPort"`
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
		devs = append(devs, DeviceInfo{Name: d.Name, Model: d.Model, ComPort: d.ComPort, IfaceCount: deviceIfaceCount(d), X: d.X, Y: d.Y})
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

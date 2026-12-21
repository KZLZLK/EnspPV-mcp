// 文件职责：按 Spec 生成 .topo 拓扑结构（设备 + 连线）。
//
// 生成规则（对应 eNSP 1.3.00 的文件格式）：
//   - 设备：自动分配 UUID、按顺序分配 console 端口（只有 Console==1 的型号占端口）、
//     按设备名稳定生成 system_mac（路由器 00-E0-FC 开头、终端 54-89-98 开头）；
//   - 型号属性：从型号表 Attrs 解析 poe/bootmode，Settings 里的样例终端 MAC 换成实际生成的 MAC，
//     AP 的 apMac/apSN 也按设备名重新生成唯一值，避免多台同型号重复；
//   - 布局：未指定坐标时按网格排列；连线序号换算成接口名由 names.go 负责。
package topo

import (
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"hash/fnv"
	"math"
	"strconv"
	"strings"
)

// Spec 是生成拓扑的输入（topo_create 工具的参数）。
type Spec struct {
	Version string       `json:"version,omitempty"`
	Devices []SpecDevice `json:"devices"`
	Links   []SpecLink   `json:"links,omitempty"`
}

// SpecDevice 是待生成的一台设备。X/Y 都为 0 时自动布局。
// Slots 一般不用填：留空就用型号表里的真实/推断结构；特殊型号可在这里覆盖。
type SpecDevice struct {
	Name  string     `json:"name"`
	Model string     `json:"model"`
	X     float64    `json:"x,omitempty"`
	Y     float64    `json:"y,omitempty"`
	Slots []SlotSpec `json:"slots,omitempty"`
}

// SpecLink 是待生成的一条连线，序号是"该设备第几个接口"。
type SpecLink struct {
	From      string `json:"from"`
	To        string `json:"to"`
	FromIndex int    `json:"fromIndex"`
	ToIndex   int    `json:"toIndex"`
}

// Generate 按规格生成拓扑。
func Generate(spec Spec) (*Topo, error) {
	if len(spec.Devices) == 0 {
		return nil, fmt.Errorf("至少需要一台设备")
	}
	version := spec.Version
	if version == "" {
		version = "1.3.00.100"
	}
	t := &Topo{Version: version, Shapes: " ", TxtTips: " "}

	seen := map[string]bool{}
	slotsOf := map[string][]SlotSpec{}
	ports := 2000
	// 自动布局：网格排列
	cols := int(math.Ceil(math.Sqrt(float64(len(spec.Devices)))))
	for i, sd := range spec.Devices {
		name := strings.TrimSpace(sd.Name)
		if name == "" {
			return nil, fmt.Errorf("第 %d 台设备缺少名称", i+1)
		}
		if seen[name] {
			return nil, fmt.Errorf("设备名重复：%s", name)
		}
		seen[name] = true
		mi, ok := LookupModel(sd.Model)
		if !ok {
			return nil, fmt.Errorf("未知型号 %q（可用 topo_models 查看全部 %d 个型号）", sd.Model, len(modelTable))
		}
		slots := sd.Slots
		if len(slots) == 0 {
			slots = mi.Slots
		}
		if len(slots) == 0 {
			return nil, fmt.Errorf("型号 %s 没有槽位信息，请在 devices 里用 slots 指定（参考 topo_models 的输出）", sd.Model)
		}
		slotsOf[name] = slots
		x, y := sd.X, sd.Y
		if x == 0 && y == 0 {
			x = 100 + float64(i%cols)*160
			y = 80 + float64(i/cols)*140
		}
		mac := genMAC(name, mi.Category == "CLIENT")
		settings := mi.Settings
		if settings != "" && mac != "" {
			settings = replaceSimpcMAC(settings, mac)
		}
		// AP 的样例 settings 带着官方样本的 MAC/SN，同型号生成多台会撞车：按设备名重新生成唯一值。
		settings = replaceSettingToken(settings, "-apMac ", genMAC(name, false))
		settings = replaceSettingToken(settings, "-apSN ", genAPSN(name))
		poe := attrValue(mi.Attrs, "poe")
		if poe == "" {
			poe = "0"
		}
		bootMode := attrValue(mi.Attrs, "bootmode")
		if bootMode == "" {
			bootMode = "1"
		}
		dev := Device{
			ID:       newUUID(),
			Name:     name,
			Model:    sd.Model,
			POE:      poe,
			Settings: settings,
			SysMAC:   mac,
			BootMode: bootMode,
			X:        x,
			Y:        y,
			EditLeft: int(x) + 27,
			EditTop:  int(y) + 55,
		}
		if mi.Console == 1 {
			dev.ComPort = ports
			ports++
		}
		for _, s := range slots {
			slot := Slot{Number: s.Number, IsMainBoard: s.IsMainBoard}
			for _, g := range s.Ifaces {
				slot.Ifaces = append(slot.Ifaces, Iface{SZType: g.SZType, Name: g.Name, Count: g.Count})
			}
			dev.Slots = append(dev.Slots, slot)
		}
		t.Devices = append(t.Devices, dev)
	}

	ids := map[string]Device{}
	for _, d := range t.Devices {
		ids[d.Name] = d
	}
	for i, l := range spec.Links {
		src, ok1 := ids[strings.TrimSpace(l.From)]
		dst, ok2 := ids[strings.TrimSpace(l.To)]
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("第 %d 条连线的设备不存在：%s ↔ %s", i+1, l.From, l.To)
		}
		if err := checkIndex(l.From, slotsOf[l.From], l.FromIndex); err != nil {
			return nil, err
		}
		if err := checkIndex(l.To, slotsOf[l.To], l.ToIndex); err != nil {
			return nil, err
		}
		pair := Pair{
			LineName: "Copper", SrcIndex: l.FromIndex, DstIndex: l.ToIndex,
			Extra: defaultPairAttrs(src.X, src.Y, dst.X, dst.Y),
		}
		t.Links = append(t.Links, Link{SrcID: src.ID, DstID: dst.ID, Pairs: []Pair{pair}})
	}
	return t, nil
}

func checkIndex(name string, slots []SlotSpec, index int) error {
	if index < 0 {
		return fmt.Errorf("设备 %s 的接口序号不能为负：%d", name, index)
	}
	if n := ifaceCountIn(slots); index >= n {
		return fmt.Errorf("设备 %s 的接口序号 %d 超出范围（共 %d 个接口，序号 0–%d）", name, index, n, n-1)
	}
	return nil
}

// newUUID 生成随机的 UUID v4 形式字符串（eNSP 用这种 ID 标识设备）。
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 随机源不可用时退化为固定值（仍然唯一性足够：调用方不会在无随机源时大量生成）
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08X-%04X-%04X-%04X-%012X",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// genMAC 由设备名稳定生成 MAC：路由器等 00-E0-FC 开头，终端 54-89-98 开头（eNSP 习惯）。
func genMAC(name string, client bool) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	v := h.Sum32()
	prefix := "00-E0-FC"
	if client {
		prefix = "54-89-98"
	}
	return fmt.Sprintf("%s-%02X-%02X-%02X", prefix, byte(v>>16), byte(v>>8), byte(v))
}

// replaceSimpcMAC 把终端默认 settings 里的 MAC 换成实际生成的 MAC。
func replaceSimpcMAC(settings, mac string) string {
	lower := strings.ToLower(mac)
	// 形如 -simpc_mac 54-89-98-7A-6C-6C
	for _, key := range []string{"-simpc_mac ", "-simsta_mac ", "-eth "} {
		idx := strings.Index(settings, key)
		if idx < 0 {
			continue
		}
		start := idx + len(key)
		end := start
		for end < len(settings) && settings[end] != ' ' {
			end++
		}
		old := settings[start:end]
		repl := mac
		if strings.ToLower(old) != old {
			repl = strings.ToUpper(lower)
		}
		settings = settings[:start] + repl + settings[end:]
	}
	return settings
}

// attrValue 从型号 Attrs（形如 poe="0" model="AP6050" bootmode="0"）里取一个属性的值。
func attrValue(attrs, key string) string {
	prefix := key + `="`
	idx := strings.Index(attrs, prefix)
	if idx < 0 {
		return ""
	}
	rest := attrs[idx+len(prefix):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// genAPSN 由设备名稳定生成 20 位十六进制序列号（替换样例 AP 的 apSN，避免多台同型号重复）。
func genAPSN(name string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte("apsn:" + name))
	return fmt.Sprintf("210235A0%012X", h.Sum64()&0xFFFFFFFFFFFF)
}

// replaceSettingToken 把 settings 里 "-key value" 的 value 换成 newVal（保留原大小写风格）。
func replaceSettingToken(settings, key, newVal string) string {
	if newVal == "" {
		return settings
	}
	idx := strings.Index(settings, key)
	if idx < 0 {
		return settings
	}
	start := idx + len(key)
	end := start
	for end < len(settings) && settings[end] != ' ' {
		end++
	}
	old := settings[start:end]
	repl := newVal
	if old != "" && old == strings.ToLower(old) && strings.ToLower(old) != strings.ToUpper(old) {
		repl = strings.ToLower(newVal)
	}
	return settings[:start] + repl + settings[end:]
}

// defaultPairAttrs 给出连线端点的几何属性（eNSP 打开后会按实际位置重算，这里给合理初值）。
func defaultPairAttrs(sx, sy, dx, dy float64) []xml.Attr {
	mk := func(k, v string) xml.Attr { return xml.Attr{Name: xml.Name{Local: k}, Value: v} }
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }
	return []xml.Attr{
		mk("srcBoundRectIsMoved", "0"),
		mk("srcBoundRect_X", f(sx+20)),
		mk("srcBoundRect_Y", f(sy+60)),
		mk("srcOffset_X", "0.000000"),
		mk("srcOffset_Y", "0.000000"),
		mk("tarBoundRectIsMoved", "0"),
		mk("tarBoundRect_X", f(dx+20)),
		mk("tarBoundRect_Y", f(dy+20)),
		mk("tarOffset_X", "0.000000"),
		mk("tarOffset_Y", "0.000000"),
	}
}

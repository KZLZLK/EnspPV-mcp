// 文件职责：.topo 文件的 XML 结构定义与编解码（Parse / Marshal）。
//
// 结构对应关系：
//
//	<topo version> → <devices><dev id name poe model settings system_mac com_port bootmode cx cy ...>
//	                   → <slot number isMainBoard><interface sztype interfacename count>
//	                → <lines><line srcDeviceID destDeviceID><interfacePair srcIndex tarIndex .../>
//
// 未知属性统一保存在 Extra 里原样写回，保证"解析→写回→再解析"往返不丢信息
// （回归测试 TestExamplesRoundTrip 会用 40 个官方示例拓扑验证这一点）。
package topo

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Topo 是对外暴露的拓扑结构。
type Topo struct {
	Version string
	Devices []Device
	Links   []Link
	Shapes  string // <shapes> 的内部 XML，原样保留
	TxtTips string // <txttips> 的内部 XML，原样保留
}

// Device 是一台设备。
type Device struct {
	ID       string
	Name     string
	Model    string
	POE      string
	Settings string
	SysMAC   string
	ComPort  int
	BootMode string
	X, Y     float64
	EditLeft int
	EditTop  int
	Slots    []Slot
	Extra    []xml.Attr // 未知属性，原样保留
}

// Slot 是设备的一个槽位。
type Slot struct {
	Number      string
	IsMainBoard int
	ID          string
	Type        string
	Ifaces      []Iface
	Extra       []xml.Attr
}

// Iface 是槽位里的一组接口。
type Iface struct {
	SZType string
	Name   string
	Count  int
	Extra  []xml.Attr
}

// Link 是一条连线（eNSP 里一条 line 可含多对接口，通常是一对）。
type Link struct {
	SrcID string
	DstID string
	Pairs []Pair
}

// Pair 是连线两端的一对接口。
type Pair struct {
	LineName string
	SrcIndex int
	DstIndex int
	Extra    []xml.Attr // 端点几何属性，原样保留
}

// ---------- 内部 XML 结构 ----------

type xmlTopo struct {
	XMLName xml.Name  `xml:"topo"`
	Version string    `xml:"version,attr"`
	Devices []xmlDev  `xml:"devices>dev"`
	Lines   []xmlLine `xml:"lines>line"`
	Shapes  xmlRaw    `xml:"shapes"`
	TxtTips xmlRaw    `xml:"txttips"`
}

type xmlRaw struct {
	Inner string `xml:",innerxml"`
}

type xmlDev struct {
	ID       string     `xml:"id,attr"`
	Name     string     `xml:"name,attr"`
	POE      string     `xml:"poe,attr,omitempty"`
	Model    string     `xml:"model,attr"`
	Settings string     `xml:"settings,attr,omitempty"`
	SysMAC   string     `xml:"system_mac,attr,omitempty"`
	ComPort  string     `xml:"com_port,attr"`
	BootMode string     `xml:"bootmode,attr,omitempty"`
	CX       string     `xml:"cx,attr,omitempty"`
	CY       string     `xml:"cy,attr,omitempty"`
	EditLeft string     `xml:"edit_left,attr,omitempty"`
	EditTop  string     `xml:"edit_top,attr,omitempty"`
	Slots    []xmlSlot  `xml:"slot"`
	Extra    []xml.Attr `xml:",any,attr"`
}

type xmlSlot struct {
	Number      string     `xml:"number,attr,omitempty"`
	IsMainBoard string     `xml:"isMainBoard,attr,omitempty"`
	ID          string     `xml:"id,attr,omitempty"`
	Type        string     `xml:"type,attr,omitempty"`
	Ifaces      []xmlIface `xml:"interface"`
	Extra       []xml.Attr `xml:",any,attr"`
}

type xmlIface struct {
	SZType string     `xml:"sztype,attr"`
	Name   string     `xml:"interfacename,attr"`
	Count  string     `xml:"count,attr"`
	Extra  []xml.Attr `xml:",any,attr"`
}

type xmlLine struct {
	Src   string    `xml:"srcDeviceID,attr"`
	Dst   string    `xml:"destDeviceID,attr"`
	Pairs []xmlPair `xml:"interfacePair"`
}

type xmlPair struct {
	LineName string     `xml:"lineName,attr,omitempty"`
	SrcIndex string     `xml:"srcIndex,attr"`
	DstIndex string     `xml:"tarIndex,attr"`
	Extra    []xml.Attr `xml:",any,attr"`
}

// ---------- 解析 ----------

// Parse 解析 .topo 文件内容。
func Parse(data []byte) (*Topo, error) {
	text, err := Decode(data)
	if err != nil {
		return nil, err
	}
	var xt xmlTopo
	d := xml.NewDecoder(strings.NewReader(text))
	// 文件声明 encoding="UNICODE"，Go 不认识；内容已由 Decode 转成 UTF-8，这里直接透传
	d.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	if err := d.Decode(&xt); err != nil {
		return nil, fmt.Errorf("解析拓扑 XML 失败: %w", err)
	}
	t := &Topo{Version: xt.Version, Shapes: xt.Shapes.Inner, TxtTips: xt.TxtTips.Inner}
	for _, d := range xt.Devices {
		dev := Device{
			ID: d.ID, Name: d.Name, Model: d.Model, POE: d.POE, Settings: d.Settings,
			SysMAC: d.SysMAC, BootMode: d.BootMode, Extra: filterAttrs(d.Extra, devAttrNames...),
		}
		dev.ComPort, _ = strconv.Atoi(d.ComPort)
		dev.X, _ = strconv.ParseFloat(d.CX, 64)
		dev.Y, _ = strconv.ParseFloat(d.CY, 64)
		dev.EditLeft, _ = strconv.Atoi(d.EditLeft)
		dev.EditTop, _ = strconv.Atoi(d.EditTop)
		for _, s := range d.Slots {
			slot := Slot{Number: s.Number, ID: s.ID, Type: s.Type, Extra: filterAttrs(s.Extra, slotAttrNames...)}
			slot.IsMainBoard, _ = strconv.Atoi(s.IsMainBoard)
			for _, i := range s.Ifaces {
				it := Iface{SZType: i.SZType, Name: i.Name, Extra: filterAttrs(i.Extra, ifaceAttrNames...)}
				it.Count, _ = strconv.Atoi(i.Count)
				slot.Ifaces = append(slot.Ifaces, it)
			}
			dev.Slots = append(dev.Slots, slot)
		}
		t.Devices = append(t.Devices, dev)
	}
	for _, l := range xt.Lines {
		link := Link{SrcID: l.Src, DstID: l.Dst}
		for _, p := range l.Pairs {
			pair := Pair{LineName: p.LineName, Extra: filterAttrs(p.Extra, pairAttrNames...)}
			pair.SrcIndex, _ = strconv.Atoi(p.SrcIndex)
			pair.DstIndex, _ = strconv.Atoi(p.DstIndex)
			link.Pairs = append(link.Pairs, pair)
		}
		t.Links = append(t.Links, link)
	}
	return t, nil
}

// Marshal 把拓扑写成 .topo 字节（GBK + CRLF，带 eNSP 的文件头）。
func Marshal(t *Topo) ([]byte, error) {
	xt := xmlTopo{Version: t.Version, Shapes: xmlRaw{Inner: t.Shapes}, TxtTips: xmlRaw{Inner: t.TxtTips}}
	if xt.Version == "" {
		xt.Version = "1.3.00.100"
	}
	for _, d := range t.Devices {
		xd := xmlDev{
			ID: d.ID, Name: d.Name, POE: d.POE, Model: d.Model, Settings: d.Settings,
			SysMAC: d.SysMAC, ComPort: strconv.Itoa(d.ComPort), BootMode: d.BootMode,
			CX: fmt.Sprintf("%f", d.X), CY: fmt.Sprintf("%f", d.Y),
			EditLeft: strconv.Itoa(d.EditLeft), EditTop: strconv.Itoa(d.EditTop),
			Extra: d.Extra,
		}
		if xd.POE == "" {
			xd.POE = "0"
		}
		if xd.BootMode == "" {
			xd.BootMode = "1"
		}
		for _, s := range d.Slots {
			xs := xmlSlot{Number: s.Number, ID: s.ID, Type: s.Type, Extra: s.Extra}
			if s.IsMainBoard != 0 {
				xs.IsMainBoard = "1"
			} else {
				xs.IsMainBoard = "0"
			}
			for _, i := range s.Ifaces {
				xs.Ifaces = append(xs.Ifaces, xmlIface{SZType: i.SZType, Name: i.Name, Count: strconv.Itoa(i.Count), Extra: i.Extra})
			}
			xd.Slots = append(xd.Slots, xs)
		}
		xt.Devices = append(xt.Devices, xd)
	}
	for _, l := range t.Links {
		xl := xmlLine{Src: l.SrcID, Dst: l.DstID}
		for _, p := range l.Pairs {
			xl.Pairs = append(xl.Pairs, xmlPair{LineName: p.LineName, SrcIndex: strconv.Itoa(p.SrcIndex), DstIndex: strconv.Itoa(p.DstIndex), Extra: p.Extra})
		}
		xt.Lines = append(xt.Lines, xl)
	}
	body, err := xml.MarshalIndent(&xt, "", "    ")
	if err != nil {
		return nil, fmt.Errorf("生成拓扑 XML 失败: %w", err)
	}
	text := `<?xml version="1.0" encoding="UNICODE" ?>` + "\n" + string(body) + "\n"
	return Encode(text)
}

// ---------- 属性保留 ----------

var (
	devAttrNames   = []string{"id", "name", "poe", "model", "settings", "system_mac", "com_port", "bootmode", "cx", "cy", "edit_left", "edit_top"}
	slotAttrNames  = []string{"number", "isMainBoard", "id", "type"}
	ifaceAttrNames = []string{"sztype", "interfacename", "count"}
	pairAttrNames  = []string{"lineName", "srcIndex", "tarIndex"}
)

// filterAttrs 去掉已知属性，只留未知属性（避免写回时重复）。
func filterAttrs(attrs []xml.Attr, known ...string) []xml.Attr {
	var out []xml.Attr
	for _, a := range attrs {
		dup := false
		for _, k := range known {
			if strings.EqualFold(a.Name.Local, k) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, a)
		}
	}
	return out
}

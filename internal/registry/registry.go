// registry 包：设备注册表（JSON 文件持久化，端口为主键）。
// 文件位置由调用方决定（工作区 data/registry.json）。
// 文件职责：设备注册表 —— 记录"哪个设备名对应哪个 console 端口"，供后续工具按名字定位设备。
//
// 核心概念：
//   - 带 console 口的设备（Port>0）以端口为主键保存：名称、型号、MAC、来源（scan/topo）、别名列表；
//   - 无 console 口的终端（STA/PC 等，Port==0）以 GUIOnly 条目单独保存，不进入 List()，
//     按名查找时能命中并告诉调用方"请去 eNSP 图形界面配置"；
//   - SyncFromTopo 用拓扑文件校正设备名（如把 AP 的默认提示符 Huawei 改成 AP1/AP2），旧名保留为别名；
//   - Find 支持设备名、别名、name@port、纯端口号；重名返回 ErrAmbiguous 而不是静默取第一个；
//   - 每次变更立即持久化到 JSON 文件（path 为空时退化为仅内存）。
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Device 是一台已发现的 eNSP 设备。
type Device struct {
	Name     string    `json:"name"`
	Port     int       `json:"port"`
	Model    string    `json:"model,omitempty"`
	MAC      string    `json:"mac,omitempty"`
	Source   string    `json:"source,omitempty"`  // scan | topo
	GUIOnly  bool      `json:"guiOnly,omitempty"` // 无 console 口（STA/PC 等终端），只能在 eNSP 图形界面配置
	Aliases  []string  `json:"aliases,omitempty"` // 曾用名/提示符名，按名查找时同样命中
	LastSeen time.Time `json:"lastSeen"`
}

// 按名查找的错误类型。
var (
	ErrNotFound  = errors.New("未找到设备")
	ErrAmbiguous = errors.New("设备名不唯一")
)

// Registry 线程安全的设备注册表。
type Registry struct {
	mu      sync.Mutex
	path    string
	devices map[int]Device    // 带 console 端口的设备（Port > 0）
	guiOnly map[string]Device // 无 console 的终端（Port == 0，按设备名索引）
}

// New 创建空注册表（持久化目标为 path）。path 为空表示仅保存在内存、不落盘。
func New(path string) *Registry {
	return &Registry{path: path, devices: map[int]Device{}, guiOnly: map[string]Device{}}
}

// Load 从 JSON 文件装载注册表；文件不存在时返回空表。
func Load(path string) (*Registry, error) {
	r := New(path)
	if path == "" {
		return r, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return r, nil
		}
		return r, err
	}
	var list []Device
	if err := json.Unmarshal(b, &list); err != nil {
		return r, fmt.Errorf("注册表文件损坏 %s: %w", path, err)
	}
	for _, d := range list {
		if d.Port > 0 {
			r.devices[d.Port] = d
		} else if d.Name != "" {
			d.GUIOnly = true
			r.guiOnly[d.Name] = d
		}
	}
	return r, nil
}

// Upsert 新增或更新（按端口），并立即持久化。
func (r *Registry) Upsert(d Device) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d.LastSeen = time.Now()
	if d.Port <= 0 {
		d.GUIOnly = true
		r.guiOnly[d.Name] = d
	} else {
		r.devices[d.Port] = d
	}
	return r.persistLocked()
}

// ByPort 按端口取已登记的设备。
func (r *Registry) ByPort(port int) (Device, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.devices[port]
	return d, ok
}

// List 返回全部带 console 口的设备（按端口升序）；不含 GUIOnly 终端。
func (r *Registry) List() []Device {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sortedLocked(r)
}

// ListGUIOnly 返回拓扑里记录的无 console 终端（按名称排序）。
func (r *Registry) ListGUIOnly() []Device {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Device, 0, len(r.guiOnly))
	for _, d := range r.guiOnly {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ParsePort 解析"纯数字端口"或 "port:2001" 形式的 target；不是端口形式时返回 false。
func ParsePort(target string) (int, bool) {
	target = strings.TrimSpace(target)
	if strings.HasPrefix(target, "port:") {
		target = strings.TrimPrefix(target, "port:")
	}
	p, err := strconv.Atoi(target)
	if err != nil || p < 1 || p > 65535 {
		return 0, false
	}
	return p, true
}

// Find 按设备名、别名或端口定位：target 为设备名、name@port、纯数字端口或 "port:2001"。
// 重名时返回 ErrAmbiguous（消息里列出候选端口）；找不到返回 ErrNotFound。
// 无 console 的终端（GUIOnly）也能按名找到，调用方据 GUIOnly 给出图形界面提示。
func (r *Registry) Find(target string) (Device, error) {
	target = strings.TrimSpace(target)
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := ParsePort(target); ok {
		if d, ok := r.devices[p]; ok {
			return d, nil
		}
		return Device{}, fmt.Errorf("%w：端口 %d", ErrNotFound, p)
	}
	// name@port 形式：消歧义用
	if idx := strings.LastIndex(target, "@"); idx > 0 {
		if p, ok := ParsePort(target[idx+1:]); ok {
			name := target[:idx]
			if d, exists := r.devices[p]; exists && matchesName(d, name) {
				return d, nil
			}
			return Device{}, fmt.Errorf("%w：%s（端口 %d 上没有叫这个名字的设备）", ErrNotFound, target, p)
		}
	}
	var hits []Device
	for _, d := range sortedLocked(r) {
		if matchesName(d, target) {
			hits = append(hits, d)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) > 1 {
		parts := make([]string, 0, len(hits))
		for _, d := range hits {
			parts = append(parts, fmt.Sprintf("%d", d.Port))
		}
		return Device{}, fmt.Errorf("%w：%q 对应多个端口（%s），请用端口号或 \"名称@端口\" 指定", ErrAmbiguous, target, strings.Join(parts, "、"))
	}
	for _, d := range r.guiOnly {
		if matchesName(d, target) {
			return d, nil
		}
	}
	return Device{}, fmt.Errorf("%w：%s", ErrNotFound, target)
}

func matchesName(d Device, name string) bool {
	if d.Name == name {
		return true
	}
	for _, a := range d.Aliases {
		if a == name {
			return true
		}
	}
	return false
}

// SyncFromTopo 用拓扑文件里的设备清单校正注册表：
//   - 带 console 口（Port>0）的设备：名称/型号以拓扑为准，旧名保留为别名；新端口直接登记；返回新增数与改名数。
//   - 无 console 口（Port==0）的终端：记为 GUIOnly 条目（不占端口，不进入 List）。
//
// 拓扑里没有的既有条目不删除、不改动；只做一次持久化。
func (r *Registry) SyncFromTopo(devs []Device) (added, renamed int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for _, td := range devs {
		name := strings.TrimSpace(td.Name)
		if name == "" {
			continue
		}
		// Port==0 的条目是拓扑里的无 console 终端（STA/PC 等）：只记录为 GUIOnly，不占用端口、不进 List。
		if td.Port <= 0 {
			d := Device{Name: name, Model: td.Model, MAC: td.MAC, Source: "topo", GUIOnly: true}
			if old, ok := r.guiOnly[name]; ok {
				d.Aliases = old.Aliases
				d.LastSeen = old.LastSeen
				if d.Model == "" {
					d.Model = old.Model
				}
				if d.MAC == "" {
					d.MAC = old.MAC
				}
			}
			if old, ok := r.guiOnly[name]; !ok || old.Model != d.Model || old.Source != d.Source || old.MAC != d.MAC {
				r.guiOnly[name] = d
				changed = true
			}
			continue
		}
		old, exists := r.devices[td.Port]
		if !exists {
			r.devices[td.Port] = Device{Name: name, Port: td.Port, Model: td.Model, MAC: td.MAC, Source: "topo"}
			added++
			changed = true
			continue
		}
		d := old
		// 拓扑名与注册表旧名不同：改名并把旧名保留为别名，这样 AI 之前记住的旧名字（如 ac1-yzk32）仍能定位。
		if d.Name != name {
			d.Aliases = addAlias(d.Aliases, d.Name, name)
			d.Name = name
			renamed++
			changed = true
		}
		if td.Model != "" && d.Model != td.Model {
			d.Model = td.Model
			changed = true
		}
		if td.MAC != "" && d.MAC != td.MAC {
			d.MAC = td.MAC
			changed = true
		}
		if d.Source != "topo" {
			d.Source = "topo"
			changed = true
		}
		r.devices[td.Port] = d
	}
	if !changed {
		return added, renamed, nil
	}
	return added, renamed, r.persistLocked()
}

func addAlias(aliases []string, oldName, newName string) []string {
	for _, a := range aliases {
		if a == oldName {
			return aliases
		}
	}
	if oldName == "" || oldName == newName {
		return aliases
	}
	return append(aliases, oldName)
}

func sortedLocked(r *Registry) []Device {
	list := make([]Device, 0, len(r.devices))
	for _, d := range r.devices {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Port < list[j].Port })
	return list
}

func sortedGUIOnlyLocked(r *Registry) []Device {
	list := make([]Device, 0, len(r.guiOnly))
	for _, d := range r.guiOnly {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

func (r *Registry) persistLocked() error {
	if r.path == "" { // 仅内存模式
		return nil
	}
	list := append(sortedLocked(r), sortedGUIOnlyLocked(r)...)
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(r.path, b, 0o644)
}

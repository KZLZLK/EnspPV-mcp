// registry 包：设备注册表（JSON 文件持久化，端口为主键）。
// 文件位置由调用方决定（MVP：工作区 data/registry.json）。
package registry

import (
	"encoding/json"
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
	Source   string    `json:"source,omitempty"` // scan | manual
	LastSeen time.Time `json:"lastSeen"`
}

// Registry 线程安全的设备注册表。
type Registry struct {
	mu      sync.Mutex
	path    string
	devices map[int]Device
}

// New 创建空注册表（持久化目标为 path）。path 为空表示仅保存在内存、不落盘。
func New(path string) *Registry {
	return &Registry{path: path, devices: map[int]Device{}}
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
		r.devices[d.Port] = d
	}
	return r, nil
}

// Upsert 新增或更新（按端口），并立即持久化。
func (r *Registry) Upsert(d Device) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d.LastSeen = time.Now()
	r.devices[d.Port] = d
	return r.persistLocked()
}

// List 返回全部设备（按端口升序）。
func (r *Registry) List() []Device {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sortedLocked(r)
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

// Find 按设备名或端口定位：target 为设备名、纯数字端口或 "port:2001"。
func (r *Registry) Find(target string) (Device, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := ParsePort(target); ok {
		d, ok := r.devices[p]
		return d, ok
	}
	for _, d := range sortedLocked(r) {
		if d.Name == target {
			return d, true
		}
	}
	return Device{}, false
}

func sortedLocked(r *Registry) []Device {
	list := make([]Device, 0, len(r.devices))
	for _, d := range r.devices {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Port < list[j].Port })
	return list
}

func (r *Registry) persistLocked() error {
	if r.path == "" { // 仅内存模式
		return nil
	}
	list := sortedLocked(r)
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(r.path, b, 0o644)
}

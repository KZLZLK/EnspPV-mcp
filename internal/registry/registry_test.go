package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingAndCorrupt(t *testing.T) {
	r, err := Load(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(r.List()) != 0 {
		t.Fatalf("文件不存在应返回空表: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Errorf("损坏文件应报错: %v", err)
	}
}

func TestUpsertAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := New(path)
	if err := r.Upsert(Device{Name: "R1", Port: 2000, Source: "scan"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Upsert(Device{Name: "STA1", Source: "topo", GUIOnly: true}); err != nil {
		t.Fatal(err)
	}
	r2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	list := r2.List()
	if len(list) != 1 || list[0].Name != "R1" || list[0].Port != 2000 {
		t.Fatalf("带端口设备应只有 R1: %+v", list)
	}
	gui := r2.ListGUIOnly()
	if len(gui) != 1 || gui[0].Name != "STA1" || !gui[0].GUIOnly {
		t.Fatalf("GUIOnly 终端应单独保存: %+v", gui)
	}
}

func TestFindAmbiguousAndGUIOnly(t *testing.T) {
	r := New("")
	_ = r.Upsert(Device{Name: "Huawei", Port: 2004})
	_ = r.Upsert(Device{Name: "Huawei", Port: 2005})
	_ = r.Upsert(Device{Name: "STA1", GUIOnly: true, Source: "topo"})

	if _, err := r.Find("Huawei"); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("重名应返回 ErrAmbiguous，实际: %v", err)
	}
	if d, err := r.Find("Huawei@2005"); err != nil || d.Port != 2005 {
		t.Errorf("name@port 应精确命中: %+v %v", d, err)
	}
	if d, err := r.Find("2004"); err != nil || d.Name != "Huawei" {
		t.Errorf("按端口应命中: %+v %v", d, err)
	}
	if d, err := r.Find("STA1"); err != nil || !d.GUIOnly || d.Port != 0 {
		t.Errorf("GUIOnly 终端应能按名找到并标记 GUIOnly: %+v %v", d, err)
	}
	if _, err := r.Find("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在应返回 ErrNotFound，实际: %v", err)
	}
	if _, err := r.Find("2009"); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的端口应返回 ErrNotFound，实际: %v", err)
	}
}

func TestSyncFromTopo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := New(path)
	// 先有扫描结果：2000 是真实 sysname，2004/2005 是默认提示符 Huawei
	_ = r.Upsert(Device{Name: "ac1-yzk32", Port: 2000, Source: "scan"})
	_ = r.Upsert(Device{Name: "Huawei", Port: 2004, Source: "scan"})
	_ = r.Upsert(Device{Name: "Huawei", Port: 2005, Source: "scan"})

	added, renamed, err := r.SyncFromTopo([]Device{
		{Name: "AC1", Port: 2000, Model: "AC6605"},
		{Name: "AP1", Port: 2004, Model: "AP5030"},
		{Name: "AP2", Port: 2005, Model: "AP5030"},
		{Name: "SW9", Port: 2009, Model: "S5700"},
		{Name: "STA1", Port: 0, Model: "STA", MAC: "54-89-98-11-22-33"},
		{Name: "STA2", Port: 0, Model: "STA", MAC: "54-89-98-44-55-66"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if added != 1 || renamed != 3 {
		t.Errorf("应新增 1、改名 3，实际 %d/%d", added, renamed)
	}
	// 改名后旧名保留为别名
	if d, err := r.Find("ac1-yzk32"); err != nil || d.Name != "AC1" || d.Port != 2000 {
		t.Errorf("旧名应作为别名命中: %+v %v", d, err)
	}
	if d, err := r.Find("AP1"); err != nil || d.Port != 2004 || d.Model != "AP5030" || d.Source != "topo" {
		t.Errorf("AP1 应指向 2004: %+v %v", d, err)
	}
	if _, err := r.Find("Huawei"); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("未校正的 2005 仍叫 Huawei，应报歧义: %v", err)
	}
	if d, err := r.Find("AP2"); err != nil || d.Port != 2005 {
		t.Errorf("AP2 应指向 2005: %+v %v", d, err)
	}
	gui := r.ListGUIOnly()
	if len(gui) != 2 || gui[0].Name != "STA1" || gui[1].Name != "STA2" {
		t.Errorf("STA 应记为 GUIOnly: %+v", gui)
	}
	if d, err := r.Find("STA1"); err != nil || d.MAC != "54-89-98-11-22-33" {
		t.Errorf("GUIOnly 终端应保留 MAC: %+v %v", d, err)
	}
	// 再次同步应幂等（不重复计新增/改名）
	added2, renamed2, err := r.SyncFromTopo([]Device{
		{Name: "AC1", Port: 2000, Model: "AC6605"},
		{Name: "AP1", Port: 2004, Model: "AP5030"},
		{Name: "AP2", Port: 2005, Model: "AP5030"},
		{Name: "SW9", Port: 2009, Model: "S5700"},
		{Name: "STA1", Port: 0, Model: "STA"},
	})
	if err != nil || added2 != 0 || renamed2 != 0 {
		t.Errorf("重复同步应无变化，实际 added=%d renamed=%d err=%v", added2, renamed2, err)
	}
	// 持久化后重新装载仍保留
	r2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := r2.Find("ac1-yzk32"); err != nil || d.Name != "AC1" {
		t.Errorf("重新装载后别名应仍在: %+v %v", d, err)
	}
}

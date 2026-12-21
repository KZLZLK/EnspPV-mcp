package mcp

import "testing"

func TestRegistryRegisterAndList(t *testing.T) {
	r := NewRegistry()
	tool := r.Register(&Tool{Name: "a", Description: "工具 A", Handler: func(args map[string]any) (string, bool) { return "", false }})
	if tool.InputSchema == nil || tool.InputSchema["type"] != "object" {
		t.Errorf("未提供 schema 时应补空 object schema: %+v", tool.InputSchema)
	}
	if _, ok := r.Get("a"); !ok {
		t.Error("Get 应能找到已注册工具")
	}
	if _, ok := r.Get("b"); ok {
		t.Error("Get 不应找到未注册工具")
	}
	list := r.List()
	if len(list) != 1 || list[0].Name != "a" {
		t.Fatalf("List 结果不对: %+v", list)
	}
	list[0].Name = "changed"
	if r.List()[0].Name != "a" {
		t.Error("List 应返回值拷贝，修改副本不应影响注册表")
	}
}

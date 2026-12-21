package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServerProtocolFlow(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&Tool{Name: "echo", Description: "回显", Handler: func(args map[string]any) (string, bool) {
		s, _ := args["text"].(string)
		return s, false
	}})
	reg.Register(&Tool{Name: "boom", Handler: func(args map[string]any) (string, bool) { panic("故意 panic") }})
	srv := &Server{Name: "test-server", Version: "0.4.0", Tools: reg}

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"text":"你好"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"foo/bar"}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"boom","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":"bad"}`,
		`not json`,
	}, "\n") + "\n"

	var out strings.Builder
	if err := srv.Run(strings.NewReader(in), &out); err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	type resp struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *RespError      `json:"error"`
	}
	resps := map[int]resp{}
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		lines++
		var r resp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("应答行不是合法 JSON: %q (%v)", line, err)
		}
		resps[r.ID] = r
	}
	if lines != 8 {
		t.Fatalf("应输出 8 条应答（通知与坏行不回复），实际 %d", lines)
	}

	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(resps[1].Result, &initRes); err != nil {
		t.Fatal(err)
	}
	if initRes.ProtocolVersion != "2025-06-18" || initRes.ServerInfo.Name != "test-server" || initRes.ServerInfo.Version != "0.4.0" || initRes.Capabilities["tools"] == nil {
		t.Errorf("initialize 结果不对: %+v", initRes)
	}
	if string(resps[2].Result) != "{}" || resps[2].Error != nil {
		t.Errorf("ping 应返回空结果对象: %s %+v", resps[2].Result, resps[2].Error)
	}

	var listRes struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(resps[3].Result, &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Tools) != 2 || listRes.Tools[0].Name != "echo" || listRes.Tools[0].InputSchema["type"] != "object" {
		t.Errorf("tools/list 结果不对: %+v", listRes.Tools)
	}

	var callRes struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(resps[4].Result, &callRes); err != nil {
		t.Fatal(err)
	}
	if len(callRes.Content) != 1 || callRes.Content[0].Text != "你好" || callRes.IsError {
		t.Errorf("tools/call echo 结果不对: %+v", callRes)
	}
	if resps[5].Error == nil || resps[5].Error.Code != -32602 {
		t.Errorf("未知工具应返回 -32602: %+v", resps[5])
	}
	if resps[6].Error == nil || resps[6].Error.Code != -32601 {
		t.Errorf("未知方法应返回 -32601: %+v", resps[6])
	}
	if resps[7].Error == nil || resps[7].Error.Code != -32603 || !strings.Contains(resps[7].Error.Message, "panic") {
		t.Errorf("工具 panic 应被捕获并返回 -32603: %+v", resps[7])
	}
	if resps[8].Error == nil || resps[8].Error.Code != -32602 {
		t.Errorf("tools/call 参数非法应返回 -32602: %+v", resps[8])
	}
}

// mcp 包：极简 MCP（Model Context Protocol）stdio 服务器实现。
//
// 传输层按 MCP stdio 规范：每行一个 JSON-RPC 2.0 消息（ndjson）。
// 只实现 initialize / notifications/* / ping / tools/list / tools/call，
// 不依赖任何第三方库。
// 文件职责：极简 MCP（Model Context Protocol）stdio 服务器实现（零第三方依赖）。
//
// 协议要点：
//   - 传输层：每行一个 JSON-RPC 2.0 消息（ndjson），stdin 读请求、stdout 写应答；
//   - 支持的方法：initialize / notifications/* / ping / tools/list / tools/call；
//   - 通知（无 id）不应答；未知方法返回 -32601，未知工具/参数非法返回 -32602，
//     工具内部 panic 会被捕获并返回 -32603，不允许拖死整个服务器。
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
)

// 协议常量
const (
	ProtocolVersion  = "2025-06-18"
	errMethod        = -32601 // 方法不存在
	errInvalidParams = -32602 // 参数/工具名无效
	errInternal      = -32603 // 工具内部错误
)

// Request 是一条 JSON-RPC 请求。id 为空即通知（通知永不回复）。
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// response 是 JSON-RPC 应答。成功路径必须携带 result 字段。
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RespError      `json:"error,omitempty"`
}

// RespError 是 JSON-RPC 错误对象。
type RespError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server 持有服务身份与工具注册表。
type Server struct {
	Name    string
	Version string
	Tools   *Registry
}

// Run 进入 stdio 主循环：逐行读取请求、写回应答。stdin EOF 即正常退出。
func (s *Server) Run(r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	// 单行可能很大（整份配置下发），给足缓冲
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	enc := json.NewEncoder(w)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			// 无法解析 id，按 JSON-RPC 只能丢弃并记录
			log.Printf("丢弃无法解析的输入行: %v", err)
			continue
		}
		if len(req.ID) == 0 {
			// 通知按协议不需要应答。notifications/initialized 是每次握手必经的一步，不算异常，不记日志
			if req.Method != "notifications/initialized" {
				log.Printf("收到通知（无需应答）: %s", req.Method)
			}
			continue
		}
		if err := enc.Encode(s.handle(req)); err != nil {
			return fmt.Errorf("写回应答失败: %w", err)
		}
	}
	return sc.Err()
}

// handle 分发单条请求。
func (s *Server) handle(req Request) (resp any) {
	switch req.Method {
	case "initialize":
		return s.handleInitialize(req)
	case "ping":
		return &response{JSONRPC: "2.0", ID: req.ID, Result: struct{}{}}
	case "tools/list":
		return &response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": s.Tools.List()}}
	case "tools/call":
		return s.handleCall(req)
	default:
		return &response{JSONRPC: "2.0", ID: req.ID,
			Error: &RespError{Code: errMethod, Message: fmt.Sprintf("未知方法: %s", req.Method)}}
	}
}

func (s *Server) handleInitialize(req Request) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(req.Params, &p)
	ver := ProtocolVersion
	if p.ProtocolVersion != "" {
		// 版本协商：回显客户端请求的版本
		ver = p.ProtocolVersion
	}
	return &response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
		"protocolVersion": ver,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
	}}
}

func (s *Server) handleCall(req Request) (resp any) {
	// 工具内部 panic 不允许拖死整个服务器
	defer func() {
		if rec := recover(); rec != nil {
			resp = &response{JSONRPC: "2.0", ID: req.ID,
				Error: &RespError{Code: errInternal, Message: fmt.Sprintf("工具执行 panic: %v", rec)}}
		}
	}()

	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return &response{JSONRPC: "2.0", ID: req.ID,
			Error: &RespError{Code: errInvalidParams, Message: "tools/call 参数错误: " + err.Error()}}
	}
	tool, ok := s.Tools.Get(p.Name)
	if !ok {
		return &response{JSONRPC: "2.0", ID: req.ID,
			Error: &RespError{Code: errInvalidParams, Message: fmt.Sprintf("未注册的工具: %q", p.Name)}}
	}
	text, isErr := tool.Handler(p.Arguments)
	return &response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isErr,
	}}
}

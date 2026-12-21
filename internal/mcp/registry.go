// 文件职责：MCP 工具注册表 —— 保存全部 Tool 描述，供 tools/list 与 tools/call 查找。
//
// 线程安全：读写都用 sync.RWMutex 保护；List 返回 Tool 的值拷贝（Handler 不参与 JSON 序列化）；
// Register 时若 InputSchema 为空会自动补一个空 object schema，避免客户端校验失败。
package mcp

import "sync"

// Annotations 是 MCP 工具标注（host 据此在调用前给用户提示）。
type Annotations struct {
	Title       string `json:"title,omitempty"`
	ReadOnly    bool   `json:"readOnlyHint,omitempty"`
	Destructive bool   `json:"destructiveHint,omitempty"`
	Idempotent  bool   `json:"idempotentHint,omitempty"`
	OpenWorld   bool   `json:"openWorldHint,omitempty"`
}

// Handler 执行工具：返回文本结果与是否应作为错误呈现。
type Handler func(args map[string]any) (text string, isError bool)

// Tool 是一个注册完成的 MCP 工具描述。Handler 为函数类型，不参与 JSON 序列化。
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations *Annotations   `json:"annotations,omitempty"`
	Handler     Handler        `json:"-"`
}

// Registry 是线程安全的工具注册表。
type Registry struct {
	mu    sync.RWMutex
	tools []*Tool
}

func NewRegistry() *Registry { return &Registry{} }

// Register 登记一个工具；InputSchema 为空时补一个空 object schema。
func (r *Registry) Register(t *Tool) *Tool {
	if t.InputSchema == nil {
		t.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools = append(r.tools, t)
	return t
}

// List 返回全部工具的描述（值拷贝，Handler 不参与序列化）。
func (r *Registry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, *t)
	}
	return out
}

func (r *Registry) Get(name string) (*Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.tools {
		if t.Name == name {
			return t, true
		}
	}
	return nil, false
}

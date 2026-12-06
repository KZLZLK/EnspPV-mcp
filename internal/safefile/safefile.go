// Package safefile 把文件读写限制在一个工作目录内（沙箱）。
//
// 设计目标（对应 soomkw 审计发现的"任意文件读写"）：
//   - 相对路径按工作目录解析；绝对路径必须落在工作目录内
//   - 拒绝 .. 逃逸（先规范化再判断前缀，避免 "a/../../b" 之类绕过）
//   - 写文件默认不覆盖，调用方必须显式要求才能覆盖
package safefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrOutside 表示路径落在工作目录之外。
var ErrOutside = errors.New("路径不在允许的工作目录内")

// Sandbox 是一个限定根目录的文件操作器。
type Sandbox struct {
	root string // 绝对路径，已规范化
}

// New 以 root 为根创建工作目录沙箱（目录不存在时创建）。
func New(root string) (*Sandbox, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("工作目录不能为空")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("工作目录不合法: %w", err)
	}
	abs = filepath.Clean(abs)
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("无法创建工作目录 %s: %w", abs, err)
	}
	return &Sandbox{root: abs}, nil
}

// Root 返回工作目录的绝对路径。
func (s *Sandbox) Root() string { return s.root }

// Resolve 把调用方给的路径解析成工作目录内的绝对路径；越界返回 ErrOutside。
func (s *Sandbox) Resolve(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("路径不能为空")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.root, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("路径不合法: %w", err)
	}
	abs = filepath.Clean(abs)
	rel, err := filepath.Rel(s.root, abs)
	if err != nil {
		return "", ErrOutside
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w：%s（工作目录：%s）", ErrOutside, p, s.root)
	}
	return abs, nil
}

// ReadFile 读取工作目录内的文件。
func (s *Sandbox) ReadFile(p string) ([]byte, error) {
	abs, err := s.Resolve(p)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("读取失败: %w", err)
	}
	return b, nil
}

// WriteFile 写入工作目录内的文件。overwrite=false 时目标已存在会报错。
func (s *Sandbox) WriteFile(p string, data []byte, overwrite bool) error {
	abs, err := s.Resolve(p)
	if err != nil {
		return err
	}
	if !overwrite {
		if _, statErr := os.Stat(abs); statErr == nil {
			return fmt.Errorf("文件已存在：%s（要覆盖请传 overwrite=true）", abs)
		}
	}
	if dir := filepath.Dir(abs); dir != s.root {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("无法创建目录 %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return fmt.Errorf("写入失败: %w", err)
	}
	return nil
}

// Exists 报告工作目录内的文件是否存在；越界路径返回 false 与错误。
func (s *Sandbox) Exists(p string) (bool, error) {
	abs, err := s.Resolve(p)
	if err != nil {
		return false, err
	}
	_, statErr := os.Stat(abs)
	if statErr == nil {
		return true, nil
	}
	if os.IsNotExist(statErr) {
		return false, nil
	}
	return false, statErr
}

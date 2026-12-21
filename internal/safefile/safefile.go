// Package safefile 把文件读写限制在一个工作目录内（沙箱）。
//
// 设计目标（对应 soomkw 审计发现的"任意文件读写"）：
//   - 相对路径按工作目录解析；绝对路径必须落在工作目录内
//   - 拒绝 .. 逃逸（先规范化再判断前缀，避免 "a/../../b" 之类绕过）
//   - 写文件默认不覆盖，调用方必须显式要求才能覆盖
//
// 文件职责：路径沙箱 —— 把拓扑文件的读写限制在 --workdir 工作目录内。
//
// 两层防线（Resolve 里依次执行）：
//  1. 词法检查：相对路径按 root 解析，Clean 后判断是否逃出 root（拦截 ../ 等）；
//  2. 真实路径检查：对目标（不存在时取最近存在的祖先）调用 EvalSymlinks，
//     再判断真实路径是否仍在 root 内（拦截指向工作目录外的符号链接/junction）。
//
// 写文件默认不覆盖，调用方必须显式传 overwrite=true 才能覆盖已有文件。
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
	// 根目录本身也取真实路径：否则根目录里有链接时前缀比较会失真。
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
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
	// 词法检查通过后，再按真实路径检查一遍：工作目录内的符号链接 / junction 可能指向外面。
	// 注意：检查与真正读写之间仍有极短的 TOCTOU 窗口，单机本机工具场景可接受。
	if err := s.checkRealPath(abs); err != nil {
		return "", err
	}
	return abs, nil
}

// checkRealPath 找到目标（不存在时取最近存在的祖先）的真实路径，确认仍在工作目录内。
// 链接指向工作目录外、或链接无法解析（悬空链接）都按越界处理。
func (s *Sandbox) checkRealPath(abs string) error {
	probe := abs
	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return nil
		}
		probe = parent
	}
	real, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return fmt.Errorf("%w：无法解析真实路径 %s（%v）", ErrOutside, probe, err)
	}
	rel, err := filepath.Rel(s.root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w：%s 经链接指向工作目录外", ErrOutside, abs)
	}
	return nil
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

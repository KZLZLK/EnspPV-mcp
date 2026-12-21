package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newSandbox(t *testing.T) *Sandbox {
	t.Helper()
	dir := t.TempDir()
	s, err := New(filepath.Join(dir, "work"))
	if err != nil {
		t.Fatalf("创建工作目录失败: %v", err)
	}
	return s
}

func TestResolveInsideAndOutside(t *testing.T) {
	s := newSandbox(t)

	inside := []string{"a.topo", "sub/b.topo", "./c.topo", filepath.Join(s.Root(), "d.topo")}
	for _, p := range inside {
		if _, err := s.Resolve(p); err != nil {
			t.Errorf("%q 应允许，实际报错: %v", p, err)
		}
	}

	outside := []string{"../x.topo", "sub/../../y.topo", filepath.Join(s.Root(), "..", "z.topo"), `C:\Windows\win.ini`}
	for _, p := range outside {
		if _, err := s.Resolve(p); !errors.Is(err, ErrOutside) {
			t.Errorf("%q 应判越界，实际: %v", p, err)
		}
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	s := newSandbox(t)
	if err := s.WriteFile("sub/a.txt", []byte("hello"), false); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if b, err := s.ReadFile("sub/a.txt"); err != nil || string(b) != "hello" {
		t.Fatalf("读回不一致: %q %v", b, err)
	}
	// 默认不覆盖
	if err := s.WriteFile("sub/a.txt", []byte("again"), false); err == nil {
		t.Error("目标已存在时应拒绝覆盖")
	}
	// 显式覆盖
	if err := s.WriteFile("sub/a.txt", []byte("again"), true); err != nil {
		t.Fatalf("显式覆盖应成功: %v", err)
	}
	if b, _ := s.ReadFile("sub/a.txt"); string(b) != "again" {
		t.Errorf("覆盖后内容不对: %q", b)
	}
	// 越界写
	if err := s.WriteFile("../escape.txt", []byte("x"), true); !errors.Is(err, ErrOutside) {
		t.Errorf("越界写应报 ErrOutside，实际: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.Root()), "escape.txt")); err == nil {
		t.Error("越界文件不应被创建")
	}
}

func TestSymlinkEscape(t *testing.T) {
	s := newSandbox(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Windows 上创建符号链接可能需要管理员/开发者模式；没有权限就跳过。
	linkDir := filepath.Join(s.Root(), "linkdir")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Skipf("当前环境无法创建符号链接，跳过: %v", err)
	}
	if _, err := s.Resolve("linkdir/secret.txt"); !errors.Is(err, ErrOutside) {
		t.Errorf("经目录链接指向工作目录外应判越界，实际: %v", err)
	}
	if _, err := s.ReadFile("linkdir/secret.txt"); !errors.Is(err, ErrOutside) {
		t.Errorf("经目录链接读取应判越界，实际: %v", err)
	}
	if err := s.WriteFile("linkdir/new.txt", []byte("x"), true); !errors.Is(err, ErrOutside) {
		t.Errorf("经目录链接写入应判越界，实际: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "new.txt")); err == nil {
		t.Error("越界文件不应被创建")
	}
	// 悬空链接同样拒绝
	dangling := filepath.Join(s.Root(), "dangling")
	if err := os.Symlink(filepath.Join(outsideDir, "not-exist.txt"), dangling); err == nil {
		if _, err := s.Resolve("dangling"); !errors.Is(err, ErrOutside) {
			t.Errorf("悬空链接应判越界，实际: %v", err)
		}
	}
	// 工作目录内部的链接应允许
	insideFile := filepath.Join(s.Root(), "inside.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkIn := filepath.Join(s.Root(), "inside-link.txt")
	if err := os.Symlink(insideFile, linkIn); err == nil {
		if b, err := s.ReadFile("inside-link.txt"); err != nil || string(b) != "ok" {
			t.Errorf("工作目录内的链接应允许: %q %v", b, err)
		}
	}
}

func TestExists(t *testing.T) {
	s := newSandbox(t)
	if ok, err := s.Exists("none.txt"); err != nil || ok {
		t.Errorf("不存在的文件应返回 false,nil，实际 %v,%v", ok, err)
	}
	if err := s.WriteFile("x.txt", []byte("1"), false); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists("x.txt"); err != nil || !ok {
		t.Errorf("存在的文件应返回 true,nil，实际 %v,%v", ok, err)
	}
}

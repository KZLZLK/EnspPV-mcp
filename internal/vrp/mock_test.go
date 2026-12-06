package vrp

import "testing"

// newMock 是测试内启动模拟设备的便捷封装（测试结束自动关闭）。
func newMock(t *testing.T, name, user, pass string) *MockServer {
	t.Helper()
	m := NewMockServer(MockConfig{Name: name, User: user, Pass: pass})
	t.Cleanup(func() { _ = m.Close() })
	return m
}

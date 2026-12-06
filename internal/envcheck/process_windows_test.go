//go:build windows && amd64

package envcheck

import (
	"os"
	"path/filepath"
	"testing"
)

// 2026-11-26 实测：在某个受限的运行环境里，进程枚举只能看到下面这些（共 24 个，此处节选），
// 系统进程一个都不在里面——eNSP_Client.exe 明明在运行也看不到。
var sandboxedView = []string{
	"[System Process]", "msedgewebview2.exe", "msedge.exe", "steamwebhelper.exe",
	"cxstudy.exe", "go.exe", "envcheck.test.exe",
}

// 完整的枚举结果里一定有这些系统进程（节选）。
var normalView = []string{
	"[System Process]", "System", "smss.exe", "csrss.exe", "wininit.exe",
	"services.exe", "lsass.exe", "svchost.exe", "explorer.exe", "VBoxSVC.exe",
}

func TestClassifyProcess(t *testing.T) {
	cases := []struct {
		name  string
		view  []string
		found bool
		known bool
	}{
		{"完整枚举且找到了", append(normalView, "ensp_client.exe"), true, true},
		{"完整枚举但没找到：可以下结论", normalView, false, true},
		{"受限枚举且没找到：不能下结论", sandboxedView, false, false},
		{"受限枚举但找到了：仍然可信", append(sandboxedView, "eNSP_Client.exe"), true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			found, known := classifyProcess(c.view, enspProcess)
			if found != c.found || known != c.known {
				t.Fatalf("得到 found=%v known=%v，应为 found=%v known=%v", found, known, c.found, c.known)
			}
		})
	}
	// 一个进程都没列出来（枚举彻底失败）同样是未知
	if found, known := classifyProcess(nil, enspProcess); found || known {
		t.Errorf("空结果应为未知，得到 found=%v known=%v", found, known)
	}
}

// 真实枚举：测试程序自己一定能被自己看到；不存在的进程不应被找到。
func TestProcessVisibleSelf(t *testing.T) {
	self := filepath.Base(os.Args[0])
	found, known := processVisible(self)
	if !found || !known {
		t.Fatalf("应能看到自己（%s），得到 found=%v known=%v", self, found, known)
	}
	if found, _ := processVisible("no-such-process-zz-check.exe"); found {
		t.Error("不存在的进程不应被找到")
	}
}

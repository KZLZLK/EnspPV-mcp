package trace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLogAndRecent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.jsonl")
	r, err := Open(path)
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	for _, e := range []Entry{
		{Device: "R1", Port: 2000, Command: "sysname R1"},
		{Device: "R1", Port: 2000, Command: "bad-cmd", IsError: true},
		{Device: "R2", Port: 2001, Command: "sysname R2"},
	} {
		if err := r.Log(e); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
	}
	all, err := r.Recent(0)
	if err != nil || len(all) != 3 {
		t.Fatalf("应读回 3 条，实际 %d (%v)", len(all), err)
	}
	if all[0].Time == "" {
		t.Error("时间应自动填上")
	}
	last2, _ := r.Recent(2)
	if len(last2) != 2 || last2[1].Command != "sysname R2" {
		t.Errorf("Recent(2) 应为最后两条: %+v", last2)
	}
	stats := Summarize(all)
	if len(stats) != 2 || stats[0].Device != "R1" || stats[0].Total != 2 || stats[0].Errors != 1 || stats[1].Total != 1 {
		t.Errorf("汇总不对: %+v", stats)
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.jsonl")
	r := &Recorder{path: path, maxBytes: 10}
	if err := r.Log(Entry{Device: "R1", Command: "aaa"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Log(Entry{Device: "R1", Command: "bbb"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("超过上限后应生成 .1 备份: %v", err)
	}
}

func TestRedactAndSummarizeByPort(t *testing.T) {
	cases := map[string]string{
		"security wpa-wpa2 psk pass-phrase Example@123 aes": "security wpa-wpa2 psk pass-phrase ****** aes",
		"local-user admin password simple admin":            "local-user admin password ******",
		"set authentication password cipher abc123":         "set authentication password ******",
		"snmp-agent community read public":                  "snmp-agent community ******",
		"sysname R1":                                        "sysname R1",
		"ip address 10.1.1.1 255.255.255.0":                 "ip address 10.1.1.1 255.255.255.0",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q，应为 %q", in, got, want)
		}
	}

	dir := t.TempDir()
	r, err := Open(filepath.Join(dir, "c.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Log(Entry{Device: "AC1", Port: 2000, Command: "security wpa-wpa2 psk pass-phrase Example@123 aes", Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.Log(Entry{Device: "2000", Port: 2000, Command: "sysname AC1"}); err != nil {
		t.Fatal(err)
	}
	all, _ := r.Recent(10)
	if len(all) != 2 || all[0].Command != "security wpa-wpa2 psk pass-phrase ****** aes" || !all[0].Confirmed {
		t.Errorf("留痕应脱敏并保留 confirmed: %+v", all)
	}
	stats := Summarize(all)
	if len(stats) != 1 || stats[0].Port != 2000 || stats[0].Device != "AC1" || stats[0].Total != 2 {
		t.Errorf("同端口不同写法应合并为一条且优先用设备名: %+v", stats)
	}
	// 端口为 0 时按设备名分组
	stats2 := Summarize([]Entry{{Device: "X", Command: "a"}, {Device: "Y", Command: "b"}, {Device: "X", Command: "c"}})
	if len(stats2) != 2 || stats2[0].Total != 2 || stats2[1].Total != 1 {
		t.Errorf("无端口记录应按设备名分组: %+v", stats2)
	}
}

func TestOpenMissingDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "deep", "c.jsonl")
	if _, err := Open(path); err != nil {
		t.Fatalf("应自动创建目录: %v", err)
	}
	entries, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := entries.Recent(10)
	if err != nil || len(got) != 0 {
		t.Errorf("空文件应返回空结果: %v %v", got, err)
	}
}

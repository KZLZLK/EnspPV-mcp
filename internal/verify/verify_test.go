package verify

import (
	"errors"
	"testing"
)

func fakeExec(outputs map[string]string) Executor {
	return func(target, command string) (string, error) {
		if err, ok := outputs[target+"|"+command]; ok && err == "ERR" {
			return "", errors.New("连接失败")
		}
		return outputs[target+"|"+command], nil
	}
}

func TestRunChecks(t *testing.T) {
	ex := fakeExec(map[string]string{
		"R1|display ip pool":        "Pool-name : LAN3\nTotal : 2\n192.168.3.254 Dynamic",
		"R1|display current-config": "sysname R1\ndhcp enable",
		"R2|display ip pool":        "ERR",
		"R3|":                       "",
	})
	checks := []Check{
		{Target: "R1", Command: "display ip pool", Expect: Expect{Contains: "192.168.3.254"}},
		{Target: "R1", Command: "display ip pool", Expect: Expect{Contains: "不存在的内容"}},
		{Target: "R1", Command: "display current-config", Expect: Expect{Regex: `sysname\s+R1`}},
		{Target: "R1", Command: "display current-config", Expect: Expect{NotContains: "bad"}},
		{Target: "R1", Command: "display ip pool", Expect: Expect{MinCount: &MinCount{Pattern: "192.168", AtLeast: 2}}},
		{Target: "R1", Command: "display ip pool", Expect: Expect{MinCount: &MinCount{Pattern: "192.168", AtLeast: 3}}},
		{Target: "R2", Command: "display ip pool", Expect: Expect{Contains: "x"}},
		{Target: "R3", Expect: Expect{Reachable: true}},
	}
	res := Run(ex, checks)
	want := []bool{true, false, true, true, false, false, false, true}
	for i, w := range want {
		if res[i].Pass != w {
			t.Errorf("第 %d 条应为 %v，实际 %v（%s）", i+1, w, res[i].Pass, res[i].Detail)
		}
	}
	if res[1].Detail == "" || res[6].Detail == "" {
		t.Error("失败项应有说明")
	}
	passed, total := Summary(res)
	if passed != 4 || total != 8 {
		t.Errorf("Summary 应为 4/8，实际 %d/%d", passed, total)
	}
	if len([]rune(res[0].Output)) > 301 {
		t.Error("回显摘要应截断")
	}
}

func TestBadRegex(t *testing.T) {
	res := Run(fakeExec(map[string]string{"R1|cmd": "x"}), []Check{{Target: "R1", Command: "cmd", Expect: Expect{Regex: "("}}})
	if res[0].Pass || res[0].Detail == "" {
		t.Errorf("写错的正则应判失败并说明: %+v", res[0])
	}
}

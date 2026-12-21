package batch

import (
	"strings"
	"testing"

	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

func TestRunMixedResults(t *testing.T) {
	d1 := vrp.NewMockServer(vrp.MockConfig{Name: "R1"})
	d2 := vrp.NewMockServer(vrp.MockConfig{Name: "R2"})
	d3 := vrp.NewMockServer(vrp.MockConfig{Name: "R3"})
	defer d1.Close()
	defer d2.Close()
	defer d3.Close()

	jobs := []Job{
		{Name: "R1", Port: d1.Port(), Config: []string{"sysname R1"}},
		{Name: "R2", Port: d2.Port(), Config: []string{"sysname R2", "bad-cmd"}},
		{Name: "R3", Port: d3.Port(), Config: []string{"sysname R3"}, Save: true},
	}
	res := Run(jobs, 2)
	if len(res) != 3 {
		t.Fatalf("结果条数应为 3，实际 %d", len(res))
	}
	if !res[0].OK || res[0].Applied != 1 {
		t.Errorf("R1 应成功且生效 1 条: %+v", res[0])
	}
	if res[1].OK || !res[1].Stopped || res[1].FailedCommand != "bad-cmd" {
		t.Errorf("R2 应停在 bad-cmd: %+v", res[1])
	}
	if !strings.Contains(res[1].FailedOutput, "错误") && !strings.Contains(res[1].FailedOutput, "Unrecognized") {
		t.Errorf("R2 的失败回显应包含设备报错: %q", res[1].FailedOutput)
	}
	if !res[2].OK || !res[2].Saved {
		t.Errorf("R3 应成功并保存: %+v", res[2])
	}
	if res[0].DurationMs < 0 || res[0].Name != "R1" || res[0].Port != d1.Port() {
		t.Errorf("结果字段不对: %+v", res[0])
	}
}

func TestRunConnectError(t *testing.T) {
	// 用一个确定没人监听的端口
	d := vrp.NewMockServer(vrp.MockConfig{Name: "X"})
	port := d.Port()
	d.Close()
	res := Run([]Job{{Name: "X", Port: port, Config: []string{"sysname X"}}}, 1)
	if len(res) != 1 || res[0].OK || res[0].Err == "" {
		t.Fatalf("连不上时应返回带错误的结果: %+v", res)
	}
	if !strings.Contains(Format(res[0]), "FAIL") {
		t.Errorf("Format 应标出 FAIL: %s", Format(res[0]))
	}
}

func TestAnswerConfirmAndLines(t *testing.T) {
	d := vrp.NewMockServer(vrp.MockConfig{Name: "AC1"})
	defer d.Close()
	res := Run([]Job{{
		Name: "AC1", Port: d.Port(),
		Config:        []string{"confirm-cmd", "sysname AC1"},
		AnswerConfirm: true,
	}}, 1)
	if len(res) != 1 || !res[0].OK || res[0].Applied != 2 || res[0].Confirmed != 1 {
		t.Fatalf("开启 AnswerConfirm 后应成功并统计确认次数: %+v", res)
	}
	if len(res[0].Lines) != 2 || !res[0].Lines[0].Confirmed || res[0].Lines[1].Command != "sysname AC1" {
		t.Errorf("Lines 应只包含实际执行过的行: %+v", res[0].Lines)
	}
	if d.Confirms() != 1 {
		t.Errorf("设备应收到 1 次 y，实际 %d", d.Confirms())
	}

	// 认证设备：通过 Job 的凭据连接
	auth := vrp.NewMockServer(vrp.MockConfig{Name: "SW1", User: "admin", Pass: "huawei@123"})
	defer auth.Close()
	res2 := Run([]Job{{Name: "SW1", Port: auth.Port(), Username: "admin", Password: "huawei@123", Config: []string{"sysname SW1"}}}, 1)
	if len(res2) != 1 || !res2[0].OK {
		t.Fatalf("带凭据的批量下发应成功: %+v", res2)
	}
}

func TestConcurrencyDefault(t *testing.T) {
	if got := len(Run(nil, 0)); got != 0 {
		t.Errorf("空任务应返回空结果，实际 %d", got)
	}
}

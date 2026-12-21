// Package batch 并发向多台设备下发配置：单台失败不影响其他设备。
// 文件职责：多台设备并发下发配置。
//
// 设计要点：
//   - Run 用固定大小的信号量控制并发数（默认 4，上限 16），每个 Job 独立连接、互不影响；
//   - 每台设备的结果（Result）包含：是否成功、生效条数、停在哪条命令、失败回显、保存结果、
//     自动应答确认框次数，以及实际执行过的行（Lines，供上层写留痕，json 不输出）；
//   - 保存走 vrp.SaveWithRetry：中途停止时不保存；遇到 System is busy 自动退避重试。
package batch

import (
	"fmt"
	"sync"
	"time"

	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

// Job 是一台设备的下发任务。
type Job struct {
	Name          string   // 设备名（仅用于结果标识）
	Port          int      // console 端口
	Username      string   // console 用户名（需要认证时）
	Password      string   // console 密码（需要认证时）
	Config        []string // 配置行
	Save          bool     // 下发成功后是否保存
	AnswerConfirm bool     // 遇到 [y/n] 确认框自动答 y
}

// Result 是一台设备的执行结果。
type Result struct {
	Name          string           `json:"name"`
	Port          int              `json:"port"`
	OK            bool             `json:"ok"`
	Applied       int              `json:"applied"`           // 生效的命令条数
	Stopped       bool             `json:"stopped,omitempty"` // 是否因报错提前停止
	FailedCommand string           `json:"failedCommand,omitempty"`
	FailedOutput  string           `json:"failedOutput,omitempty"`
	Err           string           `json:"err,omitempty"`   // 连接/通信错误
	Notes         []string         `json:"notes,omitempty"` // 登录时替调用方应答的固定提问
	Saved         bool             `json:"saved,omitempty"`
	SaveError     string           `json:"saveError,omitempty"`
	SaveBusy      bool             `json:"saveBusy,omitempty"`
	SaveRetries   int              `json:"saveRetries,omitempty"`
	Confirmed     int              `json:"confirmed,omitempty"` // 自动应答确认框的次数
	Lines         []vrp.LineResult `json:"-"`                   // 实际执行过的行（供命令留痕用）
	DurationMs    int64            `json:"durationMs"`
}

// Run 并发执行所有任务，返回与 jobs 同序的结果。concurrency<=0 时默认 4，上限 16。
func Run(jobs []Job, concurrency int) []Result {
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > 16 {
		concurrency = 16
	}
	results := make([]Result, len(jobs))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			results[idx] = runOne(jobs[idx])
		}(i)
	}
	wg.Wait()
	return results
}

func runOne(j Job) Result {
	start := time.Now()
	r := Result{Name: j.Name, Port: j.Port}
	sess, err := vrp.Connect(vrp.Options{Port: j.Port, Username: j.Username, Password: j.Password})
	if err != nil {
		r.Err = err.Error()
		r.DurationMs = time.Since(start).Milliseconds()
		return r
	}
	defer sess.Close()
	r.Notes = sess.Notes()
	// 下发配置：PushConfigOpts 内部会先逐级 return 回用户视图，再进系统视图逐行执行。
	// Lines 保存实际执行过的行（连接失败或提前停止后没下发的行不在里面），供上层写留痕。
	lines, stopped := sess.PushConfigOpts(j.Config, vrp.PushOptions{StopOnError: true, AllowConfirm: j.AnswerConfirm})
	r.Lines = lines
	applied := 0
	for _, lr := range lines {
		if lr.Confirmed {
			r.Confirmed++
		}
		if lr.IsError || lr.Err != "" {
			if r.FailedCommand == "" {
				r.FailedCommand = lr.Command
				r.FailedOutput = firstNonEmpty(lr.Output, lr.Err)
			}
			if lr.Err != "" {
				r.Err = lr.Err
			}
			break
		}
		applied++
	}
	r.Applied = applied
	r.Stopped = stopped
	// 只有"没有中途停止且没有通信错误"才保存；SaveWithRetry 会自动回用户视图并处理 busy 重试。
	if j.Save && !stopped && r.Err == "" {
		so := sess.SaveWithRetry(3, 2*time.Second)
		r.Saved = so.Saved
		r.SaveBusy = so.Busy
		r.SaveRetries = so.RetryCount
		if !r.Saved {
			r.SaveError = firstNonEmpty(so.LastError, "保存未成功")
		}
	}
	r.OK = r.Err == "" && !stopped && (!j.Save || r.Saved)
	r.DurationMs = time.Since(start).Milliseconds()
	return r
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func lastLine(s string) string {
	lines := splitNonEmpty(s)
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

func splitNonEmpty(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		if r != '\r' {
			cur += string(r)
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// Format 给出一条便于人读的单台结果说明。
func Format(r Result) string {
	status := "OK"
	if !r.OK {
		status = "FAIL"
	}
	s := fmt.Sprintf("[%s] %s（端口 %d）：生效 %d 条，耗时 %d ms", status, r.Name, r.Port, r.Applied, r.DurationMs)
	if r.Stopped && r.FailedCommand != "" {
		s += fmt.Sprintf("；停在 %q", r.FailedCommand)
	}
	if r.Err != "" {
		s += "；错误：" + r.Err
	}
	if r.SaveError != "" {
		s += "；保存失败：" + r.SaveError
	}
	return s
}

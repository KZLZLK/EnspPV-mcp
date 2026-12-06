// Package batch 并发向多台设备下发配置：单台失败不影响其他设备。
package batch

import (
	"fmt"
	"sync"
	"time"

	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

// Job 是一台设备的下发任务。
type Job struct {
	Name   string   // 设备名（仅用于结果标识）
	Port   int      // console 端口
	Config []string // 配置行
	Save   bool     // 下发成功后是否保存
}

// Result 是一台设备的执行结果。
type Result struct {
	Name          string   `json:"name"`
	Port          int      `json:"port"`
	OK            bool     `json:"ok"`
	Applied       int      `json:"applied"`           // 生效的命令条数
	Stopped       bool     `json:"stopped,omitempty"` // 是否因报错提前停止
	FailedCommand string   `json:"failedCommand,omitempty"`
	FailedOutput  string   `json:"failedOutput,omitempty"`
	Err           string   `json:"err,omitempty"`   // 连接/通信错误
	Notes         []string `json:"notes,omitempty"` // 登录时替调用方应答的固定提问
	Saved         bool     `json:"saved,omitempty"`
	SaveError     string   `json:"saveError,omitempty"`
	DurationMs    int64    `json:"durationMs"`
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
	sess, err := vrp.Connect(vrp.Options{Port: j.Port})
	if err != nil {
		r.Err = err.Error()
		r.DurationMs = time.Since(start).Milliseconds()
		return r
	}
	defer sess.Close()
	r.Notes = sess.Notes()
	lines, stopped := sess.PushConfig(j.Config, true)
	applied := 0
	for _, lr := range lines {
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
	if j.Save && !stopped && r.Err == "" {
		out, serr := sess.Save()
		r.Saved = serr == nil && vrp.IsSaveSuccess(out)
		if !r.Saved {
			r.SaveError = firstNonEmpty(errText(serr), lastLine(out), "保存未成功")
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

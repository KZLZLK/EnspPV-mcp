// Package verify 按规则判定实验是否真的做对了：逐条检查设备回显，给出 PASS / FAIL。
// 文件职责：规则式实验验收引擎。
//
// 一条 Check = 目标设备 + 命令 + 期望（Expect）。本包只负责"拿到回显后怎么判"，
// 真正连设备执行命令由调用方注入的 Executor 完成（便于单测用假执行器）。
//
// 判定规则：
//   - Contains / NotContains / Regex / NotRegex / MinCount 同时生效（AND）；
//   - Reachable：nil 不检查；true 要求能连上并执行成功；false 要求连不上（目标不存在不算不可达）；
//   - 正则写错、连接失败都会判 FAIL 并在 Detail 里写明原因。
package verify

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUnknownTarget 表示目标设备不存在/未注册。它不算"设备不可达"，不能被 reachable:false 判成通过。
var ErrUnknownTarget = errors.New("目标设备不存在")

// Executor 在目标设备上执行一条命令并返回回显；command 为空表示只要求能连上。
type Executor func(target, command string) (string, error)

// Check 是一条验收规则。
type Check struct {
	Target  string `json:"target"`            // 设备名或 console 端口
	Command string `json:"command,omitempty"` // 要执行的命令（reachable 时可留空）
	Expect  Expect `json:"expect"`
}

// Expect 是期望。多个条件同时生效（AND）。
type Expect struct {
	Contains    string    `json:"contains,omitempty"`
	NotContains string    `json:"notContains,omitempty"`
	Regex       string    `json:"regex,omitempty"`
	NotRegex    string    `json:"notRegex,omitempty"`
	MinCount    *MinCount `json:"minCount,omitempty"`
	// Reachable：nil = 不检查；true = 必须能连上并执行成功；false = 必须连不上（连上判失败）。
	Reachable *bool `json:"reachable,omitempty"`
}

// MinCount 要求某个模式至少出现 AtLeast 次。
type MinCount struct {
	Pattern string `json:"pattern"`
	AtLeast int    `json:"atLeast"`
}

// Result 是一条规则的判定结果。
type Result struct {
	Check
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
	Output string `json:"output,omitempty"` // 回显摘要（最多 300 字）
}

// Run 依次执行规则（顺序执行：设备控制台本身不适合并发抢同一个端口）。
func Run(ex Executor, checks []Check) []Result {
	out := make([]Result, 0, len(checks))
	for _, c := range checks {
		out = append(out, runOne(ex, c))
	}
	return out
}

func runOne(ex Executor, c Check) Result {
	r := Result{Check: c}
	text, err := ex(c.Target, c.Command)
	if err != nil {
		if errors.Is(err, ErrUnknownTarget) {
			r.Detail = "目标设备不存在：" + err.Error()
			return r
		}
		if c.Expect.Reachable != nil && !*c.Expect.Reachable {
			r.Pass = true
			r.Detail = "设备不可达（符合期望）"
			return r
		}
		r.Detail = "连接或执行失败：" + err.Error()
		return r
	}
	if c.Expect.Reachable != nil && !*c.Expect.Reachable {
		r.Detail = "设备可达，但期望不可达"
		return r
	}
	r.Output = truncate(text, 300)
	var fails []string
	if c.Expect.Contains != "" && !strings.Contains(text, c.Expect.Contains) {
		fails = append(fails, fmt.Sprintf("回显里没有 %q", c.Expect.Contains))
	}
	if c.Expect.NotContains != "" && strings.Contains(text, c.Expect.NotContains) {
		fails = append(fails, fmt.Sprintf("回显里出现了不该有的 %q", c.Expect.NotContains))
	}
	if c.Expect.Regex != "" {
		if re, err := regexp.Compile(c.Expect.Regex); err != nil {
			fails = append(fails, "正则写错了："+err.Error())
		} else if !re.MatchString(text) {
			fails = append(fails, "回显不匹配正则 "+c.Expect.Regex)
		}
	}
	if c.Expect.NotRegex != "" {
		if re, err := regexp.Compile(c.Expect.NotRegex); err != nil {
			fails = append(fails, "正则写错了："+err.Error())
		} else if re.MatchString(text) {
			fails = append(fails, "回显匹配了不该出现的正则 "+c.Expect.NotRegex)
		}
	}
	if c.Expect.MinCount != nil {
		re, err := regexp.Compile(c.Expect.MinCount.Pattern)
		if err != nil {
			fails = append(fails, "正则写错了："+err.Error())
		} else {
			n := len(re.FindAllString(text, -1))
			if n < c.Expect.MinCount.AtLeast {
				fails = append(fails, fmt.Sprintf("出现 %d 次，少于要求的 %d 次", n, c.Expect.MinCount.AtLeast))
			}
		}
	}
	r.Pass = len(fails) == 0
	r.Detail = strings.Join(fails, "；")
	return r
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Summary 给出"通过 X / 共 Y"。
func Summary(results []Result) (passed, total int) {
	for _, r := range results {
		total++
		if r.Pass {
			passed++
		}
	}
	return passed, total
}

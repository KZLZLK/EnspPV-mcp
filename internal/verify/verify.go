// Package verify 按规则判定实验是否真的做对了：逐条检查设备回显，给出 PASS / FAIL。
package verify

import (
	"fmt"
	"regexp"
	"strings"
)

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
	Reachable   bool      `json:"reachable,omitempty"`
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
		r.Detail = "连接或执行失败：" + err.Error()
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

// Package trace 记录下发过的命令（一行一条 JSON），并给出按设备的汇总。
// 用于"命令留痕"：出问题后能查清某台设备在什么时候收到过什么命令、哪条报错。
// 文件职责：命令留痕（审计日志）的写入、读取、脱敏与汇总。
//
// 留痕文件是 JSONL（一行一条 Entry），位置在 exe 同目录 data/trace/commands.jsonl：
//   - Log：追加一条记录（写入前对命令里的口令类参数做 Redact 脱敏）；文件超过 8MB 自动轮转为 .1；
//   - Recent：读取最近 limit 条；
//   - Summarize：按端口汇总（同一端口即使先后用设备名/端口号记录也会合并），统计总条数/失败条数/最后时间。
//
// 安全要点：留痕里绝不出现明文口令；凭据（console 用户名/密码）本身从不写入留痕。
package trace

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Entry 是一条命令记录。
type Entry struct {
	Time      string `json:"time"`
	Device    string `json:"device"`
	Port      int    `json:"port"`
	Command   string `json:"command"`
	IsError   bool   `json:"isError,omitempty"`
	Err       string `json:"err,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"` // 下发时自动应答过 [Y/N] 确认框
}

// 留痕脱敏：配置里的口令类参数一律写成 ******，避免明文口令落盘。
var redactPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(pass-phrase)\s+\S+`), "$1 ******"},
	{regexp.MustCompile(`(?i)\b(password)\s+(?:(?:simple|cipher|irreversible-cipher)\s+)?\S+`), "$1 ******"},
	{regexp.MustCompile(`(?i)\b(secret)\s+(?:(?:simple|cipher)\s+)?\S+`), "$1 ******"},
	{regexp.MustCompile(`(?i)\b(cipher)\s+\S+`), "$1 ******"},
	{regexp.MustCompile(`(?i)\b(community)\s+(?:(?:read|write)\s+)?\S+`), "$1 ******"},
}

// Redact 返回脱敏后的命令文本（只替换口令类参数，其余原样保留）。
func Redact(cmd string) string {
	for _, p := range redactPatterns {
		cmd = p.re.ReplaceAllString(cmd, p.repl)
	}
	return cmd
}

// Stat 是按设备的汇总。
type Stat struct {
	Device   string `json:"device"`
	Port     int    `json:"port"`
	Total    int    `json:"total"`
	Errors   int    `json:"errors"`
	LastTime string `json:"lastTime"`
}

// Recorder 往一个 JSONL 文件追加记录；超过上限自动轮转一份 .1 备份。
type Recorder struct {
	path     string
	maxBytes int64
	mu       sync.Mutex
}

// DefaultMaxBytes 是单个日志文件的大小上限（8 MB）。
const DefaultMaxBytes int64 = 8 << 20

// Open 打开（或创建）留痕文件。目录不存在时创建。
func Open(path string) (*Recorder, error) {
	if path == "" {
		return nil, fmt.Errorf("留痕文件路径不能为空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("无法创建留痕目录: %w", err)
	}
	return &Recorder{path: path, maxBytes: DefaultMaxBytes}, nil
}

// Path 返回留痕文件路径。
func (r *Recorder) Path() string { return r.path }

// Log 追加一条记录。命令里的口令类参数先脱敏再落盘。
func (r *Recorder) Log(e Entry) error {
	if e.Time == "" {
		e.Time = time.Now().Format("2006-01-02 15:04:05")
	}
	e.Command = Redact(e.Command)
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if fi, statErr := os.Stat(r.path); statErr == nil && fi.Size() > r.maxBytes {
		_ = os.Remove(r.path + ".1")
		_ = os.Rename(r.path, r.path+".1")
	}
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("打开留痕文件失败: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("写留痕失败: %w", err)
	}
	return nil
}

// Recent 读取最近的 limit 条记录（limit<=0 时默认 200）。
func (r *Recorder) Recent(limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 200
	}
	f, err := os.Open(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Entry{}, nil
		}
		return nil, err
	}
	defer f.Close()
	var all []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

// Summarize 按设备汇总（保持首次出现顺序）。
// 同一端口即使先后用设备名、端口号等不同写法记录，也合并为一条；显示名优先取非纯端口号的名字。
func Summarize(entries []Entry) []Stat {
	idx := map[string]int{}
	out := []Stat{}
	for _, e := range entries {
		var k string
		switch {
		case e.Port > 0:
			k = "p:" + strconv.Itoa(e.Port)
		case e.Device != "":
			k = "d:" + e.Device
		default:
			k = "d:端口 0"
		}
		i, ok := idx[k]
		if !ok {
			name := e.Device
			if name == "" {
				name = fmt.Sprintf("端口 %d", e.Port)
			}
			idx[k] = len(out)
			out = append(out, Stat{Device: name, Port: e.Port})
			i = idx[k]
		} else if isPortName(out[i].Device) && !isPortName(e.Device) && e.Device != "" {
			out[i].Device = e.Device
		}
		out[i].Total++
		if e.IsError || e.Err != "" {
			out[i].Errors++
		}
		out[i].LastTime = e.Time
	}
	return out
}

// isPortName 判断汇总显示名是否只是端口写法（如 "2000"、"port:2000"、"端口 2000"）。
func isPortName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	t := strings.TrimPrefix(s, "port:")
	if _, err := strconv.Atoi(t); err == nil {
		return true
	}
	return strings.HasPrefix(s, "端口 ")
}

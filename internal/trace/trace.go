// Package trace 记录下发过的命令（一行一条 JSON），并给出按设备的汇总。
// 用于"命令留痕"：出问题后能查清某台设备在什么时候收到过什么命令、哪条报错。
package trace

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry 是一条命令记录。
type Entry struct {
	Time    string `json:"time"`
	Device  string `json:"device"`
	Port    int    `json:"port"`
	Command string `json:"command"`
	IsError bool   `json:"isError,omitempty"`
	Err     string `json:"err,omitempty"`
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

// Log 追加一条记录。
func (r *Recorder) Log(e Entry) error {
	if e.Time == "" {
		e.Time = time.Now().Format("2006-01-02 15:04:05")
	}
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
func Summarize(entries []Entry) []Stat {
	idx := map[string]int{}
	out := []Stat{}
	for _, e := range entries {
		k := e.Device
		if k == "" {
			k = fmt.Sprintf("端口 %d", e.Port)
		}
		i, ok := idx[k]
		if !ok {
			idx[k] = len(out)
			out = append(out, Stat{Device: k, Port: e.Port})
			i = idx[k]
		}
		out[i].Total++
		if e.IsError || e.Err != "" {
			out[i].Errors++
		}
		out[i].LastTime = e.Time
	}
	return out
}

// vrp 包：华为 VRP 控制台（eNSP console 端口）的 telnet 客户端。
//
// 连接目标固定为 127.0.0.1:port —— host 不允许由调用方指定（安全设计：
// 修复 soomkw 审计发现的"可控 telnet host"问题）。
// 文件职责：vrp 包的核心实现 —— 华为 VRP 控制台（eNSP console 端口）的 telnet 会话。
//
// 阅读顺序建议：
//  1. Connect/login      建立连接、处理认证/首次登录提问/残留分页，拿到提示符；
//  2. Exec/exec          执行单条命令；exec 内部支持按需自动应答 [y/n] 确认框；
//  3. PushConfigOpts     批量下发配置（先回用户视图 → 进系统视图 → 逐行执行）；
//  4. Save/SaveWithRetry 保存配置（回用户视图、应答确认/文件名、busy 退避重试、dir flash: 校验）；
//  5. untilPrompt/底层 IO 读取、IAC 处理、GBK 增量解码、分页翻页；
//  6. Sniff              端口嗅探（发现阶段用，不登录只读回显）。
//
// 真机实测约定（改代码前必读 docs/开发指南.md 第 4 节）：
//   - 行结束只发 CR（\r）：eNSP 控制台把 CR 和 LF 各算一次回车；
//   - 设备回显是 GBK，且可能被 TCP 分片拆开（absorbGBK 做增量解码）；
//   - 长输出会停在 "---- More ----"（AR 控制台不接受 screen-length 0），需自动发空格翻页；
//   - 当前视图跨连接保留：新连接可能停在 [xxx] 系统/WLAN 子视图，操作前需 EnsureUserView；
//   - 所有拨号目标硬编码 127.0.0.1，host 不接受外部参数（安全约束）。
package vrp

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"
)

// wakeDelay：连接后控制台保持静默多久就补发一个回车。
// 真机常见行为：新连接不回显任何内容，直到收到回车才出现提示符。
const wakeDelay = 400 * time.Millisecond

// ErrNeedsInput：设备停在交互确认（如 [Y/N]）上等待输入。
// Exec 不代用户应答确认框，遇到即中止并返回此错误（可用 errors.Is 判定）。
var ErrNeedsInput = errors.New("设备在等待交互输入（确认框），本工具不自动应答")

// Options 建立一次 console 会话的参数。
type Options struct {
	Port        int           // eNSP console 端口（2000 起）
	Username    string        // console 需要用户名认证时填写
	Password    string        // 仅密码或用户名+密码认证时填写
	NewPassword string        // 设备要求首次设置/修改密码时填写
	ReadTimeout time.Duration // 单步等待提示符的超时，默认 10s
}

// LineResult 是配置下发的单条结果。
type LineResult struct {
	Command       string `json:"command"`
	Output        string `json:"output"`
	IsError       bool   `json:"isError,omitempty"`       // VRP 报错行（命令未生效）
	Err           string `json:"err,omitempty"`           // 通信层错误（超时/断连/等待交互输入）
	Confirmed     bool   `json:"confirmed,omitempty"`     // 该行触发了 [Y/N] 确认框并已自动答 y
	ConfirmPrompt string `json:"confirmPrompt,omitempty"` // 自动应答过的确认框原文
}

// Session 是与一台设备的 console 会话。
type Session struct {
	conn    net.Conn
	opts    Options
	raw     []byte // IAC 剥离后待 GBK 解码的尾部（含跨分片的多字节字符）
	gbkTail []byte
	text    string   // 当前累积的解码文本
	prompt  string   // 最近一次观测到的提示符
	notes   []string // 登录时替调用方应答固定提问的说明（见 Notes）
}

var (
	promptRe      = regexp.MustCompile(`^(<[^<>\r\n]+>|\[[^\]\r\n]+\])$`)
	interactiveRe = regexp.MustCompile(`(?i)\[\s*(y/n|n/y|yes/no|y/n/c)\s*\]`)
	// 只有纯二选一的确认框（[y/n]、[n/y]、[yes/no]）才允许自动答 y；[y/n/c] 这类三选一不代答。
	yesNoRe    = regexp.MustCompile(`(?i)\[\s*(y/n|n/y|yes/no)\s*\]`)
	usernameRe = regexp.MustCompile(`(?im)^User ?name ?:`)
	passwordRe = regexp.MustCompile(`(?im)^(Pass ?word ?:|Enter password ?:)`)
	newPassRe  = regexp.MustCompile(`(?im)^(Enter|Configure|Please)[^\r\n]*[Pp]assword ?:`)
	authFailRe = regexp.MustCompile(`(?i)(authentication fail|login invalid|认证失败|密码错误)`)
	// "是否停止 Auto-Config"提问的行尾：[y/n] 或 [y/n]:。后面不能再有字符——
	// 一旦出现 y/n 的回显，说明已经作答，不能重复应答。
	autoConfigTailRe = regexp.MustCompile(`(?i)\[\s*y/n\s*\]\s*:?\s*$`)
	// 分页提示：设备每显示一屏就停在 "  ---- More ----" 等按键（AR 路由器的控制台不接受
	// screen-length 0 temporary，长输出必然分页）
	pagingMarkRe = regexp.MustCompile(`[ \t]*-{4,}[ \t]*More[ \t]*-{4,}[ \t]*`)
	// 终端控制序列（ESC[…）：设备翻页时用它擦掉 More 标记
	csiRe = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")
	// VRP 报错行：VRP5 多为 "Error: ..."，CE(VRP8) 为 "% ..."；
	// 部分版本不带前缀，但都带 "found at '^' position" 定位标记。
	vrpErrorRe = regexp.MustCompile(`(?im)(^\s*(Error:|错误|%)|found at '\^' position)`)
	confirmRe  = regexp.MustCompile(`(?im)(Are you sure|\[Y/N\]|\(y/n\)|确定)`)
	// AC6605 的 save 可能先返回 System is busy，过一会儿才真正写入：只有明确收到这句话才重试。
	busyRe     = regexp.MustCompile(`(?i)system is busy|execute this command after a while`)
	filenameRe = regexp.MustCompile(`(?i)(file name|文件名|\*\.cfg)`)
	saveOKRe   = regexp.MustCompile(`(?i)(saved successfully|save the configuration successfully|保存成功)`)
)

// IsErrorOutput 判断一条命令的回显是否为 VRP 报错。
func IsErrorOutput(out string) bool { return vrpErrorRe.MatchString(out) }

// IsSaveSuccess 判断 save 回显是否带有成功标记。
func IsSaveSuccess(out string) bool { return saveOKRe.MatchString(out) }

// Connect 建立会话：连接 → 登录（如需）→ 关闭分页。
func Connect(opts Options) (*Session, error) {
	if opts.ReadTimeout <= 0 {
		opts.ReadTimeout = 10 * time.Second
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", opts.Port), 3*time.Second)
	if err != nil {
		return nil, fmt.Errorf("连接 127.0.0.1:%d 失败: %w", opts.Port, err)
	}
	s := &Session{conn: conn, opts: opts}
	if err := s.login(); err != nil {
		conn.Close()
		return nil, err
	}
	// 关闭分页（screen-length 0 temporary，仅当前会话生效）。失败不致命。
	_, _ = s.Exec("screen-length 0 temporary")
	return s, nil
}

// Close 关闭 console 连接。
func (s *Session) Close() error { return s.conn.Close() }

// Notes 返回本次会话中程序替调用方应答固定提问的说明（如"已停止 Auto-Config"）。
func (s *Session) Notes() []string { return append([]string(nil), s.notes...) }

func (s *Session) note(text string) {
	for _, n := range s.notes {
		if n == text {
			return
		}
	}
	s.notes = append(s.notes, text)
}

// Prompt 返回最近观测到的提示符。
func (s *Session) Prompt() string { return s.prompt }

// ---------- 登录 ----------

// login 等到提示符为止。认证提示按参数应答；缺凭据/凭据错误立即报明确错误，
// 不空等到超时。控制台静默时补发一个回车唤醒提示符。
func (s *Session) login() error {
	start := time.Now()
	deadline := start.Add(s.opts.ReadTimeout)
	nudged := false
	passTries := 0
	autoCfgTries := 0
	moreTries := 0
	for time.Now().Before(deadline) {
		if err := s.readCycle(); err != nil {
			return fmt.Errorf("登录阶段连接中断: %w（设备回显: %.200q）", err, oneLine(s.text))
		}
		clean := strings.ReplaceAll(s.text, "\r", "")
		// 上一次长输出可能把设备留在 ---- More ---- 分页提示上（控制台状态跨连接保留）：
		// 此时设备不会给提示符，直接发命令会被当成翻页按键。先发 q 退出分页再看提示符。
		if pagingMarkRe.MatchString(lastLine(clean)) {
			if moreTries >= 3 {
				return errors.New("设备停在 ---- More ---- 分页提示上，自动清理未成功")
			}
			moreTries++
			s.resetText()
			_ = s.writeLine("q")
			s.note("已清理设备残留的 ---- More ---- 分页提示")
			continue
		}
		switch {
		case asksAutoConfig(clean):
			// 全新开机的 AR 路由器在给出命令行之前必问这一句，不停掉 Auto-Config 就无法配置；
			// 模拟器里也没有可用的自动配置服务器，应答 y 是唯一可行的选择。如实记入 Notes。
			if autoCfgTries >= 2 {
				return errors.New("设备反复询问是否停止 Auto-Config，未能进入命令行")
			}
			autoCfgTries++
			s.resetText()
			s.writeLine("y")
			s.note("已应答 y 停止 Auto-Config（全新开机路由器的首次登录提问）")
			continue
		case authFailRe.MatchString(clean):
			return errors.New("认证失败：用户名或密码错误")
		case usernameRe.MatchString(clean):
			if s.opts.Username == "" {
				return errors.New("设备要求用户名 + 密码认证：请在调用参数里提供 username 和 password")
			}
			s.resetText()
			s.writeLine(s.opts.Username)
			continue
		case passwordRe.MatchString(clean):
			if s.opts.Password == "" {
				return errors.New("设备要求密码认证：请在调用参数里提供 password")
			}
			// 同一密码提示最多应答两次：再次出现说明密码错误，避免反复重试
			if passTries >= 2 {
				return errors.New("认证失败：用户名或密码错误")
			}
			passTries++
			s.resetText()
			s.writeLine(s.opts.Password)
			continue
		case newPassRe.MatchString(clean):
			if s.opts.NewPassword == "" {
				return errors.New("设备要求设置新密码（首次登录/密码过期）：请先在 eNSP 自带的 CLI 窗口登录一次并完成改密，再重试")
			}
			s.resetText()
			s.writeLine(s.opts.NewPassword)
			continue
		}
		if p, ok := matchPrompt(clean); ok {
			s.prompt = p
			return nil
		}
		// 控制台静默（等按键才回显提示符）：稍候补发一个回车唤醒
		if !nudged && time.Since(start) >= wakeDelay {
			_ = s.writeLine("")
			nudged = true
		}
		time.Sleep(15 * time.Millisecond)
	}
	msg := fmt.Sprintf("登录超时：未等到提示符（设备回显: %.200q）", oneLine(s.text))
	if strings.Contains(oneLine(s.text), "#") {
		msg += "；设备可能仍在启动（回显只有 # 之类），等图标变绿、提示符出现后再重试"
	}
	return errors.New(msg)
}

// EnsureUserView 确保会话处于用户视图（提示符 <...>）。
// eNSP 控制台的当前视图跨连接保留：上次若停在系统视图或 WLAN 子视图（提示符以 [ 开头），
// 直接发 system-view/save 会报 Unrecognized/Incomplete command，所以先逐级 return 回用户视图。
func (s *Session) EnsureUserView() error {
	for i := 0; i < 6; i++ {
		p := strings.TrimSpace(s.prompt)
		if p == "" {
			return nil
		}
		if strings.HasPrefix(p, "<") && strings.HasSuffix(p, ">") {
			return nil
		}
		if _, err := s.Exec("return"); err != nil {
			return fmt.Errorf("无法回到用户视图：%v", err)
		}
	}
	return fmt.Errorf("连续 return 后仍未回到用户视图（当前提示符 %q）", s.prompt)
}

// ---------- 命令执行 ----------

// Exec 执行一条命令并返回回显（已去掉命令回显行与尾部提示符行）。
// 命令触发 [Y/N] 等确认框时立即返回 ErrNeedsInput，不代用户应答。
func (s *Session) Exec(cmd string) (string, error) {
	out, _, err := s.exec(cmd, false)
	return out, err
}

// exec 执行一条命令。allowConfirm=true 时，遇到纯二选一的确认框（[y/n]、[n/y]、[yes/no]）
// 自动答 y 并继续等提示符；每条命令最多自动应答 3 次，[y/n/c] 三选一不代答。
// 返回的命令回显保留确认框原文（便于留痕与排查），confirms 是已应答的确认框文本列表。
func (s *Session) exec(cmd string, allowConfirm bool) (out string, confirms []string, err error) {
	s.resetText()
	if err := s.writeLine(cmd); err != nil {
		return "", nil, err
	}
	var pre strings.Builder
	const maxConfirms = 3
	for {
		text, prompt, e := s.untilPrompt(s.opts.ReadTimeout)
		if e == nil {
			s.prompt = prompt
			return cleanOutput(cmd, pre.String()+text, prompt), confirms, nil
		}
		if !errors.Is(e, ErrNeedsInput) {
			return pre.String() + text, confirms, e
		}
		line := lastLine(text)
		if allowConfirm && interactiveRe.MatchString(line) && !yesNoRe.MatchString(line) {
			return pre.String() + text, confirms, fmt.Errorf("%w：三选一确认框无法自动代答，请人工处理（设备停在 %q）", ErrNeedsInput, line)
		}
		if allowConfirm && yesNoRe.MatchString(line) && len(confirms) >= maxConfirms {
			return pre.String() + text, confirms, fmt.Errorf("%w：连续确认框超过自动应答上限（%d 次），已停止，请人工处理（设备停在 %q）", ErrNeedsInput, maxConfirms, line)
		}
		if !allowConfirm || !yesNoRe.MatchString(line) {
			return pre.String() + text, confirms, e
		}
		// 记下确认框之前的回显，只清已解码文本（不清 gbkTail，避免截断跨包的多字节字符），
		// 发 y 后继续等提示符；y 的回显行不会被误判为新的确认框。
		pre.WriteString(text)
		pre.WriteString("\n")
		s.text = ""
		confirms = append(confirms, strings.TrimSpace(line))
		if werr := s.writeLine("y"); werr != nil {
			return pre.String(), confirms, werr
		}
	}
}

// PushOptions 是配置下发的选项。
type PushOptions struct {
	StopOnError  bool // 遇到 VRP 报错行即停止
	AllowConfirm bool // 遇到 [y/n] 确认框自动答 y 继续（默认 false：中止并报告）
}

// PushConfig 逐条下发配置（自动进入系统视图），默认不代答确认框。
func (s *Session) PushConfig(lines []string, stopOnError bool) ([]LineResult, bool) {
	return s.PushConfigOpts(lines, PushOptions{StopOnError: stopOnError})
}

// PushConfigOpts 逐条下发配置（自动进入系统视图）。
// 已生效配置不回滚、不自动保存；以 # 开头的行视为注释/分段标记，跳过不下发。
func (s *Session) PushConfigOpts(lines []string, opt PushOptions) ([]LineResult, bool) {
	// 视图跨连接保留：先确保回到用户视图，否则在 [xxx] 或 WLAN 子视图下 system-view 会报错。
	if err := s.EnsureUserView(); err != nil {
		return []LineResult{{Command: "system-view", Err: err.Error()}}, true
	}
	if out, err := s.Exec("system-view"); err != nil {
		return []LineResult{{Command: "system-view", Output: out, Err: err.Error()}}, true
	} else if IsErrorOutput(out) {
		return []LineResult{{Command: "system-view", Output: out, IsError: true}}, true
	}
	results := []LineResult{}
	stopped := false
	commErr := false
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		out, confirms, err := s.exec(ln, opt.AllowConfirm)
		r := LineResult{Command: ln, Output: out}
		if len(confirms) > 0 {
			r.Confirmed = true
			r.ConfirmPrompt = strings.Join(confirms, " | ")
		}
		if err != nil {
			// 通信层错误：会话状态已不可靠，后续命令不再下发
			r.Err = err.Error()
			results = append(results, r)
			stopped, commErr = true, true
			break
		}
		r.IsError = IsErrorOutput(out)
		results = append(results, r)
		if r.IsError && opt.StopOnError {
			stopped = true
			break
		}
	}
	// 尽力回到用户视图（return 在部分型号上不可用，失败可接受）
	if !commErr {
		_ = s.EnsureUserView()
	}
	return results, stopped
}

// SaveOutcome 是一次保存（含重试）的结构化结果。
type SaveOutcome struct {
	Output     string // 最后一次 save 的原始回显
	Saved      bool   // 回显里出现成功标记
	Busy       bool   // 是否遇到过 System is busy
	RetryCount int    // 因 busy 额外重试的次数
	LastError  string // 失败原因（busy 时是设备原话）
	Verified   bool   // dir flash: 里看到了 vrpcfg.zip
}

// SaveWithRetry 先确保回到用户视图再保存；只在设备明确返回 System is busy 且回到提示符时退避重试，
// 超时/连接错误不重试（避免在没拿到明确结果时叠加 save）。保存成功后用 dir flash: 辅助确认。
func (s *Session) SaveWithRetry(attempts int, backoff time.Duration) SaveOutcome {
	if attempts <= 0 {
		attempts = 1
	}
	res := SaveOutcome{}
	if err := s.EnsureUserView(); err != nil {
		res.LastError = err.Error()
		return res
	}
	for i := 0; i < attempts; i++ {
		if i > 0 && backoff > 0 {
			time.Sleep(backoff * time.Duration(i))
		}
		out, err := s.Save()
		res.Output = out
		if err == nil && IsSaveSuccess(out) {
			res.Saved = true
			res.Busy = false
			res.LastError = ""
			res.RetryCount = i
			res.Verified = s.VerifySaved()
			return res
		}
		if err == nil && busyRe.MatchString(out) {
			res.Busy = true
			res.LastError = busyLine(out)
			res.RetryCount = i + 1
			continue
		}
		res.Busy = false
		res.RetryCount = i
		if err != nil {
			res.LastError = err.Error()
		} else {
			res.LastError = lastLine(out)
			if res.LastError == "" {
				res.LastError = "保存未成功（回显中没有成功标记）"
			}
		}
		return res
	}
	// 所有尝试都遇到 busy
	res.Busy = true
	res.RetryCount = attempts - 1
	if res.LastError == "" {
		res.LastError = "System is busy"
	}
	return res
}

// VerifySaved 用只读命令 dir flash: 辅助确认 vrpcfg.zip 存在；型号不支持或命令失败时返回 false。
func (s *Session) VerifySaved() bool {
	out, err := s.Exec("dir flash:")
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(out), "vrpcfg.zip")
}

// busyLine 从回显里找出含 busy 的那一行作为失败原因。
func busyLine(out string) string {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(strings.Trim(l, "\r"))
		if busyRe.MatchString(l) {
			return l
		}
	}
	return "System is busy"
}

// Save 保存配置：自动应答 Y/N 确认框与默认文件名（VRP 5.130 保存确认兼容）。
// 是否成功由调用方用 IsSaveSuccess 判定回显。
func (s *Session) Save() (string, error) {
	s.resetText()
	if err := s.writeLine("save"); err != nil {
		return "", err
	}
	deadline := time.Now().Add(s.opts.ReadTimeout)
	var log strings.Builder
	for time.Now().Before(deadline) {
		if err := s.readCycle(); err != nil {
			return log.String(), err
		}
		clean := strings.ReplaceAll(s.text, "\r", "")
		switch {
		case confirmRe.MatchString(clean):
			log.WriteString(clean)
			s.resetText()
			s.writeLine("y")
		case filenameRe.MatchString(clean):
			log.WriteString(clean)
			s.resetText()
			s.writeLine("") // 接受默认文件名
		default:
			if p, ok := matchPrompt(clean); ok {
				log.WriteString(clean)
				s.prompt = p
				return log.String(), nil
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return log.String(), errors.New("save 超时：未等到保存完成后的提示符")
}

// ---------- 底层读写 ----------

// writeLine 发送一行。行结束只发 CR：真机（eNSP 的 AR 路由器）把 CR 和 LF 各算一次回车，
// 发 CR+LF 会让设备多出一个提示符，使每条命令拿到的都是上一条的回显。
func (s *Session) writeLine(line string) error {
	line = strings.TrimRight(line, "\r\n")
	_, err := s.conn.Write([]byte(line + "\r"))
	return err
}

func (s *Session) resetText() {
	s.text = ""
	s.gbkTail = s.gbkTail[:0]
}

// readCycle 读取当前可用的 TCP 数据（非阻塞节奏：150ms 读超时），
// 经 IAC 剥离与 GBK 解码累积到 s.text。
func (s *Session) readCycle() error {
	var buf [8192]byte
	_ = s.conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	n, err := s.conn.Read(buf[:])
	if n > 0 {
		s.raw = append(s.raw, buf[:n]...)
		data, reply, consumed := stripIAC(s.raw)
		if consumed > 0 {
			s.raw = append(s.raw[:0], s.raw[consumed:]...)
		}
		if len(reply) > 0 {
			_, _ = s.conn.Write(reply)
		}
		s.absorbGBK(data)
	}
	if err != nil {
		if isTimeout(err) {
			return nil
		}
		return err
	}
	return nil
}

// absorbGBK 增量解码 GBK。跨 TCP 分片拆开的多字节字符暂存到 gbkTail。
func (s *Session) absorbGBK(chunk []byte) {
	s.gbkTail = append(s.gbkTail, chunk...)
	if len(s.gbkTail) == 0 {
		return
	}
	if t, err := gbkDecode(s.gbkTail); err == nil {
		s.text += t
		s.gbkTail = s.gbkTail[:0]
		return
	}
	// 尾部可能是不完整的多字节序列：保留最后一个字节
	if b := s.gbkTail[len(s.gbkTail)-1]; b >= 0x81 {
		if t, err := gbkDecode(s.gbkTail[:len(s.gbkTail)-1]); err == nil {
			s.text += t
			s.gbkTail = append(s.gbkTail[:0], b)
			return
		}
	}
	// 无法解码：替换输出
	s.text += strings.Repeat("\uFFFD", len(s.gbkTail))
	s.gbkTail = s.gbkTail[:0]
}

// cleanPaging 去掉分页痕迹：翻页时设备发来的终端控制序列、退格，以及 "---- More ----" 标记。
// 标记后面跟着的空格是设备擦除标记的残留，一并去掉，让被标记占用的那一行与后续内容正确衔接。
func cleanPaging(text string) string {
	text = csiRe.ReplaceAllString(text, "")
	text = strings.ReplaceAll(text, "\b", "")
	return pagingMarkRe.ReplaceAllString(text, "")
}

// untilPrompt 持续读取直到出现提示符、确认框或超时；途中遇到分页提示自动发空格翻页。
func (s *Session) untilPrompt(timeout time.Duration) (text string, prompt string, err error) {
	deadline := time.Now().Add(timeout)
	pagedAt := -1 // 上一次发空格时文本（去掉尾部空白）的长度：同一个分页标记只发一次
	for time.Now().Before(deadline) {
		if rerr := s.readCycle(); rerr != nil {
			return strings.ReplaceAll(s.text, "\r", ""), "", rerr
		}
		clean := strings.ReplaceAll(s.text, "\r", "")
		l := lastLine(clean)
		if l != "" {
			if interactiveRe.MatchString(l) {
				return clean, "", fmt.Errorf("%w（设备停在 %q）", ErrNeedsInput, l)
			}
			if promptRe.MatchString(l) {
				return cleanPaging(clean), l, nil
			}
		}
		// 分页：设备停在 ---- More ---- 等按键。只在标记是最后一行、后面还没跟别的内容时发空格——
		// 设备用终端控制序列擦除标记时这一行仍然在，不能据此重发（否则会把下一页直接翻过去）。
		body := strings.TrimRight(clean, " \t")
		if len(body) != pagedAt && strings.HasSuffix(body, "----") && pagingMarkRe.MatchString(lastLine(body)) {
			if _, werr := s.conn.Write([]byte(" ")); werr != nil {
				return clean, "", werr
			}
			pagedAt = len(body)
		}
		time.Sleep(15 * time.Millisecond)
	}
	return strings.ReplaceAll(s.text, "\r", ""), "",
		fmt.Errorf("等待提示符超时（最后输出: %.160q）", lastLine(s.text))
}

// lastLine 返回文本最后一个非空行。
func lastLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// matchPrompt 检查文本的最后一个非空行是否为 VRP 提示符（<xxx> 或 [xxx]）。
func matchPrompt(text string) (string, bool) {
	l := lastLine(text)
	if l != "" && promptRe.MatchString(l) {
		return l, true
	}
	return "", false
}

// cleanOutput 去掉命令回显与尾部提示符行。
func cleanOutput(cmd, text, prompt string) string {
	lines := strings.Split(text, "\n")
	// 去尾部提示符
	if n := len(lines); n > 0 && strings.TrimSpace(lines[n-1]) == strings.TrimSpace(prompt) {
		lines = lines[:n-1]
	}
	// 去头部空行
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	return strings.TrimSpace(strings.Join(stripEcho(lines, strings.TrimSpace(cmd)), "\n"))
}

// stripEcho 去掉开头的命令回显。设备可能把提示符与回显拼在一行（如 "<R1>display version"）；
// 命令比终端宽度长时，回显还会被折成多行、续行以空格开头（2026-11-27 真机实测）。
// 只有开头这些行确实拼得出这条命令时才算回显，避免误删真正的输出。
// 比较时忽略空格：续行开头的空格分不清是设备的缩进还是命令自己的，而折行正好落在空格上时两个都有。
func stripEcho(lines []string, bare string) []string {
	if bare == "" || len(lines) == 0 {
		return lines
	}
	want := strings.ReplaceAll(bare, " ", "")
	head := strings.TrimSpace(lines[0])
	n := 1
	for len(strings.ReplaceAll(head, " ", "")) < len(want) && n < len(lines) && n <= 16 {
		head += lines[n]
		n++
	}
	head = strings.ReplaceAll(head, " ", "")
	prefixed := (strings.HasPrefix(head, "<") || strings.HasPrefix(head, "[")) && strings.HasSuffix(head, want)
	if head == want || prefixed {
		return lines[n:]
	}
	return lines
}

// oneLine 把多行文本压成单行，用于错误信息里的回显摘录。
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// ---------- 端口嗅探（发现阶段） ----------

// SniffInfo 是端口嗅探结果。
type SniffInfo struct {
	Port      int    `json:"port"`
	Name      string `json:"name,omitempty"`      // 提示符中解析出的设备名
	NeedsAuth bool   `json:"needsAuth,omitempty"` // 是否要求用户名/密码
	Banner    string `json:"banner,omitempty"`    // 截断的原始回显
	FirstBoot bool   `json:"firstBoot,omitempty"` // 全新开机的路由器：探测时代答了"停止 Auto-Config"的首次登录提问
}

// Sniff 轻量探测一个端口：只连不登录，读取 1.2s 内的回显做分类。
// 控制台静默时补发一个回车唤醒提示符。
// 例外：全新开机的 AR 路由器会停在"是否停止 Auto-Config"的提问上——不答这一句，之后
// 任何客户端都进不了命令行（提问会一直挂在设备上），所以这里与 Connect 一致代答 y，
// 并在结果里标记 FirstBoot。
func Sniff(port int) SniffInfo {
	info := SniffInfo{Port: port}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		return info
	}
	defer conn.Close()
	s := &Session{conn: conn, opts: Options{ReadTimeout: 1200 * time.Millisecond}}
	start := time.Now()
	deadline := start.Add(1200 * time.Millisecond)
	nudged := false
	for time.Now().Before(deadline) {
		_ = s.readCycle()
		clean := strings.ReplaceAll(s.text, "\r", "")
		if usernameRe.MatchString(clean) || passwordRe.MatchString(clean) {
			info.NeedsAuth = true
			break
		}
		if asksAutoConfig(clean) {
			info.FirstBoot = true
			s.resetText()
			_ = s.writeLine("y")
			continue
		}
		if p, ok := matchPrompt(clean); ok {
			info.Name = strings.Trim(p, "<>[]")
			break
		}
		if !nudged && time.Since(start) >= wakeDelay {
			_ = s.writeLine("")
			nudged = true
		}
		time.Sleep(20 * time.Millisecond)
	}
	b := strings.ReplaceAll(s.text, "\r", "")
	info.FirstBoot = info.FirstBoot || asksAutoConfig(b)
	if len(b) > 160 {
		b = b[:160]
	}
	info.Banner = strings.TrimSpace(b)
	return info
}

// asksAutoConfig 判断设备是否停在"是否停止 Auto-Config"的提问上：全新开机的 AR 路由器
// 在给出命令行之前必问这一句。判定条件：回显里出现过 Auto-Config，且最后一行停在 [y/n] 上
// （已作答时行尾会跟 y/n 的回显，不算）。
func asksAutoConfig(clean string) bool {
	return strings.Contains(strings.ToLower(clean), "auto-config") && autoConfigTailRe.MatchString(lastLine(clean))
}

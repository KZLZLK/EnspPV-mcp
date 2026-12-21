package vrp

// MockServer 是进程内的模拟 VRP 设备（非测试专用：test/mockdev 用它做手动联调）。
// 行为照 2026-11-26 在 eNSP 真机上抓到的数据流来：
//   - 行结束：CR 和 LF 各算一次回车（发 CR+LF 会得到两个提示符）——真机路由器的控制台就是这样；
//     空行 = 隔一小会儿再出一个当前视图的提示符
//   - 连接后静默到收到回车才回显；命令分成很小的块逐字符回显
//   - 无认证/用户名密码认证、GBK 中文回显、system-view / interface / ip pool 视图、逐级 quit、
//     VRP 报错行、[Y/N] 确认框、save 的 Y/N 确认 + 默认文件名流程、
//     记住下发过的 sysname / ip address 供 display current-configuration 读回
//   - Console（AR 路由器控制台）：拒绝 screen-length 0 temporary，长输出分页停在 ---- More ----
//   - FirstBoot：全新开机的 AR 路由器先问"是否停止 Auto-Config"，答 y 才放行

import (
	"bufio"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MockConfig 配置一台模拟设备。
type MockConfig struct {
	Name   string // 设备名（提示符用）
	User   string // 非空则要求用户名认证
	Pass   string // 密码
	Silent bool   // 连接后不回显，收到回车才出现提示符（真机行为）
	// Console 模拟 AR 路由器的控制台：拒绝 screen-length 0 temporary，长输出（display long）分页
	Console bool
	// FirstBoot 模拟全新开机的 AR 路由器：给出命令行之前先问"是否停止 Auto-Config"，答 y 才放行；
	// 停止过一次后（设备级状态，跨连接保持）不再询问。
	FirstBoot bool
	// StuckAtMore 模拟上一条长输出停在 ---- More ---- 分页提示上的设备：新连接先看到分页标记，
	// 收到任意按键（q/空格等）后才给提示符。清理过一次后不再出现。
	StuckAtMore bool
	// ACSave 模拟 AC6605 的保存确认文字：Continue? (y/n)[n]:（没有 Are you sure 前缀）
	ACSave bool
	// SaveBusyTimes 前 N 次 save 返回 "Error: System is busy, please execute this command after a while"。
	SaveBusyTimes int
}

// consoleWidth 是真机控制台一行的宽度（2026-11-27 实测）：提示符 + 命令回显超过它就折行。
const consoleWidth = 81

// ifaceIP 是模拟设备记住的一条接口地址配置。
type ifaceIP struct{ view, ip string }

// MockServer 监听 127.0.0.1 的随机端口（或 Config 指定端口，0 = 随机）。
// 下发过的 sysname / ip address 记在设备级（跨连接共享），供
// display current-configuration 读回。
type MockServer struct {
	cfg            MockConfig
	ln             net.Listener
	mu             sync.Mutex
	saved          bool
	autoCfgStopped bool
	confirmCount   int
	morePending    bool
	saveBusyLeft   int
	sysname        string
	ips            []ifaceIP
	closed         bool
}

// NewMockServer 启动一台模拟设备。
func NewMockServer(cfg MockConfig) *MockServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		// 随机端口理论上不会失败；失败时返回零值（Port()==0 调用方自行判断）
		return &MockServer{cfg: cfg}
	}
	m := &MockServer{cfg: cfg, ln: ln, sysname: cfg.Name, morePending: cfg.StuckAtMore, saveBusyLeft: cfg.SaveBusyTimes}
	go m.acceptLoop()
	return m
}

// Port 返回监听端口。
func (m *MockServer) Port() int {
	if m.ln == nil {
		return 0
	}
	return m.ln.Addr().(*net.TCPAddr).Port
}

// Saved 报告设备是否已执行过成功的 save。
func (m *MockServer) Saved() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saved
}

// Confirms 报告模拟设备收到的自动应答 y 的确认框次数。
func (m *MockServer) Confirms() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.confirmCount
}

// autoConfigStopped 报告本设备是否已停止过 Auto-Config（设备级状态，跨连接保持）。
func (m *MockServer) autoConfigStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.autoCfgStopped
}

// Close 关闭监听。
func (m *MockServer) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ln == nil {
		return nil
	}
	m.closed = true
	return m.ln.Close()
}

func (m *MockServer) acceptLoop() {
	for {
		c, err := m.ln.Accept()
		if err != nil {
			return
		}
		go m.handle(c)
	}
}

// readLine 读一行：CR 和 LF 各算一个行结束（真机路由器的控制台就是这样，发 CR+LF 等于按两次回车）。
func readLine(r *bufio.Reader) (string, error) {
	var b []byte
	for {
		c, err := r.ReadByte()
		if err != nil {
			return string(b), err
		}
		if c == '\r' || c == '\n' {
			return string(b), nil
		}
		b = append(b, c)
	}
}

func (m *MockServer) handle(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	write := func(s string) { _, _ = c.Write([]byte(s)) }
	name := m.cfg.Name
	inSys := false // 是否在系统视图
	view := ""     // 更深层视图的后缀，如 "-GigabitEthernet0/0/1"
	cur := ""      // 当前视图的提示符
	refresh := func() {
		switch {
		case view != "":
			cur = "[" + name + view + "]"
		case inSys:
			cur = "[" + name + "]"
		default:
			cur = "<" + name + ">"
		}
	}
	refresh()

	// outputLong 输出 60 行。Console 模式下每页 24 行，页尾停在 ---- More ----，等一个键：
	// 空格/回车 = 继续，其他键 = 中断显示。返回 false 表示连接已断。
	outputLong := func() bool {
		const total, page = 60, 24
		fresh := false // 刚擦除过 More 标记：后续输出接在同一行（真机行为）
		for n := 1; n <= total; n++ {
			if m.cfg.Console && n > 1 && (n-1)%page == 0 {
				write("\r\n  ---- More ----")
				k, err := r.ReadByte()
				if err != nil {
					return false
				}
				if k != ' ' && k != '\r' && k != '\n' {
					write("\r\n" + cur)
					break
				}
				// 真机的擦除方式：光标左移 42 列 → 打印 42 个空格 → 再左移 42 列
				write("\x1b[42D" + strings.Repeat(" ", 42) + "\x1b[42D")
				fresh = true
			}
			if fresh {
				write("line " + strconv.Itoa(n))
				fresh = false
			} else {
				write("\r\nline " + strconv.Itoa(n))
			}
		}
		write("\r\n" + cur)
		return true
	}

	// 模拟设备停在 ---- More ---- 分页提示上的状态（控制台状态跨连接保留）：收到按键后才继续
	m.mu.Lock()
	pendingMore := m.morePending
	m.mu.Unlock()
	if pendingMore {
		write("\r\n  ---- More ----")
		if _, err := readLine(r); err != nil {
			return
		}
		m.mu.Lock()
		m.morePending = false
		m.mu.Unlock()
	}

	// 真机行为：新连接保持静默，收到回车才回显
	if m.cfg.Silent {
		if _, err := readLine(r); err != nil {
			return
		}
	}

	// 全新开机的 AR 路由器：先问是否停止 Auto-Config，答 y 才给出命令行（其他输入重新提问）
	for m.cfg.FirstBoot && !m.autoConfigStopped() {
		write("\r\nWarning: Auto-Config is working. Before configuring the device, stop Auto-Config. If you perform configurations when Auto-Config is running, the DHCP, routing, DNS, and VTY configurations will be lost. Do you want to stop Auto-Config? [y/n]:")
		ans, err := readLine(r)
		if err != nil {
			return
		}
		if strings.EqualFold(strings.TrimSpace(ans), "y") {
			m.mu.Lock()
			m.autoCfgStopped = true
			m.mu.Unlock()
			write("\r\nInfo: Auto-Config has been stopped.")
		}
	}

	if m.cfg.User != "" {
		write("\r\nUsername:")
		u, err := readLine(r)
		if err != nil || strings.TrimSpace(u) != m.cfg.User {
			write("\r\nError: authentication failed\r\n")
			return
		}
		write("\r\nPassword:")
		p, err := readLine(r)
		if err != nil || strings.TrimSpace(p) != m.cfg.Pass {
			write("\r\nError: authentication failed\r\n")
			return
		}
	}
	if m.cfg.Silent {
		write("\r\n\r\n" + cur) // 回车后真机回显：空行 + 提示符
	} else {
		write("\r\nWelcome to the mock VRP device.\r\n" + gbkEncode("华为模拟设备 ") + name + "\r\n" + cur)
	}

	for {
		line, err := readLine(r)
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		if cmd == "" {
			// 空行 = 只按了回车：真机会（隔一小会儿）再出一个提示符。客户端如果把行结束发成
			// CR+LF，就会在这里多收到一个提示符——真机上正是这样让每条命令拿到上一条的回显的。
			time.Sleep(30 * time.Millisecond)
			write("\r\n\r\n" + cur)
			continue
		}
		refresh()
		// 回显：真机分成很小的块逐字符回显；命令比终端宽度长时回显会折行，续行以空格开头
		echoed := cmd
		if limit := consoleWidth - len(cur); limit > 0 && len(cmd) > limit {
			echoed = cmd[:limit] + "\r\n " + cmd[limit:]
		}
		for i := 0; i < len(echoed); i += 3 {
			e := min(i+3, len(echoed))
			write(echoed[i:e])
		}
		write("\r\n")
		switch {
		case cmd == "screen-length 0 temporary":
			if m.cfg.Console {
				write("\r\nError: The type of the included user interface must be VTY.\r\n" + cur)
			} else {
				write("\r\nInfo: The screen length has been set to 0 temporarily.\r\n" + cur)
			}
		case cmd == "display version":
			write("\r\n" + gbkEncode("华为路由器") + "\r\nVersion 5.160 (V300R019C10)\r\n" + cur)
		case cmd == "display long":
			if !outputLong() {
				return
			}
		case cmd == "confirm-cmd":
			// 模拟 AC 上的国家码确认框（2026-12-15 真机留痕原文）
			write("\r\nWarning: Modifying the country code will clear channel, power and antenna gain configurations of the radio and reset the AP. Continue?[Y/N]:")
			ans, err := readLine(r)
			if err != nil {
				return
			}
			if strings.EqualFold(strings.TrimSpace(ans), "y") {
				m.mu.Lock()
				m.confirmCount++
				m.mu.Unlock()
				write("\r\nInfo: confirmed.\r\n" + cur)
			} else {
				write("\r\nInfo: cancelled.\r\n" + cur)
			}
		case cmd == "confirm-twice":
			ok := true
			for i := 0; i < 2; i++ {
				write("\r\nWarning: This operation may cause AP reset. Whether to continue? [Y/N]:")
				ans, err := readLine(r)
				if err != nil {
					return
				}
				if !strings.EqualFold(strings.TrimSpace(ans), "y") {
					ok = false
					break
				}
				m.mu.Lock()
				m.confirmCount++
				m.mu.Unlock()
			}
			if ok {
				write("\r\nInfo: confirmed twice.\r\n" + cur)
			} else {
				write("\r\nInfo: cancelled.\r\n" + cur)
			}
		case cmd == "confirm-many":
			ok := true
			for i := 0; i < 5; i++ {
				write("\r\nWarning: step " + strconv.Itoa(i+1) + " continue? [Y/N]:")
				ans, err := readLine(r)
				if err != nil {
					return
				}
				if !strings.EqualFold(strings.TrimSpace(ans), "y") {
					ok = false
					break
				}
				m.mu.Lock()
				m.confirmCount++
				m.mu.Unlock()
			}
			if ok {
				write("\r\nInfo: confirmed many.\r\n" + cur)
			} else {
				write("\r\nInfo: cancelled.\r\n" + cur)
			}
		case cmd == "confirm-ync":
			// 三选一确认框：客户端即使开了代答也不应替用户选
			write("\r\nWarning: choose one [Y/N/C]:")
			if _, err := readLine(r); err != nil {
				return
			}
			write("\r\nInfo: skipped.\r\n" + cur)
		case cmd == "confirm-long":
			write("\r\nWarning: continue? [Y/N]:")
			ans, err := readLine(r)
			if err != nil {
				return
			}
			if !strings.EqualFold(strings.TrimSpace(ans), "y") {
				write("\r\nInfo: cancelled.\r\n" + cur)
				break
			}
			m.mu.Lock()
			m.confirmCount++
			m.mu.Unlock()
			write("\r\nInfo: confirmed.\r\n")
			if !outputLong() {
				return
			}
		case cmd == "display current-configuration" || strings.HasPrefix(cmd, "display current-configuration | "):
			m.mu.Lock()
			b := "#\r\nsysname " + m.sysname + "\r\n"
			for _, x := range m.ips {
				b += "interface " + x.view[1:] + "\r\n " + x.ip + "\r\n"
			}
			m.mu.Unlock()
			body := strings.Split(b+"#\r\nreturn", "\r\n")
			// 管道过滤（真机支持）：| include <正则> 只留匹配的行
			if _, filter, found := strings.Cut(cmd, "| include "); found {
				if re, err := regexp.Compile(strings.TrimSpace(filter)); err == nil {
					kept := []string{}
					for _, l := range body {
						if re.MatchString(l) {
							kept = append(kept, l)
						}
					}
					body = kept
				}
			}
			write("\r\n" + strings.Join(body, "\r\n") + "\r\n" + cur)
		case cmd == "system-view":
			// 真机：已在系统视图/子视图里再发 system-view 会报错（视图跨连接保留时最容易踩到）
			if inSys || view != "" {
				write("\r\n     ^\r\nError: Unrecognized command found at '^' position.\r\n" + cur)
				break
			}
			inSys = true
			write("\r\n[" + name + "]")
		case strings.HasPrefix(cmd, "interface "):
			inSys = true
			view = "-" + strings.TrimSpace(strings.TrimPrefix(cmd, "interface "))
			write("\r\n[" + name + view + "]")
		case strings.HasPrefix(cmd, "ip pool "):
			inSys = true
			view = "-ip-pool-" + strings.TrimSpace(strings.TrimPrefix(cmd, "ip pool "))
			write("\r\n[" + name + view + "]")
		case strings.HasPrefix(cmd, "sysname "):
			m.mu.Lock()
			m.sysname = strings.TrimSpace(strings.TrimPrefix(cmd, "sysname "))
			name = m.sysname
			m.mu.Unlock()
			refresh()
			write("\r\n" + cur)
		case strings.HasPrefix(cmd, "ip address "):
			m.mu.Lock()
			m.ips = append(m.ips, ifaceIP{view: view, ip: cmd})
			m.mu.Unlock()
			write("\r\n" + cur)
		case cmd == "return":
			inSys, view = false, ""
			refresh()
			write("\r\n" + cur)
		case cmd == "quit":
			// 真机：逐级退出一层视图；在用户视图下 quit 才是退出登录
			if view != "" {
				view = ""
			} else if inSys {
				inSys = false
			} else {
				return
			}
			refresh()
			write("\r\n" + cur)
		case cmd == "save":
			// AC6605 的 save 可能先报 System is busy，过一会儿再执行才成功
			m.mu.Lock()
			busy := m.saveBusyLeft > 0
			if busy {
				m.saveBusyLeft--
			}
			m.mu.Unlock()
			if busy {
				write("\r\nError: System is busy, please execute this command after a while\r\n" + cur)
				break
			}
			// 回显照真机 AR 路由器的 save 流程；ACSave 时省略 Are you sure 前缀，只用 (y/n)[n]
			if m.cfg.ACSave {
				write("\r\n  The current configuration will be written to the device. Continue? (y/n)[n]:")
			} else {
				write("\r\n  The current configuration will be written to the device. \r\n  Are you sure to continue? (y/n)[n]:")
			}
			y, err := readLine(r)
			if err != nil {
				return
			}
			if strings.EqualFold(strings.TrimSpace(y), "y") {
				write("\r\n  Info: Please input the file name ( *.cfg, *.zip ) [vrpcfg.zip]:")
				fn, err := readLine(r)
				if err != nil {
					return
				}
				if strings.TrimSpace(fn) == "" {
					m.mu.Lock()
					m.saved = true
					m.mu.Unlock()
				}
				write("\r\n  It will take several minutes to save configuration file, please wait......\r\n  Configuration file had been saved successfully\r\n  Note: The configuration file will take effect after being activated\r\n" + cur)
			} else {
				write("\r\nInfo: Configuration save cancelled.\r\n" + cur)
			}
		case cmd == "dir flash:" || cmd == "dir flash:/":
			m.mu.Lock()
			saved := m.saved
			m.mu.Unlock()
			if saved {
				write("\r\nDirectory of flash:/\r\n\r\n  Idx  Attr     Size(Byte)  Date        Time       FileName\r\n    0  -rw-         1234  Dec 21 2026 18:00:00   vrpcfg.zip\r\n\r\n" + cur)
			} else {
				write("\r\nDirectory of flash:/\r\n\r\n  Idx  Attr     Size(Byte)  Date        Time       FileName\r\n\r\n" + cur)
			}
		case cmd == "reset-saved":
			// 交互式命令：停在确认框上等待输入
			write("\r\nWarning: The configuration will be erased. Continue? [Y/N]:")
			if _, err := readLine(r); err != nil {
				return
			}
			write("\r\nInfo: Configuration cancelled.\r\n" + cur)
		case cmd == "bad-cmd":
			write("\r\n" + gbkEncode("错误：未识别的命令") + "\r\n" + cur)
		default:
			// 真机对无法识别的命令报错（英文版回显）
			write("\r\n     ^\r\nError: Unrecognized command found at '^' position.\r\n" + cur)
		}
	}
}

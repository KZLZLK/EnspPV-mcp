// envcheck 包：只读采集并诊断本机 eNSP 运行环境。
//
// 用到的系统操作（全部只读：不执行外部程序、不写任何文件、不访问本机以外的网络）：
//   - os.Stat 检查常见安装目录
//   - 读"程序和功能"的卸载注册表项，取 eNSP / VirtualBox 的版本
//   - 读 %USERPROFILE%\.VirtualBox\VirtualBox.xml，取已注册的设备镜像
//   - 枚举进程名判断 eNSP 是否在运行；一条 CPUID 指令判断是否有虚拟机监控程序在运行
//   - 向 127.0.0.1 的 console 端口发起 TCP 连接探测
//
// 文件职责：本机 eNSP 运行环境体检（全部只读，不执行外部程序、不写文件）。
//
// 检查项（对应 Report.Checks）：eNSP 安装与版本、VirtualBox 版本是否配套 5.2 系列、
// 设备镜像是否已注册、Hyper-V/内核隔离冲突、eNSP 是否在运行、console 端口 2000-2210 监听情况。
// 每条结论带 status（ok/warn/fail/info）、title（结论）、fix（用户该怎么做）；
// Note 给出"最该先处理的一条"，Hint 供 device_scan 扫不到设备时直接附在结果里。
//
// 平台相关采集（注册表/进程/VirtualBox 配置）在 sys_windows.go；非 Windows 平台用 sys_other.go 的桩。
package envcheck

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Finding 是一条环境诊断结论。
type Finding struct {
	ID     string `json:"id"`            // ensp / vbox / images / hypervisor / devices
	Status string `json:"status"`        // ok（正常）/ warn（会让设备开不了机）/ fail（缺组件）/ info（该用户操作了）
	Title  string `json:"title"`         // 结论
	Fix    string `json:"fix,omitempty"` // 用户接下来要做的事（ok 时为空）
}

// Report 是 env_report 工具的输出结构。
type Report struct {
	EnspInstall      string    `json:"enspInstall"`      // eNSP 安装目录（空 = 未检测到）
	EnspVersion      string    `json:"enspVersion"`      // eNSP 版本（空 = 未知）
	VBoxManage       string    `json:"vboxManage"`       // VBoxManage.exe 路径（空 = 未检测到）
	VBoxVersion      string    `json:"vboxVersion"`      // VirtualBox 版本（空 = 未知）
	ConsolePortsOpen []int     `json:"consolePortsOpen"` // 127.0.0.1 上处于监听的 console 端口
	PortsScanned     [2]int    `json:"portsScanned"`     // 扫描区间 [from, to]
	Checks           []Finding `json:"checks"`           // 逐项诊断结论
	Note             string    `json:"note"`             // 一句话提示：最该先处理的那一条
}

// sysInfo 是诊断用到的原始事实，由系统层只读采集（见 sys_*.go）；测试里直接构造。
type sysInfo struct {
	EnspInstall      string   // eNSP 安装目录（空 = 未在常见位置找到）
	EnspVersion      string   // eNSP 版本（空 = 未知）
	VBoxManage       string   // VBoxManage.exe 路径（空 = 未检测到）
	VBoxVersion      string   // VirtualBox 版本（空 = 未知）
	VBoxUnknown      bool     // 检测到 VirtualBox 但读不到版本
	Images           []string // VirtualBox 里已注册的设备镜像（*_Base 虚拟机名）
	ImagesKnown      bool     // 是否读到了镜像列表（false = 未知，不等于没有）
	Hypervisor       bool     // 当前有虚拟机监控程序在运行（Hyper-V、内核隔离，或本机本身是虚拟机）
	EnspRunning      bool     // eNSP_Client.exe 进程存在
	EnspRunningKnown bool     // 运行状态是否查得出来（false = 未知：运行环境不允许查看其他进程，查不到不等于没运行）
}

// 常见安装位置候选（找不到时再参考卸载注册表项里的 InstallLocation）
var (
	enspCandidates = []string{
		`C:\Program Files\Huawei\eNSP`,
		`C:\Program Files (x86)\Huawei\eNSP`,
		`D:\Program Files\Huawei\eNSP`,
		`D:\Program Files (x86)\Huawei\eNSP`,
	}
	vboxCandidates = []string{
		`C:\Program Files\Oracle\VirtualBox\VBoxManage.exe`,
		`C:\Program Files (x86)\Oracle\VirtualBox\VBoxManage.exe`,
		`D:\Program Files\Oracle\VirtualBox\VBoxManage.exe`,
		`D:\Program Files (x86)\Oracle\VirtualBox\VBoxManage.exe`,
	}
)

// Check 采集环境信息并给出诊断。
func Check() Report {
	return buildReport(collect(), ProbePorts(2000, 2210, 150*time.Millisecond))
}

// Hint 回答"扫不到设备时下一步该做什么"，供 device_scan 在没有结果时调用。
func Hint() string {
	return buildReport(collect(), nil).Note
}

// buildReport 把原始事实变成诊断报告：逐项给出结论和处理办法。
// ports 是本次探测到的 console 端口（nil 表示没有探测，按"没有设备"处理）。
func buildReport(s sysInfo, ports []int) Report {
	if ports == nil {
		ports = []int{} // 输出 [] 而非 null
	}
	r := Report{
		EnspInstall: s.EnspInstall, EnspVersion: s.EnspVersion,
		VBoxManage: s.VBoxManage, VBoxVersion: s.VBoxVersion,
		ConsolePortsOpen: ports, PortsScanned: [2]int{2000, 2210},
	}
	add := func(id, status, title, fix string) {
		r.Checks = append(r.Checks, Finding{ID: id, Status: status, Title: title, Fix: fix})
	}
	enspFound := s.EnspInstall != "" || s.EnspVersion != ""

	// 1. eNSP 本体
	switch {
	case !enspFound:
		add("ensp", "fail", "没有检测到 eNSP",
			"先安装 eNSP（华为官网下载，需要账号）；装好第一次打开时在 菜单 → 工具 → 注册设备 里注册设备")
	case s.EnspVersion == "":
		add("ensp", "ok", "eNSP 已安装（版本未知）", "")
	default:
		add("ensp", "ok", "eNSP V"+s.EnspVersion+" 已安装", "")
	}

	// 2. VirtualBox：路由器等设备靠它开机，版本必须是 eNSP 配套的 5.2 系列
	switch {
	case s.VBoxManage == "":
		add("vbox", "fail", "没有检测到 VirtualBox：路由器、防火墙等设备要靠它才能开机",
			"安装 VirtualBox 5.2.44（eNSP 配套版本）；6.x / 7.x 与 eNSP 不兼容")
	case s.VBoxUnknown:
		add("vbox", "warn", "检测到 VirtualBox 但读不到版本号",
			"确认是不是 5.2 系列（打开 VirtualBox → 帮助 → 关于）；不是的话换装 5.2.44")
	case strings.HasPrefix(s.VBoxVersion, "5.2."):
		add("vbox", "ok", "VirtualBox "+s.VBoxVersion+"（eNSP 配套的 5.2 系列）", "")
	default:
		add("vbox", "warn", "VirtualBox "+s.VBoxVersion+" 与 eNSP 不兼容：设备启动会报错误 40",
			"卸载当前 VirtualBox，换装 5.2.44，然后在 eNSP 里 菜单 → 工具 → 注册设备 重新注册")
	}

	// 3. 设备镜像注册
	if s.VBoxManage != "" {
		switch {
		case !s.ImagesKnown:
			add("images", "info", "读不到 VirtualBox 里的设备镜像列表",
				"打开 eNSP，在 菜单 → 工具 → 注册设备 里注册一遍设备")
		case !contains(s.Images, "AR_Base"):
			add("images", "warn", "路由器镜像（AR_Base）还没注册：路由器启动会报错误 41",
				"eNSP 菜单 → 工具 → 注册设备 → 勾选 AR 路由器 → 注册")
		default:
			add("images", "ok", "设备镜像已注册："+strings.Join(s.Images, "、"), "")
		}
	}

	// 4. 虚拟机监控程序冲突
	if s.Hypervisor {
		add("hypervisor", "warn",
			"检测到虚拟机监控程序在运行（Hyper-V、内核隔离，或本机本身是虚拟机）：VirtualBox 5.2 的设备可能开不了机（错误 40）",
			"Windows 安全中心 → 设备安全性 → 内核隔离 → 关闭\"内存完整性\"；控制面板 → 启用或关闭 Windows 功能 → 取消勾选 Hyper-V、虚拟机平台；重启电脑。若本机本身是虚拟机，需要在虚拟化软件里开启嵌套虚拟化")
	} else {
		add("hypervisor", "ok", "没有 Hyper-V / 内核隔离冲突", "")
	}

	// 5. 运行状态（eNSP 没装时不查）。有设备在线就说明 eNSP 在运行，不必依赖进程查询——
	// 进程查询在部分运行环境里会被过滤（见 processVisible），"查不到"不等于"没运行"。
	switch {
	case !enspFound:
	case len(ports) > 0:
		add("devices", "ok", fmt.Sprintf("%d 台设备在线（console 端口 %s）", len(ports), joinInts(ports)), "")
	case s.EnspRunning:
		add("devices", "info", "eNSP 在运行，但没有已开机的设备（或还在启动中）",
			"在 eNSP 里右键设备 → 启动，等图标变绿；如果启动时报错，按上面几条结论处理")
	case s.EnspRunningKnown:
		add("devices", "info", "eNSP 没有在运行",
			"打开 eNSP → 打开拓扑 → 右键设备 → 启动，等图标变绿")
	default:
		add("devices", "info", "没有已开机的设备；eNSP 是否在运行无法确认（当前运行环境不允许查看其他程序）",
			"确认 eNSP 已打开、拓扑已打开，然后右键设备 → 启动，等图标变绿")
	}

	r.Note = summarize(r.Checks)
	return r
}

// summarize 把诊断结论压成一句话：按 fail → warn → info 的顺序取第一条需要处理的。
func summarize(fs []Finding) string {
	for _, status := range []string{"fail", "warn", "info"} {
		for _, f := range fs {
			if f.Status != status {
				continue
			}
			if status == "info" {
				return f.Title + "。下一步：" + f.Fix
			}
			return "环境有问题——" + f.Title + "。处理：" + f.Fix
		}
	}
	for _, f := range fs {
		if f.ID == "devices" {
			return f.Title + "，可以直接连接设备" // 没有 fail/warn/info 时这一项必为 ok
		}
	}
	return "环境正常"
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// joinInts 把端口列表写成 "2000、2001"。
func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, "、")
}

// ProbePorts 并发探测 [from, to] 端口，返回可建立 TCP 连接的端口（升序）。
// 只连不发数据，连接成功立即关闭。
func ProbePorts(from, to int, timeout time.Duration) []int {
	var open []int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for p := from; p <= to; p++ {
		wg.Add(1)
		go func(port int) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), timeout)
			if err == nil {
				conn.Close()
				mu.Lock()
				open = append(open, port)
				mu.Unlock()
			}
		}(p)
	}
	wg.Wait()
	sort.Ints(open)
	return open
}

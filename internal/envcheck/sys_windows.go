//go:build windows && amd64

// 文件职责：envcheck 的 Windows 平台采集实现（全部只读查询）。
//
// 采集内容：eNSP/VirtualBox 安装目录与版本（卸载注册表项）、VirtualBox 已注册设备镜像列表
// （读 %USERPROFILE%\.VirtualBox\VirtualBox.xml）、eNSP 是否在运行（进程枚举，受限环境三态处理）、
// 是否存在虚拟机监控程序冲突（执行 CPUID 指令判断）。
package envcheck

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// collect 只读采集诊断所需的本机事实（用到的系统操作见包注释）。
func collect() sysInfo {
	var s sysInfo
	for _, p := range enspCandidates {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			s.EnspInstall = p
			break
		}
	}
	for _, p := range vboxCandidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			s.VBoxManage = p
			break
		}
	}
	for _, app := range installedApps() {
		switch name := strings.ToLower(app.name); {
		case strings.HasPrefix(name, "ensp"):
			s.EnspVersion = app.version
			if s.EnspInstall == "" {
				s.EnspInstall = app.location // 装在非默认位置时，以注册表登记的目录为准
			}
		case strings.HasPrefix(name, "oracle vm virtualbox"):
			s.VBoxVersion = app.version
		}
	}
	s.VBoxUnknown = s.VBoxManage != "" && s.VBoxVersion == ""
	s.Images, s.ImagesKnown = registeredBaseImages()
	s.Hypervisor = hypervisorRunning()
	s.EnspRunning, s.EnspRunningKnown = processVisible(enspProcess)
	return s
}

// ---------- 卸载注册表项（"程序和功能"列表） ----------

type installedApp struct {
	name, version, location string
}

// installedApps 读取 HKLM 下的卸载注册表项（只读）；读不到的子项直接跳过。
func installedApps() []installedApp {
	var apps []installedApp
	paths := []string{
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
	}
	for _, path := range paths {
		var root syscall.Handle
		if syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, syscall.StringToUTF16Ptr(path), 0, syscall.KEY_READ, &root) != nil {
			continue
		}
		for i := uint32(0); ; i++ {
			name := make([]uint16, 256)
			n := uint32(len(name))
			if syscall.RegEnumKeyEx(root, i, &name[0], &n, nil, nil, nil, nil) != nil {
				break
			}
			var sub syscall.Handle
			if syscall.RegOpenKeyEx(root, &name[0], 0, syscall.KEY_READ, &sub) != nil {
				continue
			}
			app := installedApp{
				name:     regString(sub, "DisplayName"),
				version:  regString(sub, "DisplayVersion"),
				location: regString(sub, "InstallLocation"),
			}
			syscall.RegCloseKey(sub)
			if app.name != "" {
				apps = append(apps, app)
			}
		}
		syscall.RegCloseKey(root)
	}
	return apps
}

// regString 读取注册表项下的字符串值；不存在时返回空。
func regString(key syscall.Handle, name string) string {
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var n uint32
	if syscall.RegQueryValueEx(key, ptr, nil, nil, nil, &n) != nil {
		return ""
	}
	buf := make([]byte, n+2) // 多留两个字节放结尾的 0
	if syscall.RegQueryValueEx(key, ptr, nil, nil, &buf[0], &n) != nil {
		return ""
	}
	u := make([]uint16, n/2)
	for i := range u {
		u[i] = uint16(buf[2*i]) | uint16(buf[2*i+1])<<8
	}
	return syscall.UTF16ToString(u)
}

// ---------- VirtualBox 已注册的设备镜像 ----------

// vboxConfig 对应 VirtualBox.xml 里 <Global><MachineRegistry> 的部分。
type vboxConfig struct {
	Global struct {
		MachineRegistry struct {
			Entries []struct {
				Src string `xml:"src,attr"`
			} `xml:"MachineEntry"`
		} `xml:"MachineRegistry"`
	} `xml:"Global"`
}

// registeredBaseImages 读 %USERPROFILE%\.VirtualBox\VirtualBox.xml，返回已注册虚拟机的名字
// （如 AR_Base）。文件不存在或无法解析时返回 nil, false（未知，不等于没有）。
func registeredBaseImages() ([]string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(home, ".VirtualBox", "VirtualBox.xml"))
	if err != nil {
		return nil, false
	}
	names := baseImagesFromXML(data)
	return names, names != nil
}

// baseImagesFromXML 从 VirtualBox.xml 的内容里取出已注册虚拟机的名字（vbox 文件名去掉扩展名）。
// 解析失败返回 nil。
func baseImagesFromXML(data []byte) []string {
	var cfg vboxConfig
	if err := xml.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	names := []string{} // 空切片表示"读到了，但一个都没注册"；解析失败才返回 nil
	for _, e := range cfg.Global.MachineRegistry.Entries {
		if e.Src == "" {
			continue
		}
		names = append(names, strings.TrimSuffix(filepath.Base(e.Src), ".vbox"))
	}
	return names
}

// ---------- 进程枚举 ----------

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW          = kernel32.NewProc("Process32FirstW")
	procProcess32NextW           = kernel32.NewProc("Process32NextW")
)

const (
	th32csSnapProcess = 0x00000002
	maxPath           = 260
	invalidHandle     = ^uintptr(0)
)

// processEntry32 对应 Win32 的 PROCESSENTRY32W。
type processEntry32 struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [maxPath]uint16
}

// enspProcess 是 eNSP 主程序的进程名。
const enspProcess = "eNSP_Client.exe"

// alwaysPresent 是 Windows 任何时候都必须存在的系统进程。枚举结果里一个都看不到，
// 说明这次枚举被运行环境过滤过了（实测：某些沙箱里只能看到二十几个无关进程），
// 这时"没找到"不能当成"没运行"。
var alwaysPresent = []string{"csrss.exe", "smss.exe", "wininit.exe", "lsass.exe", "services.exe"}

// classifyProcess 根据枚举到的进程名判断 name 是否存在（不区分大小写），以及这个判断是否可信。
// 找到了就一定可信；没找到时，只有枚举结果里能看到系统进程才可信。
func classifyProcess(names []string, name string) (found, known bool) {
	seenSystem := false
	for _, n := range names {
		if strings.EqualFold(n, name) {
			found = true
		}
		for _, sys := range alwaysPresent {
			if strings.EqualFold(n, sys) {
				seenSystem = true
				break
			}
		}
	}
	return found, found || seenSystem
}

// processVisible 枚举进程名并判断 name 是否存在。枚举本身失败时按"未知"处理。
func processVisible(name string) (found, known bool) {
	h, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if h == invalidHandle {
		return false, false
	}
	defer syscall.CloseHandle(syscall.Handle(h))

	var names []string
	var e processEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for ret, _, _ := procProcess32FirstW.Call(h, uintptr(unsafe.Pointer(&e))); ret != 0; {
		names = append(names, syscall.UTF16ToString(e.ExeFile[:]))
		ret, _, _ = procProcess32NextW.Call(h, uintptr(unsafe.Pointer(&e)))
	}
	return classifyProcess(names, name)
}

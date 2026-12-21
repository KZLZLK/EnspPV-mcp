//go:build !windows || !amd64

// 文件职责：envcheck 的非 Windows 平台桩实现（编译用）。
// 非 Windows 平台不采集系统信息，直接返回"未知/未检测到"，让上层体检逻辑照常给出提示。
package envcheck

// collect：eNSP 只能跑在 Windows/amd64 上，其他平台一律返回"什么都没检测到"。
func collect() sysInfo {
	return sysInfo{}
}

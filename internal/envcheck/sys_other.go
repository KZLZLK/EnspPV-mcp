//go:build !windows || !amd64

package envcheck

// collect：eNSP 只能跑在 Windows/amd64 上，其他平台一律返回"什么都没检测到"。
func collect() sysInfo {
	return sysInfo{}
}

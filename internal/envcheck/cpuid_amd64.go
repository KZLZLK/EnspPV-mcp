//go:build amd64

// 文件职责：在 x86-64 上执行 CPUID 指令，判断当前是否有虚拟机监控程序在运行
// （Hyper-V、内核隔离，或本机本身就是虚拟机），用于提示 VirtualBox 5.2 可能报错误 40 的风险。
package envcheck

// cpuidLow 执行一条 CPUID 指令（写法与 Go 运行时 runtime/asm386.s 里的同名函数一致），实现见 cpuid_amd64.s。
func cpuidLow(op, op2 uint32) (eax, ebx, ecx, edx uint32)

// hypervisorRunning 报告当前是否有虚拟机监控程序在运行（Hyper-V、内核隔离，或本机本身是虚拟机）：
// 依据是 CPUID 叶 1 的 ECX 第 31 位（"hypervisor present"）。
func hypervisorRunning() bool {
	_, _, ecx, _ := cpuidLow(1, 0)
	return ecx&(1<<31) != 0
}

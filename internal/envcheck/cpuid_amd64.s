#include "textflag.h"

// func cpuidLow(op, op2 uint32) (eax, ebx, ecx, edx uint32)
// 只执行一条 CPUID 指令，写法与 Go 运行时里的同名函数一致。
TEXT ·cpuidLow(SB), NOSPLIT, $0-24
	MOVL op+0(FP), AX
	MOVL op2+4(FP), CX
	CPUID
	MOVL AX, eax+8(FP)
	MOVL BX, ebx+12(FP)
	MOVL CX, ecx+16(FP)
	MOVL DX, edx+20(FP)
	RET

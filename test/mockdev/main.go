// mockdev：手动联调用的模拟 eNSP 设备。
// 用法：go run ./test/mockdev --name R1（打印监听端口后常驻，Ctrl+C 退出）
// 之后可对 EnspPV-mcp 调用 device_scan/device_exec/device_push_config/device_save 做全链路验证。
// 文件职责：手动联调用的模拟 eNSP 设备进程。
//
// 用法：go run ./test/mockdev --name R1 [--user admin --pass huawei@123]
// 启动后会打印监听的 127.0.0.1 随机端口并常驻（Ctrl+C 退出）；
// 之后可让 EnspPV-mcp 用 device_scan / device_exec / device_push_config / device_save 对该端口做全链路联调。
// 模拟行为在 internal/vrp/mock.go 里实现（GBK、分页、确认框、保存、Auto-Config 等）。
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/YZKZK01/EnspPV-mcp/internal/vrp"
)

func main() {
	name := flag.String("name", "R1", "设备名（提示符）")
	user := flag.String("user", "", "console 用户名（留空 = 无认证）")
	pass := flag.String("pass", "", "console 密码")
	flag.Parse()

	ms := vrp.NewMockServer(vrp.MockConfig{Name: *name, User: *user, Pass: *pass})
	if ms.Port() == 0 {
		fmt.Fprintln(os.Stderr, "监听失败")
		os.Exit(1)
	}
	fmt.Printf("mock VRP 设备 %s 已启动: 127.0.0.1:%d（Ctrl+C 退出）\n", *name, ms.Port())

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	<-ch
	_ = ms.Close()
}

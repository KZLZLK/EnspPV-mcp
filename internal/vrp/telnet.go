// 文件职责：telnet 协议底层工具。
//
//   - stripIAC：剥离 telnet 协商序列（IAC 命令），只保留业务数据；协商策略是一律拒绝；
//   - gbkDecode：把设备回显的 GBK 字节解码成 UTF-8 文本（供 vrp.go 的 absorbGBK 调用）；
//   - gbkEncode：把 UTF-8 文本编码成 GBK（仅测试用）。
package vrp

import (
	"golang.org/x/text/encoding/simplifiedchinese"
)

// telnet 协议常量
const (
	iac  = 255 // Interpret As Command
	dont = 254
	do   = 253
	wont = 252
	will = 251
	sb   = 250 // 子协商开始
	se   = 240 // 子协商结束
)

// stripIAC 从原始字节流中剥离 telnet IAC 命令序列。
// 返回：清洗后的数据、需要回写的协商应答、已消费的原始字节数。
// 尾部不完整的 IAC 序列（跨 TCP 分片）留在未消费部分，等下一块数据到达再处理。
// 协商策略：一律拒绝——收到 DO 回 WONT，收到 WILL 回 DONT，收到 DONT 回 WONT。
// eNSP 的 console 口在全部拒绝的情况下工作正常。
func stripIAC(raw []byte) (data []byte, reply []byte, consumed int) {
	data = make([]byte, 0, len(raw))
	i := 0
	for i < len(raw) {
		b := raw[i]
		if b != iac {
			data = append(data, b)
			i++
			continue
		}
		if i+1 >= len(raw) {
			// 不完整的 IAC 头，等下一块
			return data, reply, i
		}
		switch cmd := raw[i+1]; cmd {
		case do, dont, will, wont:
			if i+2 >= len(raw) {
				return data, reply, i
			}
			opt := raw[i+2]
			var resp byte
			switch cmd {
			case do, dont:
				resp = wont
			case will:
				resp = dont
			case wont:
				resp = 0 // WONT 无需应答
			}
			if resp != 0 {
				reply = append(reply, iac, resp, opt)
			}
			i += 3
		case iac: // IAC IAC = 转义的数据字节 0xFF
			data = append(data, iac)
			i += 2
		case sb: // 子协商：跳到 IAC SE
			j := i + 2
			for j+1 < len(raw) {
				if raw[j] == iac && raw[j+1] == se {
					break
				}
				j++
			}
			if j+1 < len(raw) {
				i = j + 2 // 找到 SE
			} else {
				// 不完整子协商，等下一块
				return data, reply, i
			}
		default:
			// NOP/GA 等无参数命令
			i += 2
		}
	}
	return data, reply, i
}

// gbkDecode 把 GBK 字节解码为 UTF-8 文本。
func gbkDecode(b []byte) (string, error) {
	dec := simplifiedchinese.GBK.NewDecoder()
	out, err := dec.Bytes(b)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// gbkEncode 把 UTF-8 文本编码为 GBK（仅测试用）。
func gbkEncode(s string) string {
	enc := simplifiedchinese.GBK.NewEncoder()
	out, err := enc.Bytes([]byte(s))
	if err != nil {
		return s
	}
	return string(out)
}

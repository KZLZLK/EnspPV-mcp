// 文件职责：.topo 文件的字符编码处理。
//
// eNSP 的 .topo 文件头写着 encoding="UNICODE"，但实际字节是 GBK、行结束是 CRLF。
//   - Decode：字节 → 文本（先试 UTF-8，失败再按 GBK 解码）；
//   - Encode：文本 → 字节（统一转成 CRLF，再按 GBK 编码）。
package topo

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Decode 把 .topo 的字节解成文本：先按 UTF-8 试，失败再按 GBK。
// eNSP 的文件头写着 encoding="UNICODE"，但实际保存的是 GBK。
func Decode(b []byte) (string, error) {
	if utf8.Valid(b) {
		return string(b), nil
	}
	s, err := simplifiedchinese.GBK.NewDecoder().Bytes(b)
	if err != nil {
		return "", fmt.Errorf("无法解码拓扑文件（既不是 UTF-8 也不是 GBK）: %w", err)
	}
	return string(s), nil
}

// Encode 把文本编码成 .topo 的字节：GBK + CRLF 行结束。
func Encode(text string) ([]byte, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n")
	b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("拓扑里有 GBK 无法表示的字符（检查设备名等）: %w", err)
	}
	return b, nil
}

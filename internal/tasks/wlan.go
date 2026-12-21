// 文件职责：生成 AC 侧 WLAN 配置草案（直连二层漫游场景）。
//
// 覆盖内容：capwap 源接口、AP 认证模式、域管理模板（国家码）、安全模板（WPA/WPA2-PSK）、
// SSID 模板、VAP 模板（业务 VLAN / 转发模式 / 模板引用）、AP 组（射频 0/1 绑定 VAP）、
// 每个 AP 的 ap-id/ap-mac/ap-name/ap-group，以及可选的漫游组（mobility-group）。
//
// 教学要点：
//   - 所有输入参数都在这里集中校验（口令 8–63 位可打印 ASCII、VLAN 1–4094、MAC 规范化等）；
//   - 会触发 [Y/N] 确认框的命令上方输出 "# [需确认]" 注释，并在文末固定提示 answer_confirm=true；
//   - ConfirmLines() 可以从草案文本里反推出这些会弹确认框的命令，供 config_draft structured 输出。
package tasks

import (
	"fmt"
	"net"
	"strings"
)

// WLANSecurity 是安全模板参数。
type WLANSecurity struct {
	Name       string `json:"name"`              // 安全模板名，例 gok
	PassPhrase string `json:"passPhrase"`        // WPA/WPA2 预共享密钥（8–63 位可打印 ASCII）
	Mode       string `json:"mode,omitempty"`    // 默认 wpa-wpa2 psk
	Encrypt    string `json:"encrypt,omitempty"` // 默认 aes
}

// WLANSSID 是 SSID 模板参数。
type WLANSSID struct {
	Name string `json:"name"` // 模板名，例 gok
	SSID string `json:"ssid"` // 广播的 SSID，例 gok-student
}

// WLANVAP 是 VAP 模板参数。
type WLANVAP struct {
	Name            string `json:"name"`                      // 模板名，例 gok
	ServiceVlan     int    `json:"serviceVlan"`               // 业务 VLAN，例 101
	ForwardMode     string `json:"forwardMode,omitempty"`     // 默认 tunnel
	SecurityProfile string `json:"securityProfile,omitempty"` // 默认同 Security.Name
	SSIDProfile     string `json:"ssidProfile,omitempty"`     // 默认同 SSID.Name
}

// WLANAPGroup 是 AP 组参数。
type WLANAPGroup struct {
	Name       string `json:"name"`                 // AP 组名，例 gok
	RegDomain  string `json:"regDomain,omitempty"`  // 默认同顶层 RegDomain
	VAPProfile string `json:"vapProfile,omitempty"` // 默认同 VAP.Name
	WlanID     int    `json:"wlanId,omitempty"`     // 默认 1
	Radios     []int  `json:"radios,omitempty"`     // 默认 [0, 1]
}

// WLANAP 是一台要上线到 AC 的 AP。
type WLANAP struct {
	ID    int    `json:"id"`              // ap-id，例 0
	MAC   string `json:"mac"`             // AP MAC，例 00E0-FCF0-4490（自动规范为 XXXX-XXXX-XXXX）
	Name  string `json:"name"`            // AP 名称，例 ap1
	Group string `json:"group,omitempty"` // 默认同 APGroup.Name
}

// WLANMobility 是可选漫游组参数（AC 间二层漫游）。
type WLANMobility struct {
	Name    string   `json:"name"`    // 漫游组名，例 mobility
	Members []string `json:"members"` // 成员 AC 的 IP 地址
}

// WLANParams 是 AC 侧 WLAN 配置草案（AP 上线 + SSID/安全/VAP/AP 组 + 可选漫游组）的参数。
type WLANParams struct {
	SourceIface string        `json:"sourceIface"`           // CAPWAP 源接口，例 "vlanif 100"
	AuthMode    string        `json:"authMode,omitempty"`    // 默认 mac-auth
	RegDomain   string        `json:"regDomain"`             // 域管理模板名，例 gok1
	CountryCode string        `json:"countryCode,omitempty"` // 默认 cn
	Security    WLANSecurity  `json:"security"`
	SSID        WLANSSID      `json:"ssid"`
	VAP         WLANVAP       `json:"vap"`
	APGroup     WLANAPGroup   `json:"apGroup"`
	APs         []WLANAP      `json:"aps,omitempty"`
	Mobility    *WLANMobility `json:"mobility,omitempty"`
}

// NormalizeAPMAC 把 AP MAC 规范成 XXXX-XXXX-XXXX（接受 00E0-FCF0-4490 / 00:E0:FC:F0:44:90 / 00-E0-FC-F0-44-90）。
func NormalizeAPMAC(mac string) (string, error) {
	clean := strings.ToUpper(strings.NewReplacer("-", "", ":", "", ".", "", " ", "").Replace(strings.TrimSpace(mac)))
	if len(clean) != 12 {
		return "", fmt.Errorf("AP MAC %q 格式不对：需要 12 位十六进制（例 00E0-FCF0-4490）", mac)
	}
	for _, r := range clean {
		if !((r >= '0' && r <= '9') || (r >= 'A' && r <= 'F')) {
			return "", fmt.Errorf("AP MAC %q 含有非十六进制字符", mac)
		}
	}
	return clean[0:4] + "-" + clean[4:8] + "-" + clean[8:12], nil
}

// WLAN 生成 AC 侧 WLAN 配置草案（纯文本，不下发）。
// 会触发 [Y/N] 确认框的命令上方用 "# [需确认]" 注释标出，下发时 device_push_config 需传 answer_confirm=true。
func WLAN(p WLANParams) (string, error) {
	// ---- 校验与默认值 ----
	if strings.TrimSpace(p.SourceIface) == "" {
		return "", fmt.Errorf("缺少 sourceIface（CAPWAP 源接口，例 \"vlanif 100\"）")
	}
	if strings.TrimSpace(p.RegDomain) == "" {
		return "", fmt.Errorf("缺少 regDomain（域管理模板名，例 gok1）")
	}
	if p.AuthMode == "" {
		p.AuthMode = "mac-auth"
	}
	if p.CountryCode == "" {
		p.CountryCode = "cn"
	}
	if strings.TrimSpace(p.Security.Name) == "" {
		return "", fmt.Errorf("缺少 security.name（安全模板名）")
	}
	if n := len(p.Security.PassPhrase); n < 8 || n > 63 {
		return "", fmt.Errorf("security.passPhrase 长度需为 8–63（当前 %d）", n)
	}
	for _, r := range p.Security.PassPhrase {
		if r < 0x20 || r > 0x7e {
			return "", fmt.Errorf("security.passPhrase 只能包含可打印 ASCII 字符（不含中文/空格）")
		}
	}
	if p.Security.Mode == "" {
		p.Security.Mode = "wpa-wpa2 psk"
	}
	if p.Security.Encrypt == "" {
		p.Security.Encrypt = "aes"
	}
	if strings.TrimSpace(p.SSID.Name) == "" || strings.TrimSpace(p.SSID.SSID) == "" {
		return "", fmt.Errorf("缺少 ssid.name 或 ssid.ssid")
	}
	if strings.TrimSpace(p.VAP.Name) == "" {
		return "", fmt.Errorf("缺少 vap.name（VAP 模板名）")
	}
	if p.VAP.ServiceVlan < 1 || p.VAP.ServiceVlan > 4094 {
		return "", fmt.Errorf("vap.serviceVlan 需在 1–4094（当前 %d）", p.VAP.ServiceVlan)
	}
	if p.VAP.ForwardMode == "" {
		p.VAP.ForwardMode = "tunnel"
	}
	if p.VAP.SecurityProfile == "" {
		p.VAP.SecurityProfile = p.Security.Name
	}
	if p.VAP.SSIDProfile == "" {
		p.VAP.SSIDProfile = p.SSID.Name
	}
	if strings.TrimSpace(p.APGroup.Name) == "" {
		return "", fmt.Errorf("缺少 apGroup.name（AP 组名）")
	}
	if p.APGroup.RegDomain == "" {
		p.APGroup.RegDomain = p.RegDomain
	}
	if p.APGroup.VAPProfile == "" {
		p.APGroup.VAPProfile = p.VAP.Name
	}
	if p.APGroup.WlanID == 0 {
		p.APGroup.WlanID = 1
	}
	if p.APGroup.WlanID < 1 || p.APGroup.WlanID > 16 {
		return "", fmt.Errorf("apGroup.wlanId 需在 1–16（当前 %d）", p.APGroup.WlanID)
	}
	if len(p.APGroup.Radios) == 0 {
		p.APGroup.Radios = []int{0, 1}
	}
	for _, r := range p.APGroup.Radios {
		if r != 0 && r != 1 {
			return "", fmt.Errorf("apGroup.radios 只能取 0 或 1（当前 %d）", r)
		}
	}
	seenID := map[int]bool{}
	for i := range p.APs {
		ap := &p.APs[i]
		if ap.ID < 0 {
			return "", fmt.Errorf("第 %d 台 AP 的 id 不能为负", i+1)
		}
		if seenID[ap.ID] {
			return "", fmt.Errorf("AP id 重复：%d", ap.ID)
		}
		seenID[ap.ID] = true
		mac, err := NormalizeAPMAC(ap.MAC)
		if err != nil {
			return "", err
		}
		ap.MAC = mac
		if strings.TrimSpace(ap.Name) == "" {
			return "", fmt.Errorf("第 %d 台 AP 缺少 name", i+1)
		}
		if ap.Group == "" {
			ap.Group = p.APGroup.Name
		}
	}
	if p.Mobility != nil {
		if strings.TrimSpace(p.Mobility.Name) == "" {
			return "", fmt.Errorf("mobility.name 不能为空")
		}
		if len(p.Mobility.Members) == 0 {
			return "", fmt.Errorf("mobility.members 不能为空（列出漫游组各 AC 的 IP）")
		}
		for _, m := range p.Mobility.Members {
			if net.ParseIP(strings.TrimSpace(m)) == nil {
				return "", fmt.Errorf("mobility.members 里的 %q 不是合法 IP 地址", m)
			}
		}
	}

	// ---- 生成 ----
	var b strings.Builder
	b.WriteString("# WLAN 配置草案（AC 侧，直连二层漫游）：标 [需确认] 的命令会触发 [Y/N] 确认框\n")
	b.WriteString("# 下发时请给 device_push_config 传 answer_confirm=true（默认 false 会中止）\n")
	fmt.Fprintf(&b, "capwap source interface %s\n", strings.TrimSpace(p.SourceIface))
	b.WriteString("wlan\n")
	fmt.Fprintf(&b, " ap auth-mode %s\n", p.AuthMode)
	fmt.Fprintf(&b, " regulatory-domain-profile name %s\n", p.RegDomain)
	fmt.Fprintf(&b, "  country-code %s\n", p.CountryCode)
	b.WriteString("  quit\n")
	fmt.Fprintf(&b, " security-profile name %s\n", p.Security.Name)
	fmt.Fprintf(&b, "  security %s pass-phrase %s %s\n", p.Security.Mode, p.Security.PassPhrase, p.Security.Encrypt)
	b.WriteString("  quit\n")
	fmt.Fprintf(&b, " ssid-profile name %s\n", p.SSID.Name)
	fmt.Fprintf(&b, "  ssid %s\n", p.SSID.SSID)
	b.WriteString("  quit\n")
	fmt.Fprintf(&b, " vap-profile name %s\n", p.VAP.Name)
	fmt.Fprintf(&b, "  forward-mode %s\n", p.VAP.ForwardMode)
	fmt.Fprintf(&b, "  service-vlan vlan-id %d\n", p.VAP.ServiceVlan)
	fmt.Fprintf(&b, "  security-profile %s\n", p.VAP.SecurityProfile)
	fmt.Fprintf(&b, "  ssid-profile %s\n", p.VAP.SSIDProfile)
	b.WriteString("  quit\n")
	fmt.Fprintf(&b, " ap-group name %s\n", p.APGroup.Name)
	b.WriteString("  # [需确认] 在 AP 组里引用域管理模板会提示修改国家码，触发 [Y/N] 确认框\n")
	fmt.Fprintf(&b, "  regulatory-domain-profile %s\n", p.APGroup.RegDomain)
	for _, r := range p.APGroup.Radios {
		fmt.Fprintf(&b, "  vap-profile %s wlan %d radio %d\n", p.APGroup.VAPProfile, p.APGroup.WlanID, r)
	}
	b.WriteString("  quit\n")
	for _, ap := range p.APs {
		fmt.Fprintf(&b, " ap-id %d ap-mac %s\n", ap.ID, ap.MAC)
		fmt.Fprintf(&b, "  ap-name %s\n", ap.Name)
		b.WriteString("  # [需确认] ap-id 下加入 AP 组可能触发 [Y/N] 确认框（AP 复位/国家码变更提示）\n")
		fmt.Fprintf(&b, "  ap-group %s\n", ap.Group)
		b.WriteString("  quit\n")
	}
	if p.Mobility != nil {
		fmt.Fprintf(&b, " mobility-group name %s\n", p.Mobility.Name)
		for _, m := range p.Mobility.Members {
			fmt.Fprintf(&b, "  member ip-address %s\n", strings.TrimSpace(m))
		}
		b.WriteString("  quit\n")
	}
	b.WriteString(" quit\n")
	if len(ConfirmLines(b.String())) > 0 {
		b.WriteString("# 注意：本草案含 [需确认] 命令，下发时必须给 device_push_config 传 answer_confirm=true\n")
	}
	return b.String(), nil
}

// ConfirmLines 从草案文本里取出会触发 [Y/N] 确认框的命令：
// 紧跟在含 "[需确认]" 的注释行之后的第一个非注释、非空行。
func ConfirmLines(draft string) []string {
	var out []string
	pending := false
	for _, raw := range strings.Split(draft, "\n") {
		l := strings.TrimSpace(raw)
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "#") {
			// 只认行首的 "# [需确认]" 标记，避免把含 "[需确认]" 字样的说明/提示行当成标记
			if strings.HasPrefix(l, "# [需确认]") {
				pending = true
			}
			continue
		}
		if pending {
			out = append(out, l)
			pending = false
		}
	}
	return out
}

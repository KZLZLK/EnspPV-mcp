package tasks

import (
	"strings"
	"testing"
)

func wlanSample() WLANParams {
	return WLANParams{
		SourceIface: "vlanif 100",
		RegDomain:   "gok1",
		CountryCode: "cn",
		Security:    WLANSecurity{Name: "gok", PassPhrase: "Example@123"},
		SSID:        WLANSSID{Name: "gok", SSID: "gok-student"},
		VAP:         WLANVAP{Name: "gok", ServiceVlan: 101},
		APGroup:     WLANAPGroup{Name: "gok"},
		APs: []WLANAP{
			{ID: 0, MAC: "00E0-FCF0-4490", Name: "ap1"},
			{ID: 1, MAC: "00:e0:fc:cd:4a:10", Name: "ap2"},
		},
		Mobility: &WLANMobility{Name: "mobility", Members: []string{"10.23.100.1", "10.23.100.2"}},
	}
}

func TestWLAN(t *testing.T) {
	out, err := WLAN(wlanSample())
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	wants := []string{
		"capwap source interface vlanif 100",
		"wlan\n",
		" ap auth-mode mac-auth",
		" regulatory-domain-profile name gok1",
		"  country-code cn",
		" security-profile name gok",
		"  security wpa-wpa2 psk pass-phrase Example@123 aes",
		" ssid-profile name gok",
		"  ssid gok-student",
		" vap-profile name gok",
		"  forward-mode tunnel",
		"  service-vlan vlan-id 101",
		"  security-profile gok",
		"  ssid-profile gok",
		" ap-group name gok",
		"  regulatory-domain-profile gok1",
		"  vap-profile gok wlan 1 radio 0",
		"  vap-profile gok wlan 1 radio 1",
		" ap-id 0 ap-mac 00E0-FCF0-4490",
		"  ap-name ap1",
		"  ap-group gok",
		" ap-id 1 ap-mac 00E0-FCCD-4A10",
		" mobility-group name mobility",
		"  member ip-address 10.23.100.1",
		"  member ip-address 10.23.100.2",
		"# [需确认]",
	}
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("缺少 %q\n%s", w, out)
		}
	}
	// 触发确认框的命令上方必须有 [需确认] 注释
	lines := strings.Split(out, "\n")
	confirmIdx := 0
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "regulatory-domain-profile gok1") && i > 0 {
			if strings.Contains(lines[i-1], "[需确认]") {
				confirmIdx++
			}
		}
	}
	if confirmIdx != 1 {
		t.Errorf("AP 组里引用域管理模板应带 [需确认] 注释")
	}
	if !strings.Contains(out, "下发时必须给 device_push_config 传 answer_confirm=true") {
		t.Errorf("草案末尾应有固定的 answer_confirm=true 提示")
	}
	cl := ConfirmLines(out)
	want := []string{"regulatory-domain-profile gok1", "ap-group gok", "ap-group gok"}
	if len(cl) != len(want) {
		t.Fatalf("ConfirmLines 应返回 %d 条，实际 %d: %v", len(want), len(cl), cl)
	}
	for i := range want {
		if cl[i] != want[i] {
			t.Errorf("ConfirmLines[%d] = %q，应为 %q", i, cl[i], want[i])
		}
	}
}

func TestWLANValidation(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*WLANParams)
		want string
	}{
		{"缺源接口", func(p *WLANParams) { p.SourceIface = "" }, "sourceIface"},
		{"口令太短", func(p *WLANParams) { p.Security.PassPhrase = "1234567" }, "8–63"},
		{"口令非 ASCII", func(p *WLANParams) { p.Security.PassPhrase = "密码密码密码密码" }, "ASCII"},
		{"业务 VLAN 越界", func(p *WLANParams) { p.VAP.ServiceVlan = 4095 }, "serviceVlan"},
		{"AP MAC 非法", func(p *WLANParams) { p.APs[0].MAC = "xyz" }, "MAC"},
		{"AP id 重复", func(p *WLANParams) { p.APs[1].ID = 0 }, "重复"},
		{"漫游成员非法", func(p *WLANParams) { p.Mobility.Members = []string{"not-ip"} }, "IP"},
		{"射频非法", func(p *WLANParams) { p.APGroup.Radios = []int{2} }, "radios"},
	}
	for _, c := range cases {
		p := wlanSample()
		c.mod(&p)
		if _, err := WLAN(p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 应报含 %q 的错误，实际: %v", c.name, c.want, err)
		}
	}
	// 可选参数都有默认值
	p := wlanSample()
	p.Mobility = nil
	p.APGroup.Radios = nil
	p.APGroup.WlanID = 0
	if out, err := WLAN(p); err != nil || !strings.Contains(out, "wlan 1 radio 0") || strings.Contains(out, "mobility-group") {
		t.Errorf("默认值/可选漫游处理不对: err=%v\n%s", err, out)
	}
}

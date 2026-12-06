package tasks

import (
	"strings"
	"testing"

	"github.com/YZKZK01/EnspPV-mcp/internal/topo"
)

func TestVLAN(t *testing.T) {
	out := VLAN(10, "办公", []string{"GigabitEthernet0/0/1", "GigabitEthernet0/0/2"})
	for _, want := range []string{"vlan 10", " description 办公", "interface GigabitEthernet0/0/1", " port default vlan 10", "interface GigabitEthernet0/0/2"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q\n%s", want, out)
		}
	}
}

func TestDHCPInterface(t *testing.T) {
	out := DHCPInterface(DHCPInterfaceParams{
		Iface: "GigabitEthernet0/0/1", IP: "192.168.2.1", Mask: "255.255.255.0",
		DNS: "114.114.114.114", Excluded: []string{"192.168.2.10", "192.168.2.20"},
		StaticIP: "192.168.2.100", StaticMAC: "5489-9899-5045", LeaseHours: 2,
	})
	for _, want := range []string{
		"dhcp enable", "interface GigabitEthernet0/0/1", " ip address 192.168.2.1 255.255.255.0",
		" dhcp select interface", " dhcp server dns-list 114.114.114.114",
		" dhcp server excluded-ip-address 192.168.2.10 192.168.2.20",
		" dhcp server static-bind ip-address 192.168.2.100 mac-address 5489-9899-5045",
		" dhcp server lease day 0 hour 2 minute 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q\n%s", want, out)
		}
	}
}

func TestDHCPGlobal(t *testing.T) {
	out := DHCPGlobal(DHCPGlobalParams{
		Pool: "LAN3", Network: "192.168.3.0", Mask: "255.255.255.0", Gateway: "192.168.3.1",
		Excluded: []string{"192.168.3.10", "192.168.3.20"}, LeaseHours: 2, ServerIface: "GigabitEthernet0/0/0",
	})
	for _, want := range []string{"ip pool LAN3", " network 192.168.3.0 mask 255.255.255.0", " gateway-list 192.168.3.1", " excluded-ip-address 192.168.3.10 192.168.3.20", " lease day 0 hour 2 minute 0", " dhcp select global"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q\n%s", want, out)
		}
	}
}

func TestOtherDrafts(t *testing.T) {
	if out := DHCPRelay("GigabitEthernet0/0/2", "192.168.1.2"); !strings.Contains(out, " dhcp relay server-ip 192.168.1.2") || !strings.Contains(out, " dhcp select relay") {
		t.Errorf("中继草案不对:\n%s", out)
	}
	if out := OSPF(OSPFParams{ProcessID: 1, RouterID: "1.1.1.1", Area: "0.0.0.0", Networks: []string{"192.168.1.0 0.0.0.255"}}); !strings.Contains(out, "ospf 1") || !strings.Contains(out, "  network 192.168.1.0 0.0.0.255") {
		t.Errorf("OSPF 草案不对:\n%s", out)
	}
	if out := VRRP(VRRPParams{Iface: "GigabitEthernet0/0/0", VRID: 1, VIP: "192.168.1.254", Priority: 120, Preempt: true}); !strings.Contains(out, " vrrp vrid 1 virtual-ip 192.168.1.254") || !strings.Contains(out, " priority 120") {
		t.Errorf("VRRP 草案不对:\n%s", out)
	}
	if out := StaticRoutes([]Route{{Dest: "192.168.2.0", Mask: "255.255.255.0", NextHop: "192.168.1.1"}}); !strings.Contains(out, "ip route-static 192.168.2.0 255.255.255.0 192.168.1.1") {
		t.Errorf("静态路由草案不对:\n%s", out)
	}
}

func TestCampusStandard(t *testing.T) {
	spec := CampusStandard()
	if len(spec.Devices) != 13 || len(spec.Links) != 12 {
		t.Fatalf("标准拓扑应为 13 台设备、12 条连线，实际 %d/%d", len(spec.Devices), len(spec.Links))
	}
	tp, err := topo.Generate(spec)
	if err != nil {
		t.Fatalf("标准拓扑应能生成: %v", err)
	}
	if len(tp.Devices) != 13 || len(tp.Links) != 12 {
		t.Errorf("生成结果数量不对: %d/%d", len(tp.Devices), len(tp.Links))
	}
	data, err := topo.Marshal(tp)
	if err != nil {
		t.Fatalf("写回失败: %v", err)
	}
	back, err := topo.Parse(data)
	if err != nil {
		t.Fatalf("重新解析失败: %v", err)
	}
	if len(back.Devices) != 13 {
		t.Errorf("往返后设备数不对: %d", len(back.Devices))
	}
}

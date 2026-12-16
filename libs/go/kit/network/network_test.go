package network

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCreateNetworkRequestContract(t *testing.T) {
	data, err := json.Marshal(CreateNetworkRequest{ProjectID: "proj-1", Name: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"project_id":"proj-1","name":"private"}` {
		t.Fatalf("unexpected request contract: %s", data)
	}
}

func TestPortRoundTripPreservesOptionalFields(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	port := Port{
		ID:               "port-1",
		ProjectID:        "proj-1",
		NetworkID:        "net-1",
		DeviceID:         "server-1",
		DeviceOwner:      "compute:nova",
		BindingHostID:    "host-1",
		BindingStatus:    "active",
		BindingDetail:    "",
		MACAddress:       "fa:16:3e:00:00:01",
		FixedIPs:         []FixedIP{{SubnetID: "subnet-1", IPAddress: "10.0.0.10"}},
		Status:           "ACTIVE",
		VIFType:          "ovs",
		VNICType:         "normal",
		SecurityGroupIDs: []string{"sg-1"},
		CreatedAt:        created,
		UpdatedAt:        created,
	}
	data, err := json.Marshal(port)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Port
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ID != port.ID || decoded.MACAddress != port.MACAddress || decoded.BindingHostID != port.BindingHostID {
		t.Fatalf("identity fields were not preserved: %#v", decoded)
	}
	if len(decoded.FixedIPs) != 1 || decoded.FixedIPs[0].IPAddress != "10.0.0.10" {
		t.Fatalf("fixed IPs were not preserved: %#v", decoded.FixedIPs)
	}
	if len(decoded.SecurityGroupIDs) != 1 || decoded.SecurityGroupIDs[0] != "sg-1" {
		t.Fatalf("security groups were not preserved: %#v", decoded.SecurityGroupIDs)
	}
	if !decoded.CreatedAt.Equal(created) {
		t.Fatalf("timestamps were not preserved: %s", decoded.CreatedAt)
	}
}

func TestSubnetOmitsEmptyGatewayAndDHCPOptions(t *testing.T) {
	data, err := json.Marshal(Subnet{ID: "subnet-1", CIDR: "10.0.0.0/24", EnableDHCP: true})
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, absent := range []string{"gateway_ip", "dhcp_options_uuid"} {
		if strings.Contains(body, absent) {
			t.Fatalf("optional field %s should be omitted: %s", absent, body)
		}
	}
	if !strings.Contains(body, `"enable_dhcp":true`) {
		t.Fatalf("DHCP flag was not serialized: %s", body)
	}
}

func TestSubnetRoundTripKeepsGateway(t *testing.T) {
	original := Subnet{
		ID:              "subnet-1",
		NetworkID:       "net-1",
		CIDR:            "10.0.0.0/24",
		GatewayIP:       "10.0.0.1",
		EnableDHCP:      true,
		DHCPOptionsUUID: "dhcp-1",
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Subnet
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.GatewayIP != original.GatewayIP || decoded.DHCPOptionsUUID != original.DHCPOptionsUUID {
		t.Fatalf("gateway fields were not preserved: %#v", decoded)
	}
}

func TestRouterAndFloatingIPContracts(t *testing.T) {
	router := Router{ID: "router-1", EnableSNAT: true, SNATExternalIP: "203.0.113.10", Status: "ACTIVE"}
	data, err := json.Marshal(router)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if !strings.Contains(body, `"enable_snat":true`) || !strings.Contains(body, `"snat_external_ip":"203.0.113.10"`) {
		t.Fatalf("router SNAT contract changed: %s", body)
	}
	if strings.Contains(body, "external_network_id") {
		t.Fatalf("empty external network should be omitted: %s", body)
	}

	floatingIP := FloatingIP{ID: "fip-1", FloatingNetworkID: "net-ext", FloatingIP: "203.0.113.20", Status: "ACTIVE"}
	data, err = json.Marshal(floatingIP)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"floating_network_id":"net-ext"`) {
		t.Fatalf("floating IP contract changed: %s", data)
	}
}

func TestSecurityGroupRuleContract(t *testing.T) {
	request := CreateSecurityGroupRuleRequest{
		SecurityGroupID: "sg-1",
		Direction:       "ingress",
		EtherType:       "IPv4",
		Protocol:        "tcp",
		PortMin:         443,
		PortMax:         443,
		RemoteCIDR:      "0.0.0.0/0",
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, expected := range []string{`"direction":"ingress"`, `"ether_type":"IPv4"`, `"port_min":443`, `"remote_cidr":"0.0.0.0/0"`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("missing %s in %s", expected, body)
		}
	}
	if strings.Contains(body, "remote_group_id") {
		t.Fatalf("empty remote group should be omitted: %s", body)
	}
}

func TestRouterInterfaceAndBindingRequests(t *testing.T) {
	data, err := json.Marshal(CreateRouterInterfaceRequest{RouterID: "router-1", SubnetID: "subnet-1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"router_id":"router-1","subnet_id":"subnet-1"}` {
		t.Fatalf("unexpected router interface contract: %s", data)
	}
	data, err = json.Marshal(UpdatePortBindingRequest{BindingHostID: "host-1", BindingStatus: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "binding_detail") {
		t.Fatalf("empty binding detail should be omitted: %s", data)
	}
}

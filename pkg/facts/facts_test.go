package facts

import (
	"strings"
	"testing"
)

func TestCustom(t *testing.T) {
	m, err := parseCustom([]byte(`{"department":"eng","rings":["a"],"count":4,"test":false,"site":{"number":1.5}}`))
	if err != nil || m["count"] != int64(4) || m["test"] != false {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range []string{"x: null", "1: true", "x: 2026-10-01", "x: &anchor true", "x: !private abc", "x: .inf", "x: true\nx: false", "x: ok\n---\ny: bad", "x: " + strings.Repeat("x", 4097), "x: [[[[[[[[[1]]]]]]]]]", "x: 9223372036854775808"} {
		if _, err := parseCustom([]byte(bad)); err == nil {
			t.Errorf("accepted %.50s", bad)
		}
	}
}
func TestFirmware(t *testing.T) {
	b := []byte("\x01\x06\x00\x00\x01\x02Dell\x00Latitude\x00\x00\x03\x06\x00\x00\x00\x89\x00\x00")
	for i := range b {
		firmware(b[:i], new(Hardware))
	}
	var h Hardware
	firmware(b, &h)
	if h.Manufacturer != "Dell" || h.Model != "Latitude" || h.Chassis != "laptop" || h.ChassisType != 9 || h.Family != "" || h.SKU != "" {
		t.Fatalf("%+v", h)
	}
}

func TestFirmwareModelFields(t *testing.T) {
	bios := []byte("\x00\x06\x00\x00\x01\x02Contoso\x001.23.0\x00\x00")
	system := make([]byte, 27)
	system[0], system[1], system[4], system[5] = 1, 27, 1, 2
	system[0x19], system[0x1a] = 3, 4
	system = append(system, []byte("Microsoft Corporation\x00Virtual Machine\x00ABC\x00Example\x00\x00")...)
	var h Hardware
	firmware(append(bios, system...), &h)
	if h.BIOSVendor != "Contoso" || h.BIOSVersion != "1.23.0" || h.Family != "Example" || h.SKU != "ABC" || h.Virtualization != "hyperv" {
		t.Fatalf("%+v", h)
	}
}

func TestVirtualization(t *testing.T) {
	for _, tc := range []struct{ vendor, model, want string }{
		{"VMware, Inc.", "VMware20,1", "vmware"},
		{"innotek GmbH", "VirtualBox", "virtualbox"},
		{"Microsoft Corporation", "Surface Laptop", "unknown"},
		{"Other", "Virtual Machine", "unknown"},
		{"", "", "unknown"},
	} {
		if got := virtualization(tc.vendor, tc.model); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.vendor, tc.model, got, tc.want)
		}
	}
}

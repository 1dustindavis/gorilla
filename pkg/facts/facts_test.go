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
	if h.Manufacturer != "Dell" || h.Model != "Latitude" || h.Chassis != "laptop" {
		t.Fatalf("%+v", h)
	}
}

package facts

import (
	"bytes"
	"strings"
)

// firmware receives the SMBIOS structures after the RawSMBIOSData header.
func firmware(data []byte, h *Hardware) {
	// Only expose firmware strings used for model targeting. In particular,
	// skip system serial numbers, asset tags and UUIDs.
	for len(data) >= 4 {
		size := int(data[1])
		if size < 4 || size > len(data) || data[0] == 127 {
			return
		}
		end := bytes.Index(data[size:], []byte{0, 0})
		if end < 0 {
			return
		}
		fields := bytes.Split(data[size:size+end], []byte{0})
		field := func(index byte) string {
			if index == 0 || int(index) > len(fields) {
				return ""
			}
			return strings.TrimSpace(strings.ToValidUTF8(string(fields[index-1]), ""))
		}
		if size >= 6 {
			switch data[0] {
			case 0:
				h.BIOSVendor = field(data[4])
				h.BIOSVersion = field(data[5])
			case 1:
				h.Manufacturer = field(data[4])
				h.Model = field(data[5])
				if size >= 0x1b {
					h.SKU = field(data[0x19])
					h.Family = field(data[0x1a])
				}
				h.Virtualization = virtualization(h.Manufacturer, h.Model)
			case 3:
				h.ChassisType = int64(data[5] & 127)
				h.Chassis = "unknown"
				switch h.ChassisType {
				case 3, 4, 5, 6, 7, 13, 15, 16, 35, 36:
					h.Chassis = "desktop"
				case 8, 9, 10, 14, 31, 32:
					h.Chassis = "laptop"
				case 30:
					h.Chassis = "tablet"
				case 17, 23, 28, 29:
					h.Chassis = "server"
				}
			}
		}
		data = data[size+end+2:]
	}
}

// Recognize common guest firmware signatures. A missing signature cannot
// establish that the computer is physical.
func virtualization(manufacturer, model string) string {
	switch strings.ToLower(manufacturer) {
	case "microsoft corporation":
		if strings.EqualFold(model, "Virtual Machine") {
			return "hyperv"
		}
	case "vmware, inc.":
		if strings.HasPrefix(strings.ToLower(model), "vmware") {
			return "vmware"
		}
	case "innotek gmbh", "oracle corporation":
		if strings.EqualFold(model, "VirtualBox") {
			return "virtualbox"
		}
	}
	return "unknown"
}

package facts

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// NativeArchitecture reports the machine architecture even under emulation.
func NativeArchitecture() (string, error) {
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return "unknown", err
	}
	switch native {
	case 0x8664:
		return "amd64", nil
	case 0xaa64:
		return "arm64", nil
	case 0x14c:
		return "x86", nil
	default:
		return "unknown", nil
	}
}

func platform(s *Snapshot) error {
	v := windows.RtlGetVersion()
	s.OS = OS{
		Platform: "windows", Version: fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber),
		Major: int64(v.MajorVersion), Minor: int64(v.MinorVersion), Build: int64(v.BuildNumber),
		Edition: "unknown", ProductType: productType(v.ProductType), Revision: -1,
	}
	releaseInfo(&s.OS)
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var sku uint32
	ok, _, err := kernel.NewProc("GetProductInfo").Call(uintptr(v.MajorVersion), uintptr(v.MinorVersion), 0, 0, uintptr(unsafe.Pointer(&sku)))
	if ok == 0 {
		return fmt.Errorf("GetProductInfo: %w", err)
	}
	s.OS.EditionID = int64(sku)
	if edition := map[uint32]string{4: "Enterprise", 27: "EnterpriseN", 48: "Professional", 49: "ProfessionalN", 101: "Home", 100: "HomeSingleLanguage", 121: "Education", 122: "EducationN", 125: "EnterpriseS", 7: "ServerStandard", 8: "ServerDatacenter", 161: "ProfessionalWorkstation"}[sku]; edition != "" {
		s.OS.Edition = edition
	}
	h := &s.Hardware
	h.Architecture, err = NativeArchitecture()
	if err != nil {
		return err
	}
	var mem struct {
		Length, Load uint32
		Total        uint64
		Other        [6]uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	if ok, _, err := kernel.NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
		return err
	}
	h.MemoryBytes = int64(mem.Total)
	// Total physical memory available to Windows can be smaller than
	// the installed capacity reported by firmware.
	var kb uint64
	if ok, _, _ := kernel.NewProc("GetPhysicallyInstalledSystemMemory").Call(uintptr(unsafe.Pointer(&kb))); ok != 0 && kb <= math.MaxInt64/1024 {
		h.InstalledMemoryBytes = int64(kb) * 1024
	}
	const allProcessorGroups = 0xffff
	h.LogicalProcessors = int64(windows.GetActiveProcessorCount(allProcessorGroups))
	h.FirmwareType = "unknown"
	var kind uint32
	if ok, _, _ := kernel.NewProc("GetFirmwareType").Call(uintptr(unsafe.Pointer(&kind))); ok != 0 {
		switch kind {
		case 1:
			h.FirmwareType = "bios"
		case 2:
			h.FirmwareType = "uefi"
		}
	}
	var locale [85]uint16 // LOCALE_NAME_MAX_LENGTH
	if n, _, _ := kernel.NewProc("GetSystemDefaultLocaleName").Call(uintptr(unsafe.Pointer(&locale[0])), uintptr(len(locale))); n > 0 {
		s.System.Locale = windows.UTF16ToString(locale[:])
	}
	s.System.Hostname, err = os.Hostname()
	if err != nil {
		return err
	}
	var name *uint16
	var status uint32
	if err := windows.NetGetJoinInformation(nil, &name, &status); err != nil {
		return err
	}
	if name != nil {
		defer windows.NetApiBufferFree((*byte)(unsafe.Pointer(name)))
	}
	switch status {
	case windows.NetSetupUnjoined:
		s.System.JoinStatus = "unjoined"
	case windows.NetSetupWorkgroupName:
		s.System.JoinStatus = "workgroup"
		s.System.Workgroup = windows.UTF16PtrToString(name)
	case windows.NetSetupDomainName:
		s.System.JoinStatus = "domain"
		s.System.DomainJoined = true
		s.System.Domain = windows.UTF16PtrToString(name)
	default:
		return errors.New("unknown domain join status")
	}
	h.Virtualization = "unknown"
	h.Chassis = "unknown"
	table := kernel.NewProc("GetSystemFirmwareTable")
	const rsmb = 0x52534d42
	size, _, _ := table.Call(rsmb, 0, 0, 0)
	if size > 8 && size <= 4<<20 {
		buf := make([]byte, size)
		if n, _, _ := table.Call(rsmb, 0, uintptr(unsafe.Pointer(&buf[0])), size); n == size {
			firmware(buf[8:], h)
		}
	}
	return nil
}

func productType(kind byte) string {
	switch kind {
	case 1:
		return "workstation"
	case 2:
		return "domain_controller"
	case 3:
		return "server"
	default:
		return "unknown"
	}
}

// Read machine-wide release metadata from the native registry view, even
// when Gorilla runs under WOW64. Some Windows versions omit these values.
func releaseInfo(osFacts *OS) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return
	}
	defer key.Close()
	osFacts.DisplayVersion, _, _ = key.GetStringValue("DisplayVersion")
	osFacts.InstallationType, _, _ = key.GetStringValue("InstallationType")
	if revision, kind, err := key.GetIntegerValue("UBR"); err == nil && kind == registry.DWORD {
		osFacts.Revision = int64(revision)
	}
}

func trusted(sid *windows.SID) bool {
	return sid != nil && (sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

func checkProtection(sd *windows.SECURITY_DESCRIPTOR, file bool) error {
	unsafeACL := errors.New("custom facts require SYSTEM or Administrators ownership and restricted write access")
	owner, _, err := sd.Owner()
	if err != nil || !trusted(owner) {
		return unsafeACL
	}
	control, _, err := sd.Control()
	if err != nil || file && control&windows.SE_DACL_PROTECTED == 0 {
		return unsafeACL
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return unsafeACL
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return unsafeACL
		}
		const readOnly = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE | windows.GENERIC_READ | windows.GENERIC_EXECUTE
		if ace.Mask&^windows.ACCESS_MASK(readOnly) != 0 && !trusted((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
			return unsafeACL
		}
	}
	return nil
}

// Inspect the same open handle used to read policy. Deny concurrent writes and replacement.
func openTrusted(path string) (*os.File, error) {
	if _, err := os.Lstat(path); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 {
		return nil, errors.New("custom facts require a local absolute path")
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		p, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return nil, err
		}
		attr, err := windows.GetFileAttributes(p)
		if err != nil {
			return nil, err
		}
		if attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return nil, errors.New("reparse point in custom facts path")
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	const info = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	sd, err := windows.GetNamedSecurityInfo(filepath.Dir(path), windows.SE_FILE_OBJECT, info)
	if err != nil {
		return nil, err
	}
	if err := checkProtection(sd, false); err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(handle), path)
	var details windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &details); err != nil || details.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || details.NumberOfLinks != 1 {
		f.Close()
		return nil, errors.New("expected a regular custom facts file")
	}
	sd, err = windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, info)
	if err == nil {
		err = checkProtection(sd, true)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

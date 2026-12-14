package facts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func platform(s *Snapshot) error {
	v := windows.RtlGetVersion()
	s.OS = OS{"windows", fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber), int64(v.BuildNumber), "unknown"}
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var sku uint32
	ok, _, err := kernel.NewProc("GetProductInfo").Call(uintptr(v.MajorVersion), uintptr(v.MinorVersion), 0, 0, uintptr(unsafe.Pointer(&sku)))
	if ok == 0 {
		return fmt.Errorf("GetProductInfo: %w", err)
	}
	if edition := map[uint32]string{4: "Enterprise", 27: "EnterpriseN", 48: "Professional", 49: "ProfessionalN", 101: "Home", 100: "HomeSingleLanguage", 121: "Education", 122: "EducationN", 125: "EnterpriseS", 7: "ServerStandard", 8: "ServerDatacenter", 161: "ProfessionalWorkstation"}[sku]; edition != "" {
		s.OS.Edition = edition
	}
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return err
	}
	h := &s.Hardware
	h.Architecture = map[uint16]string{0x8664: "amd64", 0xaa64: "arm64", 0x14c: "x86"}[native]
	if h.Architecture == "" {
		h.Architecture = "unknown"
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
	if status == 0 {
		return errors.New("unknown domain join status")
	}
	if status == windows.NetSetupDomainName {
		s.System.DomainJoined = true
		s.System.Domain = windows.UTF16PtrToString(name)
	}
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

package report

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Create the directory with inheritance disabled before SQLite or JSONL
// opens any files. Administrators may add read-only collector ACEs.
func prepareDirectory(dir string) error {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	err = windows.CreateDirectory(path, &sa)
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	attr, err := windows.GetFileAttributes(path)
	if err != nil {
		return err
	}
	if attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attr&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("expected a local reporting directory")
	}
	sd, err = windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	trusted := func(s *windows.SID) bool {
		return s.IsWellKnown(windows.WinLocalSystemSid) || s.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if !trusted(owner) || acl == nil || control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("unexpected reporting owner or inherited permissions")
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
			return errors.New("unexpected reporting access rule")
		}
		if !trusted((*windows.SID)(unsafe.Pointer(&ace.SidStart))) && ace.Mask & ^windows.ACCESS_MASK(windows.FILE_GENERIC_READ|windows.FILE_GENERIC_EXECUTE) != 0 {
			return errors.New("reporting directory grants non-administrator write access")
		}
	}
	return nil
}

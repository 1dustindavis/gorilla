//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

const manifestSecurityInformation = windows.OWNER_SECURITY_INFORMATION |
	windows.DACL_SECURITY_INFORMATION | windows.LABEL_SECURITY_INFORMATION

type manifestProtection struct {
	owner     *windows.SID
	dacl      *windows.ACL
	label     *windows.ACL
	protected bool
}

func preserveManifestPermissions(candidate *os.File, path string) error {
	destination, err := windowsNativeFilePath(path)
	if err != nil {
		return err
	}
	source, err := windowsNativeFilePath(candidate.Name())
	if err != nil {
		return err
	}
	previous, err := readManifestProtection(destination)
	if err != nil {
		return fmt.Errorf("read existing manifest security: %w", err)
	}
	staged, err := readManifestProtection(source)
	if err != nil {
		return fmt.Errorf("read staged manifest security: %w", err)
	}
	if same, err := previous.matches(staged); same || err != nil {
		return err
	}

	information := windows.SECURITY_INFORMATION(0)
	var owner *windows.SID
	if !previous.owner.Equals(staged.owner) {
		information |= windows.OWNER_SECURITY_INFORMATION
		owner = previous.owner
	}
	previousDACL, err := previous.daclString()
	if err != nil {
		return err
	}
	stagedDACL, err := staged.daclString()
	if err != nil {
		return err
	}
	var dacl *windows.ACL
	if previous.protected != staged.protected || previousDACL != stagedDACL {
		if !previous.protected {
			return errors.New("cannot safely retain a custom unprotected manifest DACL during atomic replacement")
		}
		information |= windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
		dacl = previous.dacl
	}
	previousLabel, err := previous.labelString()
	if err != nil {
		return err
	}
	stagedLabel, err := staged.labelString()
	if err != nil {
		return err
	}
	var label *windows.ACL
	if previousLabel == stagedLabel {
		label = nil
	} else if previous.label != nil {
		information |= windows.LABEL_SECURITY_INFORMATION
		label = previous.label
	} else if staged.label != nil {
		return errors.New("staged manifest inherited a mandatory integrity label missing from the existing manifest")
	}

	// Copy the metadata before writing manifest data. A denied update must
	// leave the existing manifest and its security descriptor in place.
	if err := windows.SetNamedSecurityInfo(source, windows.SE_FILE_OBJECT, information, owner, nil, dacl, label); err != nil {
		return err
	}
	staged, err = readManifestProtection(source)
	if err != nil {
		return fmt.Errorf("verify staged manifest security: %w", err)
	}
	same, err := previous.matches(staged)
	if err != nil {
		return err
	}
	if !same {
		expected, expectedErr := previous.accessLists()
		actual, actualErr := staged.accessLists()
		return fmt.Errorf(
			"staged manifest security differs from the existing manifest: ownerEqual=%t protected=%t/%t accessLists=%q/%q encodeErrors=%v/%v",
			previous.owner.Equals(staged.owner),
			previous.protected,
			staged.protected,
			expected,
			actual,
			expectedErr,
			actualErr,
		)
	}
	return nil
}

func (p manifestProtection) daclString() (string, error) {
	descriptor, err := windows.NewSecurityDescriptor()
	if err != nil {
		return "", err
	}
	if err := descriptor.SetDACL(p.dacl, true, false); err != nil {
		return "", err
	}
	sddl := descriptor.String()
	if sddl == "" {
		return "", errors.New("encode manifest DACL")
	}
	return sddl, nil
}

func (p manifestProtection) labelString() (string, error) {
	if p.label == nil {
		return "", nil
	}
	descriptor, err := windows.NewSecurityDescriptor()
	if err != nil {
		return "", err
	}
	if err := descriptor.SetSACL(p.label, true, false); err != nil {
		return "", err
	}
	sddl := descriptor.String()
	if sddl == "" {
		return "", errors.New("encode manifest integrity label")
	}
	return sddl, nil
}

func readManifestProtection(path string) (manifestProtection, error) {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, manifestSecurityInformation)
	if err != nil {
		return manifestProtection{}, err
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return manifestProtection{}, err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return manifestProtection{}, err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return manifestProtection{}, err
	}
	// The query requests LABEL_SECURITY_INFORMATION, so a returned SACL
	// contains only the label.
	label, _, err := descriptor.SACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return manifestProtection{}, err
	}
	if label != nil && label.AceCount == 0 {
		label = nil
	}
	return manifestProtection{owner: owner, dacl: dacl, label: label, protected: control&windows.SE_DACL_PROTECTED != 0}, nil
}

func (p manifestProtection) matches(other manifestProtection) (bool, error) {
	if p.protected != other.protected || !p.owner.Equals(other.owner) {
		return false, nil
	}
	expected, err := p.accessLists()
	if err != nil {
		return false, err
	}
	actual, err := other.accessLists()
	return actual == expected, err
}

// Compare ACEs independently of incidental metadata, such as the owner's
// primary group and the flag Windows sets after automatic inheritance.
func (p manifestProtection) accessLists() (string, error) {
	descriptor, err := windows.NewSecurityDescriptor()
	if err != nil {
		return "", err
	}
	if err := descriptor.SetDACL(p.dacl, true, false); err != nil {
		return "", err
	}
	if p.label != nil {
		if err := descriptor.SetSACL(p.label, true, false); err != nil {
			return "", err
		}
	}
	sddl := descriptor.String()
	if sddl == "" {
		return "", errors.New("encode manifest access lists")
	}
	return sddl, nil
}

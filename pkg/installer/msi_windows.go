//go:build windows

package installer

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	msiDLL              = windows.NewLazySystemDLL("msi.dll")
	enumRelatedProducts = msiDLL.NewProc("MsiEnumRelatedProductsW")
	getProductInfoEx    = msiDLL.NewProc("MsiGetProductInfoExW")
)

func relatedMSIProducts(upgradeCode string) ([]string, error) {
	upgrade, err := windows.UTF16PtrFromString(upgradeCode)
	if err != nil {
		return nil, err
	}
	// Windows Installer requires all calls in an enumeration on the same thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var products []string
	for index := 0; ; index++ {
		var code [39]uint16 // braced GUID and terminating NUL
		status, _, _ := enumRelatedProducts.Call(uintptr(unsafe.Pointer(upgrade)), 0, uintptr(index), uintptr(unsafe.Pointer(&code[0])))
		switch windows.Errno(status) {
		case windows.ERROR_NO_MORE_ITEMS:
			return products, nil
		case windows.ERROR_SUCCESS:
			products = append(products, windows.UTF16ToString(code[:]))
		default:
			return nil, fmt.Errorf("enumerating MSI upgrade code %s: %w", upgradeCode, windows.Errno(status))
		}
	}
}

func machineMSIInstalled(productCode string) (bool, error) {
	const installContextMachine = 4
	product, err := windows.UTF16PtrFromString(productCode)
	if err != nil {
		return false, err
	}
	property, _ := windows.UTF16PtrFromString("State")
	var state [16]uint16
	size := uint32(len(state))
	status, _, _ := getProductInfoEx.Call(uintptr(unsafe.Pointer(product)), 0, installContextMachine,
		uintptr(unsafe.Pointer(property)), uintptr(unsafe.Pointer(&state[0])), uintptr(unsafe.Pointer(&size)))
	switch windows.Errno(status) {
	case windows.ERROR_UNKNOWN_PRODUCT:
		return false, nil
	case windows.ERROR_SUCCESS:
		// INSTALLPROPERTY_PRODUCTSTATE is 5 for installed and 1 for advertised.
		return windows.UTF16ToString(state[:]) == "5", nil
	default:
		return false, fmt.Errorf("checking MSI product %s: %w", productCode, windows.Errno(status))
	}
}

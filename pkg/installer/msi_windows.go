//go:build windows

package installer

import (
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	msiDLL              = windows.NewLazySystemDLL("msi.dll")
	enumRelatedProducts = msiDLL.NewProc("MsiEnumRelatedProductsW")
	getProductInfoEx    = msiDLL.NewProc("MsiGetProductInfoExW")
)

var msiPropertyName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// msiexec expects NAME="a b". Go's default Windows quoting produces "NAME=a b".
// Keep normal escaping for the executable, package path and switches.
func quoteMSIProperties(cmd *exec.Cmd) {
	args := make([]string, len(cmd.Args))
	for i, arg := range cmd.Args {
		name, value, ok := strings.Cut(arg, "=")
		if ok && msiPropertyName.MatchString(name) && (value == "" || strings.ContainsAny(value, " \t\"")) {
			args[i] = name + `="` + strings.ReplaceAll(value, `"`, `""`) + `"`
		} else {
			args[i] = syscall.EscapeArg(arg)
		}
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CmdLine = strings.Join(args, " ")
}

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

func setRestartMarker() error {
	parent, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Gorilla`, registry.CREATE_SUB_KEY|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer parent.Close()
	return createRestartMarker(parent)
}

// registry.CreateKey only creates persistent keys. A volatile child survives
// service restarts but Windows discards it when the machine hive unloads.
func createRestartMarker(parent registry.Key) error {
	const regOptionVolatile = 1
	name, _ := windows.UTF16PtrFromString("RestartRequired")
	var key registry.Key
	create := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyExW")
	status, _, _ := create.Call(uintptr(parent), uintptr(unsafe.Pointer(name)), 0, 0,
		regOptionVolatile, registry.READ|registry.WOW64_64KEY, 0, uintptr(unsafe.Pointer(&key)), 0)
	if status != 0 {
		return windows.Errno(status)
	}
	return key.Close()
}

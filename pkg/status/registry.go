//go:build windows
// +build windows

package status

import (
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	registry "golang.org/x/sys/windows/registry"
)

// checkValues returns true if all of our desired values exist
func checkValues(values []string) (valuesExist bool) {
	var nameExists bool
	var versionExists bool
	var uninstallExists bool

	for _, value := range values {
		if value == "DisplayName" {
			nameExists = true
		}
		if value == "DisplayVersion" {
			versionExists = true
		}
		if value == "UninstallString" {
			uninstallExists = true
		}
	}

	return nameExists && versionExists && uninstallExists
}

func getUninstallKeys() (installedItems map[string]RegistryApplication, checkErr error) {
	// Both Uninstall paths (64 & 32 bits apps)
	regPaths := []string{`Software\Microsoft\Windows\CurrentVersion\Uninstall`,
		`Software\Wow6432Node\Microsoft\Windows\CurrentVersion\Uninstall`}
	return getUninstallKeysFrom(registry.LOCAL_MACHINE, regPaths)
}

func getUninstallKeysFrom(root registry.Key, regPaths []string) (installedItems map[string]RegistryApplication, checkErr error) {
	installedItems = make(map[string]RegistryApplication)

	for _, regPath := range regPaths {
		key, checkErr := registry.OpenKey(root, regPath, registry.READ)
		if checkErr != nil {
			gorillalog.Warn("Unable to read registry key:", checkErr)
			return installedItems, checkErr
		}
		// Get all the subkeys under Uninstall
		subKeys, checkErr := key.ReadSubKeyNames(0)
		key.Close()
		if checkErr != nil {
			gorillalog.Warn("Unable to read registry sub keys:", checkErr)
			return installedItems, checkErr
		}

		for _, item := range subKeys {
			itemKeyName := regPath + `\` + item
			installedItem, found, err := readUninstallKey(root, itemKeyName)
			if err != nil {
				return installedItems, err
			}
			if !found {
				continue
			}
			cacheKey := installedItem.Name
			if _, exists := installedItems[cacheKey]; exists {
				cacheKey = installedItem.Key
			}
			installedItems[cacheKey] = installedItem
		}
	}
	return installedItems, checkErr
}

func readUninstallKey(root registry.Key, itemKeyName string) (RegistryApplication, bool, error) {
	itemKey, err := registry.OpenKey(root, itemKeyName, registry.READ)
	if err != nil {
		gorillalog.Warn("Unable to read registry key:", err)
		return RegistryApplication{}, false, err
	}
	defer itemKey.Close()

	itemValues, err := itemKey.ReadValueNames(0)
	if err != nil {
		gorillalog.Warn("Unable to read registry value names:", err)
		return RegistryApplication{}, false, err
	}
	if !checkValues(itemValues) {
		return RegistryApplication{}, false, nil
	}

	installedItem := RegistryApplication{Key: itemKeyName}
	installedItem.Name, _, err = itemKey.GetStringValue("DisplayName")
	if err != nil {
		gorillalog.Warn("Unable to read DisplayName", err)
		return RegistryApplication{}, false, err
	}
	installedItem.Version, _, err = itemKey.GetStringValue("DisplayVersion")
	if err != nil {
		gorillalog.Warn("Unable to read DisplayVersion", err)
		return RegistryApplication{}, false, err
	}
	installedItem.Uninstall, _, err = itemKey.GetStringValue("UninstallString")
	if err != nil {
		gorillalog.Warn("Unable to read UninstallString", err)
		return RegistryApplication{}, false, err
	}
	return installedItem, true, nil
}

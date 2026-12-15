package installer

import (
	"fmt"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/catalog"
)

// An upgrade code can span multiple editions or architectures. Never pick
// a product by enumeration order or remove every member of a family.
func resolveMSIProduct(u catalog.InstallerItem, related func(string) ([]string, error), installed func(string) (bool, error)) (string, error) {
	code := strings.ToUpper(u.ProductCode)
	products := []string{code}
	if u.UpgradeCode != "" {
		code = strings.ToUpper(u.UpgradeCode)
		var err error
		products, err = related(code)
		if err != nil {
			return "", err
		}
	}
	var match string
	for _, product := range products {
		ok, err := installed(product)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		if match != "" {
			return "", fmt.Errorf("multiple machine-wide MSI products match %s, specify product_code", code)
		}
		match = product
	}
	if match == "" {
		return "", fmt.Errorf("no installed machine-wide MSI product matches %s", code)
	}
	return match, nil
}

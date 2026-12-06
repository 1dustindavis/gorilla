package service

import (
	"fmt"
	"runtime/debug"

	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

// logServicePanic is called from a deferred recovery boundary. Avoid exposing
// the panic value, which may contain repository URLs or credentials.
func logServicePanic(operation string) error {
	err := fmt.Errorf("internal service panic during %s", operation)
	gorillalog.Warn(err, "\n"+string(debug.Stack()))
	return err
}

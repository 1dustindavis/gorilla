//go:build !windows

package executionlock

// Acquire is a no-op on Gorilla's non-Windows development targets.
func Acquire(string) (func(), error) {
	return func() {}, nil
}

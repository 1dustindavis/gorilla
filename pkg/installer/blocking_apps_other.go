//go:build !windows

package installer

func runningBlockingApp(map[string]bool) (string, error) {
	return "", nil
}

//go:build !windows

package report

const historySupported = false

func prepareDirectory(string) error { return nil }
func (*history) persist(bool) error { return nil }

//go:build !linux

package commands

func diskUsage(path string) (total, used uint64, ok bool) {
	return 0, 0, false
}

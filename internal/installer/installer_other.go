//go:build !windows

package installer

func checkRegistryKey(path string) bool {
	return false
}

func getRegistryValue(path, name string) string {
	return ""
}

//go:build !linux

package gateway

// Only the Linux add-on has a preflight check. Developer builds still handle
// write and sync errors before publishing a file.
func checkSpace(string, int64) error { return nil }

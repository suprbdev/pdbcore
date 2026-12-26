//go:build !unix

package loader

// checkCacheDir does nothing where file modes do not say who can write.
func checkCacheDir(string) error { return nil }

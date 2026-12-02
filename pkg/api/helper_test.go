package api

import "os"

// writeFile is a test helper for corrupting the ledger on disk.
func writeFile(path string, b []byte) error {
	return os.WriteFile(path, b, 0o600)
}

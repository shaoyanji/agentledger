package sign

import "os"

// writeTestFile is a test helper for writing malformed key files.
func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

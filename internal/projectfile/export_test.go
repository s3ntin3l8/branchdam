package projectfile

// SupportedExtensions returns a slice of all registered file extensions.
func SupportedExtensions() []string {
	mu.RLock()
	defer mu.RUnlock()

	exts := make([]string, 0, len(registry))
	for ext := range registry {
		exts = append(exts, ext)
	}
	return exts
}

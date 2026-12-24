package naming

import "strings"

// IsPixelRawBurst reports whether fileName carries a Google Pixel RAW+JPEG
// pair marker (".RAW-01.COVER", ".RAW-02.ORIGINAL", ...).
func IsPixelRawBurst(fileName string) bool {
	base, _ := splitBase(fileName)
	return pixelRawBurstStart(strings.TrimSpace(base)) >= 0
}

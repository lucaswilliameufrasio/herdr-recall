package contract

import (
	"unicode"
	"unicode/utf8"
)

// SessionNameOK reports whether a name can be passed as a Herdr session
// argument. The caller still refuses the name "default".
func SessionNameOK(name string) bool {
	count := utf8.RuneCountInString(name)
	if count < 1 || count > 64 {
		return false
	}
	for i, r := range name {
		if r > unicode.MaxASCII {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		if (r == '-' || r == '_') && i > 0 {
			continue
		}
		return false
	}
	return true
}

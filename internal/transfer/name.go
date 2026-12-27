package transfer

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Name is a suggested leaf name, never a path. Apply Windows rules on all
// platforms because a saved file may later be copied to a different device.
func Name(raw string) string {
	raw = raw[strings.LastIndexAny(raw, "/\\")+1:]
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError {
			continue
		}
		if strings.ContainsRune("<>:\"|?*", r) {
			r = '_'
		}
		if b.Len()+utf8.RuneLen(r) > 240 {
			break
		}
		b.WriteRune(r)
	}
	name := strings.Trim(b.String(), " .")
	if name == "" {
		return "attachment"
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimSpace(stem))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return "_" + name
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		tail := stem[3:]
		if utf8.RuneCountInString(tail) == 1 && strings.Contains("0123456789¹²³", tail) {
			return "_" + name
		}
	}
	return name
}

package storage

import (
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxPortableNameRunes  = 255
	invalidPortableChars  = `<>:"/\|?*`
	controlCharacterLimit = 0x1F
)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM0": {}, "COM1": {}, "COM2": {}, "COM3": {}, "COM4": {},
	"COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT0": {}, "LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {},
	"LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// NameValidationIssue describes why a candidate filename is invalid.
type NameValidationIssue struct {
	Reason  string
	Message string
	Params  map[string]any
}

// Details returns a fresh public diagnostic map matching the API error contract.
func (i NameValidationIssue) Details() map[string]any {
	params := make(map[string]any, len(i.Params))
	maps.Copy(params, i.Params)
	return map[string]any{
		"reason": i.Reason,
		"params": params,
	}
}

// ValidatePortableName validates Windows-compatible portable filenames shared by
// Local and OneDrive providers.
func ValidatePortableName(name string) *NameValidationIssue {
	if name == "" || isBlankName(name) {
		return &NameValidationIssue{
			Reason:  "NAME_EMPTY",
			Message: "Filename cannot be empty",
			Params:  map[string]any{},
		}
	}
	if name == "." || name == ".." {
		return &NameValidationIssue{
			Reason:  "NAME_DOT_SEGMENT",
			Message: "Filename cannot be '.' or '..'",
			Params:  map[string]any{},
		}
	}
	for _, r := range name {
		if r <= controlCharacterLimit || strings.ContainsRune(invalidPortableChars, r) {
			chars := make([]string, 0, len(invalidPortableChars))
			for _, ch := range invalidPortableChars {
				chars = append(chars, string(ch))
			}
			return &NameValidationIssue{
				Reason:  "NAME_INVALID_CHARACTERS",
				Message: "Filename contains invalid characters",
				Params: map[string]any{
					"characters":         chars,
					"control_characters": fmt.Sprintf("U+0000\u2013U+%04X", controlCharacterLimit),
				},
			}
		}
	}
	if strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return &NameValidationIssue{
			Reason:  "NAME_INVALID_ENDING",
			Message: "Filename cannot end with a space or period",
			Params:  map[string]any{},
		}
	}
	stem, _, _ := strings.Cut(name, ".")
	if _, reserved := windowsReservedNames[strings.ToUpper(stem)]; reserved {
		return &NameValidationIssue{
			Reason:  "NAME_RESERVED_WINDOWS",
			Message: "Filename uses a reserved Windows name",
			Params:  map[string]any{},
		}
	}
	if utf8.RuneCountInString(name) > maxPortableNameRunes {
		return &NameValidationIssue{
			Reason:  "NAME_TOO_LONG",
			Message: fmt.Sprintf("Filename is longer than %d characters", maxPortableNameRunes),
			Params:  map[string]any{"max_length": maxPortableNameRunes},
		}
	}
	return nil
}

func isBlankName(name string) bool {
	for _, r := range name {
		if !unicode.IsSpace(r) && (r < 0x1C || r > 0x1F) {
			return false
		}
	}
	return true
}

// CaseFold performs Unicode full case folding (CaseFolding.txt status C + F),
// matching Python's str.casefold() for portable name comparison and sorting.
func CaseFold(s string) string {
	// Fast path: pure ASCII with no uppercase letters needs no allocation.
	needFold := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= utf8.RuneSelf || (b >= 'A' && b <= 'Z') {
			needFold = true
			break
		}
	}
	if !needFold {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			if r >= 'A' && r <= 'Z' {
				b.WriteByte(byte(r + ('a' - 'A')))
			} else {
				b.WriteByte(byte(r))
			}
			continue
		}
		if expanded, ok := fullCaseFold[r]; ok {
			b.WriteString(expanded)
			continue
		}
		if mapped, ok := specialSingleCaseFold[r]; ok {
			b.WriteRune(mapped)
			continue
		}
		// Unicode CaseFolding maps Cherokee small letters (U+AB70..U+ABBF) to uppercase (U+13A0..U+13EF)
		// and keeps Cherokee uppercase (U+13A0..U+13F5) intact.
		if r >= 0x13A0 && r <= 0x13F5 {
			b.WriteRune(r)
			continue
		}
		if r >= 0xAB70 && r <= 0xABBF {
			b.WriteRune(r - 0xAB70 + 0x13A0)
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// Single-rune CaseFolding.txt status C mappings that differ from unicode.ToLower.
var specialSingleCaseFold = map[rune]rune{
	0x00B5: 0x03BC, // MICRO SIGN -> GREEK SMALL LETTER MU
	0x017F: 0x0073, // LATIN SMALL LETTER LONG S -> s
	0x0345: 0x03B9, // COMBINING GREEK YPOGEGRAMMENI -> iota
	0x03C2: 0x03C3, // GREEK SMALL LETTER FINAL SIGMA -> sigma
	0x03D0: 0x03B2, // GREEK BETA SYMBOL -> beta
	0x03D1: 0x03B8, // GREEK THETA SYMBOL -> theta
	0x03D5: 0x03C6, // GREEK PHI SYMBOL -> phi
	0x03D6: 0x03C0, // GREEK PI SYMBOL -> pi
	0x03F0: 0x03BA, // GREEK KAPPA SYMBOL -> kappa
	0x03F1: 0x03C1, // GREEK RHO SYMBOL -> rho
	0x03F5: 0x03B5, // GREEK LUNATE EPSILON SYMBOL -> epsilon
	0x13F8: 0x13F0, // CHEROKEE SMALL LETTER YE -> YE
	0x13F9: 0x13F1, // CHEROKEE SMALL LETTER YI -> YI
	0x13FA: 0x13F2, // CHEROKEE SMALL LETTER YO -> YO
	0x13FB: 0x13F3, // CHEROKEE SMALL LETTER YU -> YU
	0x13FC: 0x13F4, // CHEROKEE SMALL LETTER YV -> YV
	0x13FD: 0x13F5, // CHEROKEE SMALL LETTER MV -> MV
	0x1C80: 0x0432, // CYRILLIC SMALL LETTER ROUNDED VE -> ve
	0x1C81: 0x0434, // CYRILLIC SMALL LETTER LONG-LEGGED DE -> de
	0x1C82: 0x043E, // CYRILLIC SMALL LETTER NARROW O -> o
	0x1C83: 0x0441, // CYRILLIC SMALL LETTER WIDE ES -> es
	0x1C84: 0x0442, // CYRILLIC SMALL LETTER TALL TE -> te
	0x1C85: 0x0442, // CYRILLIC SMALL LETTER THREE-LEGGED TE -> te
	0x1C86: 0x044A, // CYRILLIC SMALL LETTER TALL HARD SIGN -> hard sign
	0x1C87: 0x0463, // CYRILLIC SMALL LETTER TALL YAT -> yat
	0x1C88: 0xA64B, // CYRILLIC SMALL LETTER UNBLENDED UK -> monograph uk
	0x1E9B: 0x1E61, // LATIN SMALL LETTER LONG S WITH DOT ABOVE -> s with dot above
	0x1FBE: 0x03B9, // GREEK PROSGEGRAMMENI -> iota
}

// Multi-rune CaseFolding.txt status F mappings.
var fullCaseFold = map[rune]string{
	0x00DF: "ss",
	0x0130: "i\u0307",
	0x0149: "\u02bc\u006e",
	0x01F0: "\u006a\u030c",
	0x0390: "\u03b9\u0308\u0301",
	0x03B0: "\u03c5\u0308\u0301",
	0x0587: "\u0565\u0582",
	0x1E96: "\u0068\u0331",
	0x1E97: "\u0074\u0308",
	0x1E98: "\u0077\u030a",
	0x1E99: "\u0079\u030a",
	0x1E9A: "\u0061\u02be",
	0x1E9E: "ss",
	0x1F50: "\u03c5\u0313",
	0x1F52: "\u03c5\u0313\u0300",
	0x1F54: "\u03c5\u0313\u0301",
	0x1F56: "\u03c5\u0313\u0342",
	0x1F80: "\u1f00\u03b9",
	0x1F81: "\u1f01\u03b9",
	0x1F82: "\u1f02\u03b9",
	0x1F83: "\u1f03\u03b9",
	0x1F84: "\u1f04\u03b9",
	0x1F85: "\u1f05\u03b9",
	0x1F86: "\u1f06\u03b9",
	0x1F87: "\u1f07\u03b9",
	0x1F88: "\u1f00\u03b9",
	0x1F89: "\u1f01\u03b9",
	0x1F8A: "\u1f02\u03b9",
	0x1F8B: "\u1f03\u03b9",
	0x1F8C: "\u1f04\u03b9",
	0x1F8D: "\u1f05\u03b9",
	0x1F8E: "\u1f06\u03b9",
	0x1F8F: "\u1f07\u03b9",
	0x1F90: "\u1f20\u03b9",
	0x1F91: "\u1f21\u03b9",
	0x1F92: "\u1f22\u03b9",
	0x1F93: "\u1f23\u03b9",
	0x1F94: "\u1f24\u03b9",
	0x1F95: "\u1f25\u03b9",
	0x1F96: "\u1f26\u03b9",
	0x1F97: "\u1f27\u03b9",
	0x1F98: "\u1f20\u03b9",
	0x1F99: "\u1f21\u03b9",
	0x1F9A: "\u1f22\u03b9",
	0x1F9B: "\u1f23\u03b9",
	0x1F9C: "\u1f24\u03b9",
	0x1F9D: "\u1f25\u03b9",
	0x1F9E: "\u1f26\u03b9",
	0x1F9F: "\u1f27\u03b9",
	0x1FA0: "\u1f60\u03b9",
	0x1FA1: "\u1f61\u03b9",
	0x1FA2: "\u1f62\u03b9",
	0x1FA3: "\u1f63\u03b9",
	0x1FA4: "\u1f64\u03b9",
	0x1FA5: "\u1f65\u03b9",
	0x1FA6: "\u1f66\u03b9",
	0x1FA7: "\u1f67\u03b9",
	0x1FA8: "\u1f60\u03b9",
	0x1FA9: "\u1f61\u03b9",
	0x1FAA: "\u1f62\u03b9",
	0x1FAB: "\u1f63\u03b9",
	0x1FAC: "\u1f64\u03b9",
	0x1FAD: "\u1f65\u03b9",
	0x1FAE: "\u1f66\u03b9",
	0x1FAF: "\u1f67\u03b9",
	0x1FB2: "\u1f70\u03b9",
	0x1FB3: "\u03b1\u03b9",
	0x1FB4: "\u03ac\u03b9",
	0x1FB6: "\u03b1\u0342",
	0x1FB7: "\u03b1\u0342\u03b9",
	0x1FBC: "\u03b1\u03b9",
	0x1FC2: "\u1f74\u03b9",
	0x1FC3: "\u03b7\u03b9",
	0x1FC4: "\u03ae\u03b9",
	0x1FC6: "\u03b7\u0342",
	0x1FC7: "\u03b7\u0342\u03b9",
	0x1FCC: "\u03b7\u03b9",
	0x1FD2: "\u03b9\u0308\u0300",
	0x1FD3: "\u03b9\u0308\u0301",
	0x1FD6: "\u03b9\u0342",
	0x1FD7: "\u03b9\u0308\u0342",
	0x1FE2: "\u03c5\u0308\u0300",
	0x1FE3: "\u03c5\u0308\u0301",
	0x1FE4: "\u03c1\u0313",
	0x1FE6: "\u03c5\u0342",
	0x1FE7: "\u03c5\u0308\u0342",
	0x1FF2: "\u1f7c\u03b9",
	0x1FF3: "\u03c9\u03b9",
	0x1FF4: "\u03ce\u03b9",
	0x1FF6: "\u03c9\u0342",
	0x1FF7: "\u03c9\u0342\u03b9",
	0x1FFC: "\u03c9\u03b9",
	0xFB00: "ff",
	0xFB01: "fi",
	0xFB02: "fl",
	0xFB03: "ffi",
	0xFB04: "ffl",
	0xFB05: "st",
	0xFB06: "st",
	0xFB13: "\u0574\u0576",
	0xFB14: "\u0574\u0565",
	0xFB15: "\u0574\u056b",
	0xFB16: "\u057e\u0576",
	0xFB17: "\u0574\u056d",
}

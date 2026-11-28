package rules

import (
	"encoding/json"
	"strings"
	"unicode"
)

var (
	caseModes          = []string{"capitalize_words", "lower", "upper", "invert", "capitalize_first", "sentence", "none"}
	extensionCaseModes = []string{"none", "upper", "lower"}
)

type caseConfig struct {
	mode            string
	fragments       string
	preserveCase    bool
	ignoreExtension bool
	extensionCase   string
}

func compileCase(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := caseConfig{
		mode:            r.enum("mode", "capitalize_words", caseModes),
		fragments:       r.text("fragments", "", 0),
		preserveCase:    r.flag("preserve_case", false),
		ignoreExtension: r.flag("ignore_extension", true),
		extensionCase:   r.enum("extension_case", "none", extensionCaseModes),
	}
	r.forbidExtra()
	if len(r.issues) != 0 {
		return nil, r.issues
	}
	return caseRule(cfg), nil
}

func caseRule(cfg caseConfig) action {
	type fragment struct {
		matcher literalMatcher
		text    string
	}
	var fragments []fragment
	for _, text := range strings.Split(cfg.fragments, ",") {
		text = strings.TrimFunc(text, func(ch rune) bool {
			return unicode.IsSpace(ch) || ch >= 0x1C && ch <= 0x1F
		})
		if text != "" {
			patterns := []string{text}
			if converted := convertCase(text, cfg.mode, cfg.preserveCase); converted != text {
				patterns = append(patterns, converted)
			}
			fragments = append(fragments, fragment{newLiteralMatcher(patterns, true, alphaNumeric), text})
		}
	}
	return func(name string, item itemContext) (string, error) {
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		stem = convertCase(stem, cfg.mode, cfg.preserveCase)
		for _, f := range fragments {
			stem = f.matcher.replace(stem, f.text, "all")
		}
		name = stem + extension
		if cfg.extensionCase != "none" && !item.directory {
			stem, extension = splitName(name, true, false)
			name = stem + convertCase(extension, cfg.extensionCase, false)
		}
		return name, nil
	}
}

func convertCase(text, mode string, preserve bool) string {
	switch mode {
	case "none":
		return text
	case "lower", "upper", "invert":
		return mapCase(text, mode)
	}
	if !preserve {
		text = mapCase(text, "lower")
	}
	var result strings.Builder
	initial := true
	for _, ch := range text {
		letter := unicode.IsLetter(ch)
		switch {
		case initial && letter:
			writeUpper(&result, ch)
			initial = false
		default:
			result.WriteRune(ch)
		}
		switch mode {
		case "capitalize_words":
			if !letter && !unicode.In(ch, unicode.N, unicode.M) && ch != '\'' && ch != '’' {
				initial = true
			}
		case "sentence":
			if strings.ContainsRune(".!?。！？", ch) {
				initial = true
			}
		}
	}
	return result.String()
}

func mapCase(text, mode string) string {
	var result strings.Builder
	var chars []rune
	if mode != "upper" {
		chars = []rune(text)
	}
	index := 0
	for _, ch := range text {
		switch {
		case mode == "upper" || mode == "invert" && isLower(ch):
			writeUpper(&result, ch)
		case mode == "lower" || mode == "invert" && isUpper(ch):
			switch {
			case ch == 'İ':
				result.WriteString("i\u0307")
			case ch == 'Σ' && isFinalSigma(chars, index):
				result.WriteRune('ς')
			default:
				result.WriteRune(unicode.ToLower(ch))
			}
		default:
			result.WriteRune(ch)
		}
		index++
	}
	return result.String()
}

func writeUpper(out *strings.Builder, ch rune) {
	if expanded, ok := fullUpper[ch]; ok {
		out.WriteString(expanded)
		return
	}
	out.WriteRune(unicode.ToUpper(ch))
}

func alphaNumeric(ch rune) bool {
	return unicode.In(ch, unicode.L, unicode.N)
}

func isLower(ch rune) bool {
	return unicode.In(ch, unicode.Ll, unicode.Other_Lowercase)
}

func isUpper(ch rune) bool {
	return unicode.In(ch, unicode.Lu, unicode.Other_Uppercase)
}

func isCased(ch rune) bool {
	return isLower(ch) || isUpper(ch) || unicode.IsTitle(ch)
}

func caseIgnorable(ch rune) bool {
	return unicode.In(ch, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk) ||
		strings.ContainsRune(caseIgnorablePunctuation, ch)
}

func isFinalSigma(chars []rune, at int) bool {
	left := at - 1
	for left >= 0 && caseIgnorable(chars[left]) {
		left--
	}
	if left < 0 || !isCased(chars[left]) {
		return false
	}
	for _, ch := range chars[at+1:] {
		if !caseIgnorable(ch) {
			return !isCased(ch)
		}
	}
	return true
}

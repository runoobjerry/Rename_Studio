package rules

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type caseMode string

const (
	caseCapitalizeWords caseMode = "capitalize_words"
	caseLower           caseMode = "lower"
	caseUpper           caseMode = "upper"
	caseInvert          caseMode = "invert"
	caseCapitalizeFirst caseMode = "capitalize_first"
	caseSentence        caseMode = "sentence"
	caseNone            caseMode = "none"
)

type extensionCaseMode string

const (
	extCaseNone  extensionCaseMode = "none"
	extCaseUpper extensionCaseMode = "upper"
	extCaseLower extensionCaseMode = "lower"
)

var (
	caseModes = []caseMode{
		caseCapitalizeWords,
		caseLower,
		caseUpper,
		caseInvert,
		caseCapitalizeFirst,
		caseSentence,
		caseNone,
	}
	extensionCaseModes = []extensionCaseMode{extCaseNone, extCaseUpper, extCaseLower}
)

type caseConfig struct {
	mode            caseMode
	fragments       string
	preserveCase    bool
	ignoreExtension bool
	extensionCase   extensionCaseMode
}

func compileCase(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, forbidExtra)
	cfg := caseConfig{
		mode:            readEnum(r, "mode", caseCapitalizeWords, caseModes),
		fragments:       r.text("fragments", "", 0),
		preserveCase:    r.flag("preserve_case", false),
		ignoreExtension: r.flag("ignore_extension", true),
		extensionCase:   readEnum(r, "extension_case", extCaseNone, extensionCaseModes),
	}
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return caseRule(cfg), nil
}

func caseRule(cfg caseConfig) action {
	type fragment struct {
		matcher literalMatcher
		text    string
	}
	var fragments []fragment
	for text := range strings.SplitSeq(cfg.fragments, ",") {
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
			stem = f.matcher.replace(stem, f.text, occurrenceAll)
		}
		name = stem + extension
		if cfg.extensionCase != extCaseNone && !item.directory {
			stem, extension = splitName(name, true, false)
			extMode := caseLower
			if cfg.extensionCase == extCaseUpper {
				extMode = caseUpper
			}
			name = stem + convertCase(extension, extMode, false)
		}
		return name, nil
	}
}

func convertCase(text string, mode caseMode, preserve bool) string {
	switch mode {
	case caseNone:
		return text
	case caseLower, caseUpper, caseInvert:
		return mapCase(text, mode)
	}
	if !preserve {
		text = mapCase(text, caseLower)
	}
	var result strings.Builder
	result.Grow(len(text))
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
		case caseCapitalizeWords:
			if !letter && !unicode.In(ch, unicode.N, unicode.M) && ch != '\'' && ch != '’' {
				initial = true
			}
		case caseSentence:
			if strings.ContainsRune(".!?。！？", ch) {
				initial = true
			}
		}
	}
	return result.String()
}

func mapCase(text string, mode caseMode) string {
	var result strings.Builder
	result.Grow(len(text))
	if mode != caseUpper && strings.ContainsRune(text, 'Σ') {
		chars := []rune(text)
		for index, ch := range chars {
			writeMappedRune(&result, ch, mode, chars, index)
		}
		return result.String()
	}
	for _, ch := range text {
		writeMappedRune(&result, ch, mode, nil, 0)
	}
	return result.String()
}

func writeMappedRune(out *strings.Builder, ch rune, mode caseMode, chars []rune, index int) {
	switch {
	case mode == caseUpper || mode == caseInvert && isLower(ch):
		writeUpper(out, ch)
	case mode == caseLower || mode == caseInvert && isUpper(ch):
		switch {
		case ch == 'İ':
			out.WriteString("i\u0307")
		case ch == 'Σ' && isFinalSigma(chars, index):
			out.WriteRune('ς')
		default:
			out.WriteRune(unicode.ToLower(ch))
		}
	default:
		out.WriteRune(ch)
	}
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

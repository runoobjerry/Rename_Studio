package rules

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type matchOccurrence string

const (
	occurrenceAll   matchOccurrence = "all"
	occurrenceFirst matchOccurrence = "first"
	occurrenceLast  matchOccurrence = "last"
)

var matchOccurrences = []matchOccurrence{occurrenceAll, occurrenceFirst, occurrenceLast}

type textMatchConfig struct {
	search          string
	occurrence      matchOccurrence
	caseSensitive   bool
	wholeWord       bool
	ignoreExtension bool
}

func decodeTextMatch(r *objectReader) textMatchConfig {
	return textMatchConfig{
		search:          r.requiredString("search", 255),
		occurrence:      readEnum(r, "occurrence", occurrenceAll, matchOccurrences),
		caseSensitive:   r.flag("case_sensitive", true),
		wholeWord:       r.flag("whole_word", false),
		ignoreExtension: r.flag("ignore_extension", true),
	}
}

func compileReplace(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, ignoreExtra)
	cfg := decodeTextMatch(r)
	replacement := r.text("replacement", "", 255)
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return newTextAction(cfg, replacement), nil
}

func compileRemove(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, ignoreExtra)
	cfg := decodeTextMatch(r)
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return newTextAction(cfg, ""), nil
}

func newTextAction(cfg textMatchConfig, replacement string) action {
	var wordChar func(rune) bool
	if cfg.wholeWord {
		wordChar = func(ch rune) bool { return ch == '_' || alphaNumeric(ch) }
	}
	m := newLiteralMatcher([]string{cfg.search}, !cfg.caseSensitive, wordChar)
	return func(name string, item itemContext) (string, error) {
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		return m.replace(stem, replacement, cfg.occurrence) + extension, nil
	}
}

type literalMatcher struct {
	patterns   [][]rune
	rawPattern string
	ignoreCase bool
	wordChar   func(rune) bool
}

func newLiteralMatcher(patterns []string, ignoreCase bool, wordChar func(rune) bool) literalMatcher {
	if len(patterns) == 1 && !ignoreCase && wordChar == nil {
		return literalMatcher{rawPattern: patterns[0]}
	}
	m := literalMatcher{ignoreCase: ignoreCase, wordChar: wordChar}
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		chars := []rune(pattern)
		if ignoreCase {
			for i, ch := range chars {
				chars[i] = matchCase(ch)
			}
		}
		m.patterns = append(m.patterns, chars)
	}
	return m
}

func (m literalMatcher) replace(text, replacement string, occurrence matchOccurrence) string {
	if m.rawPattern != "" {
		switch occurrence {
		case occurrenceFirst:
			if before, after, ok := strings.Cut(text, m.rawPattern); ok {
				return before + replacement + after
			}
			return text
		case occurrenceLast:
			return replaceLast(text, m.rawPattern, replacement)
		default: // occurrenceAll
			return strings.ReplaceAll(text, m.rawPattern, replacement)
		}
	}
	if len(m.patterns) == 0 {
		return text
	}
	original := []rune(text)
	compared := original
	if m.ignoreCase {
		compared = make([]rune, len(original))
		for i, ch := range original {
			compared[i] = matchCase(ch)
		}
	}
	var result strings.Builder
	previousEnd, lastStart, lastEnd := 0, -1, 0
	for start := 0; start < len(original); {
		end := m.matchEnd(original, compared, start)
		if end == start {
			start++
			continue
		}
		switch occurrence {
		case occurrenceFirst:
			return string(original[:start]) + replacement + string(original[end:])
		case occurrenceLast:
			lastStart, lastEnd = start, end
		default: // occurrenceAll
			if previousEnd == 0 {
				result.Grow(len(text))
			}
			writeRunes(&result, original[previousEnd:start])
			result.WriteString(replacement)
			previousEnd = end
		}
		start = end
	}
	if lastStart >= 0 {
		return string(original[:lastStart]) + replacement + string(original[lastEnd:])
	}
	if previousEnd == 0 {
		return text
	}
	writeRunes(&result, original[previousEnd:])
	return result.String()
}

func replaceLast(text, pattern, replacement string) string {
	lastStart := -1
	offset := 0
	for {
		idx := strings.Index(text[offset:], pattern)
		if idx < 0 {
			break
		}
		lastStart = offset + idx
		offset = lastStart + len(pattern)
	}
	if lastStart < 0 {
		return text
	}
	return text[:lastStart] + replacement + text[lastStart+len(pattern):]
}

func writeRunes(out *strings.Builder, runes []rune) {
	for _, r := range runes {
		out.WriteRune(r)
	}
}

func (m literalMatcher) matchEnd(original, compared []rune, start int) int {
	if m.wordChar != nil && start > 0 && m.wordChar(original[start-1]) {
		return start
	}
	for _, pattern := range m.patterns {
		end := start + len(pattern)
		if end > len(compared) || !slices.Equal(compared[start:end], pattern) {
			continue
		}
		if m.wordChar == nil || end == len(original) || !m.wordChar(original[end]) {
			return end
		}
	}
	return start
}

func matchCase(ch rune) rune {
	// Python's literal IGNORECASE is one code point at a time. The table adds
	// equivalences between distinct lowercase code points with a common uppercase.
	lower := unicode.ToLower(ch)
	if canonical, ok := extraMatchCase[lower]; ok {
		return canonical
	}
	return lower
}

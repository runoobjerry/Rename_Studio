package rules

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

var matchOccurrences = []string{"all", "first", "last"}

type replaceConfig struct {
	search          string
	occurrence      string
	caseSensitive   bool
	wholeWord       bool
	ignoreExtension bool
	replacement     string
}

type removeConfig struct {
	search          string
	occurrence      string
	caseSensitive   bool
	wholeWord       bool
	ignoreExtension bool
}

func compileReplace(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := replaceConfig{
		search:          r.requiredString("search", 255),
		occurrence:      r.enum("occurrence", "all", matchOccurrences),
		caseSensitive:   r.flag("case_sensitive", true),
		wholeWord:       r.flag("whole_word", false),
		ignoreExtension: r.flag("ignore_extension", true),
		replacement:     r.text("replacement", "", 255),
	}
	if len(r.issues) != 0 {
		return nil, r.issues
	}
	return newTextAction(cfg.search, cfg.replacement, cfg.occurrence, cfg.caseSensitive, cfg.wholeWord, cfg.ignoreExtension), nil
}

func compileRemove(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := removeConfig{
		search:          r.requiredString("search", 255),
		occurrence:      r.enum("occurrence", "all", matchOccurrences),
		caseSensitive:   r.flag("case_sensitive", true),
		wholeWord:       r.flag("whole_word", false),
		ignoreExtension: r.flag("ignore_extension", true),
	}
	if len(r.issues) != 0 {
		return nil, r.issues
	}
	return newTextAction(cfg.search, "", cfg.occurrence, cfg.caseSensitive, cfg.wholeWord, cfg.ignoreExtension), nil
}

func newTextAction(search, replacement, occurrence string, caseSensitive, wholeWord, ignoreExtension bool) action {
	var wordChar func(rune) bool
	if wholeWord {
		wordChar = func(ch rune) bool { return ch == '_' || alphaNumeric(ch) }
	}
	m := newLiteralMatcher([]string{search}, !caseSensitive, wordChar)
	return func(name string, item itemContext) (string, error) {
		stem, extension := splitName(name, ignoreExtension, item.directory)
		return m.replace(stem, replacement, occurrence) + extension, nil
	}
}

type literalMatcher struct {
	patterns   [][]rune
	ignoreCase bool
	wordChar   func(rune) bool
}

func newLiteralMatcher(patterns []string, ignoreCase bool, wordChar func(rune) bool) literalMatcher {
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

func (m literalMatcher) replace(text, replacement, occurrence string) string {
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
		if occurrence == "first" {
			return string(original[:start]) + replacement + string(original[end:])
		}
		if occurrence == "last" {
			lastStart, lastEnd = start, end
		} else {
			result.WriteString(string(original[previousEnd:start]))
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
	result.WriteString(string(original[previousEnd:]))
	return result.String()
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

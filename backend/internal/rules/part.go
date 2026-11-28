package rules

import (
	"strings"
	"unicode/utf8"
)

func splitName(name string, ignoreExtension, directory bool) (stem, extension string) {
	if ignoreExtension && !directory {
		if dot := strings.LastIndexByte(name, '.'); dot > 0 {
			return name[:dot], name[dot:]
		}
	}
	return name, ""
}

// gap returns the byte offset of a clamped Unicode code point gap.
func gap(name string, index int, fromRight bool) int {
	if fromRight {
		index = max(utf8.RuneCountInString(name)-index, 0)
	}
	for offset := range name {
		if index == 0 {
			return offset
		}
		index--
	}
	return len(name)
}

type placement struct {
	position  string
	index     int
	fromRight bool
}

func (p placement) apply(stem, text string) string {
	switch p.position {
	case "replace":
		return text
	case "prefix":
		return text + stem
	case "suffix":
		return stem + text
	}
	at := gap(stem, p.index, p.fromRight)
	return stem[:at] + text + stem[at:]
}

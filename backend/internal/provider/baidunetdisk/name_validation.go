package baidunetdisk

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const (
	maxNameRunes          = 255
	maxPathRunes          = 1000
	invalidBaiduChars     = `<>:"/\|?*`
	controlCharacterLimit = 0x1F
)

// ValidateName validates standalone Baidu Netdisk filename rules.
func ValidateName(name string) *storage.NameValidationIssue {
	if isBlankName(name) {
		return &storage.NameValidationIssue{
			Reason:  "NAME_EMPTY",
			Message: "Filename cannot be empty",
			Params:  map[string]any{},
		}
	}
	if name == "." || name == ".." {
		return &storage.NameValidationIssue{
			Reason:  "NAME_DOT_SEGMENT",
			Message: "Filename cannot be '.' or '..'",
			Params:  map[string]any{},
		}
	}
	for _, r := range name {
		if r == 0 {
			return &storage.NameValidationIssue{
				Reason:  "NAME_NULL_CHARACTER",
				Message: "Filename cannot contain a NUL character",
				Params:  map[string]any{},
			}
		}
		if r <= controlCharacterLimit || strings.ContainsRune(invalidBaiduChars, r) {
			return &storage.NameValidationIssue{
				Reason:  "NAME_INVALID_CHARACTERS",
				Message: "Filename contains invalid characters",
				Params: map[string]any{
					"characters":         strings.Split(invalidBaiduChars, ""),
					"control_characters": fmt.Sprintf("U+0000\u2013U+%04X", controlCharacterLimit),
				},
			}
		}
	}
	if strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return &storage.NameValidationIssue{
			Reason:  "NAME_INVALID_ENDING",
			Message: "Filename cannot end with a space or period",
			Params:  map[string]any{},
		}
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return &storage.NameValidationIssue{
			Reason:  "NAME_TOO_LONG",
			Message: fmt.Sprintf("Filename is longer than %d characters", maxNameRunes),
			Params:  map[string]any{"max_length": maxNameRunes},
		}
	}
	return nil
}

// ValidateTargetName validates standalone and contextual Baidu Netdisk rename rules.
func ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	if issue := ValidateName(name); issue != nil {
		return issue
	}
	return validateNameInContext(item, name)
}

func validateNameInContext(item storage.FileItem, name string) *storage.NameValidationIssue {
	if item.Path == "" {
		return &storage.NameValidationIssue{
			Reason:  "ROOT_RENAME_UNSUPPORTED",
			Message: "Baidu Netdisk root cannot be renamed",
			Params:  map[string]any{},
		}
	}
	fullPath := "/" + joinRelativePath(item.ParentPath, name)
	if utf8.RuneCountInString(fullPath) > maxPathRunes {
		return &storage.NameValidationIssue{
			Reason:  "BAIDU_NETDISK_PATH_TOO_LONG",
			Message: fmt.Sprintf("Baidu Netdisk path is longer than %d characters", maxPathRunes),
			Params:  map[string]any{"max_length": maxPathRunes},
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

// Package onedrive implements the Microsoft OneDrive (personal account) storage provider.
package onedrive

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	reservedRootName = "forms"
	maxPathRunes     = 400
)

var (
	invalidNamePrefixes   = []string{" ", "~$"}
	invalidFolderPrefixes = []string{"\u309b", "\u1027"} // "゛", "ဧ"
)

// ValidateName validates standalone OneDrive filename rules (portable Windows rules plus OneDrive restrictions).
func ValidateName(name string) *storage.NameValidationIssue {
	if issue := storage.ValidatePortableName(name); issue != nil {
		return issue
	}
	for _, prefix := range invalidNamePrefixes {
		if strings.HasPrefix(name, prefix) {
			return &storage.NameValidationIssue{
				Reason:  "ONEDRIVE_NAME_INVALID_PREFIX",
				Message: "OneDrive filename cannot start with a space or '~$'",
				Params:  map[string]any{"prefixes": []string{" ", "~$"}},
			}
		}
	}
	lowered := storage.CaseFold(name)
	if lowered == ".lock" || lowered == "desktop.ini" || strings.Contains(lowered, "_vti_") {
		return &storage.NameValidationIssue{
			Reason:  "NAME_RESERVED_ONEDRIVE",
			Message: "Filename is reserved by OneDrive",
			Params:  map[string]any{},
		}
	}
	return nil
}

// ValidateNameInContext validates OneDrive filename restrictions that depend on the item's parent or type.
func ValidateNameInContext(item storage.FileItem, name string) *storage.NameValidationIssue {
	if item.ParentPath == "" && storage.CaseFold(name) == reservedRootName {
		return &storage.NameValidationIssue{
			Reason:  "NAME_RESERVED_IN_ROOT",
			Message: "'forms' is reserved at the OneDrive root",
			Params:  map[string]any{"name": reservedRootName},
		}
	}
	if item.IsDirectory {
		for _, prefix := range invalidFolderPrefixes {
			if strings.HasPrefix(name, prefix) {
				return &storage.NameValidationIssue{
					Reason:  "ONEDRIVE_FOLDER_INVALID_PREFIX",
					Message: "OneDrive folder name starts with a restricted character",
					Params:  map[string]any{"prefixes": []string{"\u309b", "\u1027"}},
				}
			}
		}
	}
	decodedPath := strings.Trim(item.ParentPath+"/"+name, "/")
	if utf8.RuneCountInString(decodedPath) > maxPathRunes {
		return &storage.NameValidationIssue{
			Reason:  "ONEDRIVE_PATH_TOO_LONG",
			Message: fmt.Sprintf("OneDrive path is longer than %d characters", maxPathRunes),
			Params:  map[string]any{"max_length": maxPathRunes},
		}
	}
	return nil
}

// ValidateTargetName validates both standalone and contextual OneDrive naming rules.
func ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	if issue := ValidateName(name); issue != nil {
		return issue
	}
	return ValidateNameInContext(item, name)
}

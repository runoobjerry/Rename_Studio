package googledrive

import (
	"strings"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	// FolderMIME identifies regular Google Drive folders.
	FolderMIME = "application/vnd.google-apps.folder"
	// ShortcutMIME identifies Google Drive shortcuts, which are not renamed by this app.
	ShortcutMIME = "application/vnd.google-apps.shortcut"
)

// ValidateName enforces Rename Studio's application policy for Google Drive titles.
func ValidateName(name string) *storage.NameValidationIssue {
	if strings.TrimSpace(name) == "" {
		return &storage.NameValidationIssue{
			Reason:  "NAME_EMPTY",
			Message: "Google Drive name cannot be empty",
		}
	}
	if strings.ContainsRune(name, '\x00') {
		return &storage.NameValidationIssue{
			Reason:  "NAME_NULL_CHARACTER",
			Message: "Google Drive name cannot contain a null character",
		}
	}
	return nil
}

// ValidateTargetName enforces My Drive root, shortcut, and title rules for a rename target.
func ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	if item.Location != nil && item.Location.Kind == storage.LocationRoot {
		return &storage.NameValidationIssue{
			Reason:  "ROOT_RENAME_UNSUPPORTED",
			Message: "The My Drive root cannot be renamed",
		}
	}
	if item.MimeType != nil && *item.MimeType == ShortcutMIME {
		return &storage.NameValidationIssue{
			Reason:  "GOOGLE_DRIVE_SHORTCUT_RENAME_UNSUPPORTED",
			Message: "Google Drive shortcuts cannot be renamed by this application",
		}
	}
	return ValidateName(name)
}

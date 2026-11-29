package storage_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func TestValidatePortableName(t *testing.T) {
	valid := []string{
		"episode 01.mp4",
		"你好.txt",
		"file.with.dots.tar.gz",
		".hidden",
		"CON10.txt",
		"LPT10",
		strings.Repeat("测", 255),
	}
	for _, name := range valid {
		if issue := storage.ValidatePortableName(name); issue != nil {
			t.Fatalf("expected %q to be valid, got %+v", name, issue)
		}
	}

	cases := []struct {
		name   string
		reason string
	}{
		{"", "NAME_EMPTY"},
		{"   ", "NAME_EMPTY"},
		{"\t\r\n", "NAME_EMPTY"},
		{".", "NAME_DOT_SEGMENT"},
		{"..", "NAME_DOT_SEGMENT"},
		{"bad?.txt", "NAME_INVALID_CHARACTERS"},
		{"a<b.txt", "NAME_INVALID_CHARACTERS"},
		{"a>b.txt", "NAME_INVALID_CHARACTERS"},
		{"a:b.txt", "NAME_INVALID_CHARACTERS"},
		{`a"b.txt`, "NAME_INVALID_CHARACTERS"},
		{"a/b.txt", "NAME_INVALID_CHARACTERS"},
		{`a\b.txt`, "NAME_INVALID_CHARACTERS"},
		{"a|b.txt", "NAME_INVALID_CHARACTERS"},
		{"a*b.txt", "NAME_INVALID_CHARACTERS"},
		{"a\x00b.txt", "NAME_INVALID_CHARACTERS"},
		{"a\x1fb.txt", "NAME_INVALID_CHARACTERS"},
		{"trailing ", "NAME_INVALID_ENDING"},
		{"trailing.", "NAME_INVALID_ENDING"},
		{"trailing. ", "NAME_INVALID_ENDING"},
		{"CON", "NAME_RESERVED_WINDOWS"},
		{"con.txt", "NAME_RESERVED_WINDOWS"},
		{"PRN.log", "NAME_RESERVED_WINDOWS"},
		{"AUX", "NAME_RESERVED_WINDOWS"},
		{"NUL.tar.gz", "NAME_RESERVED_WINDOWS"},
		{"COM0", "NAME_RESERVED_WINDOWS"},
		{"com9.txt", "NAME_RESERVED_WINDOWS"},
		{"LPT0", "NAME_RESERVED_WINDOWS"},
		{"lpt9.bin", "NAME_RESERVED_WINDOWS"},
		{strings.Repeat("x", 256), "NAME_TOO_LONG"},
		{strings.Repeat("测", 256), "NAME_TOO_LONG"},
	}
	for _, tc := range cases {
		issue := storage.ValidatePortableName(tc.name)
		if issue == nil || issue.Reason != tc.reason {
			t.Fatalf("name %q: expected reason %s, got %+v", tc.name, tc.reason, issue)
		}
		details := issue.Details()
		if details["reason"] != tc.reason {
			t.Fatalf("name %q: unexpected details %#v", tc.name, details)
		}
		params, ok := details["params"].(map[string]any)
		if !ok {
			t.Fatalf("name %q: params missing or wrong type: %#v", tc.name, details)
		}
		if tc.reason == "NAME_INVALID_CHARACTERS" {
			if params["control_characters"] != "U+0000\u2013U+001F" {
				t.Fatalf("unexpected control_characters param: %#v", params)
			}
			chars, ok := params["characters"].([]string)
			if !ok || len(chars) != 9 {
				t.Fatalf("unexpected characters param: %#v", params)
			}
		}
		if tc.reason == "NAME_TOO_LONG" && params["max_length"] != 255 {
			t.Fatalf("unexpected max_length param: %#v", params)
		}
	}
}

func TestCaseFold(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"plain_ascii_123.txt", "plain_ascii_123.txt"},
		{"Album_iPad.TxT", "album_ipad.txt"},
		{"Straße.txt", "strasse.txt"},
		{"GROẞ.txt", "gross.txt"},
		{"ΟΔΥΣΣΕΥΣ", "οδυσσευσ"},
		{"Ὀδυσσεύς", "ὀδυσσεύσ"},
		{"İSTANBUL", "i\u0307stanbul"},
		{"ﬁle.txt", "file.txt"},
		{"µm.txt", "μm.txt"},
		{"你好.TXT", "你好.txt"},
	}
	for _, tc := range cases {
		if got := storage.CaseFold(tc.in); got != tc.want {
			t.Fatalf("CaseFold(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDirectoryListingAndFileItemJSONContract(t *testing.T) {
	sz := int64(2048)
	mt := time.Date(2026, 10, 31, 2, 0, 0, 0, time.UTC)
	loc := storage.PathLocation("IMG_1.jpg")
	rootLoc := storage.RootLocation()
	canRename := true

	item := storage.FileItem{
		ID:             "IMG_1.jpg",
		Name:           "IMG_1.jpg",
		Path:           "IMG_1.jpg",
		ParentPath:     "",
		IsDirectory:    false,
		Size:           &sz,
		ModifiedAt:     &mt,
		Location:       &loc,
		ParentLocation: &rootLoc,
		CanRename:      &canRename,
	}
	listing := storage.DirectoryListing{
		RootID:   "internal-secret-root-id",
		Provider: "local",
		Path:     "",
		Items:    []storage.FileItem{item},
		Location: &rootLoc,
	}

	raw, err := json.Marshal(listing)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "internal-secret-root-id") || strings.Contains(text, `"root_id"`) {
		t.Fatalf("RootID leaked into JSON: %s", text)
	}
	if !strings.Contains(text, `"parent_path":null`) || !strings.Contains(text, `"breadcrumbs":null`) ||
		!strings.Contains(text, `"can_list_children":null`) || !strings.Contains(text, `"mime_type":null`) {
		t.Fatalf("unexpected DirectoryListing JSON shape: %s", text)
	}

	rf := item.ToRenameFile()
	rfRaw, err := json.Marshal(rf)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rfRaw), `"can_list_children"`) {
		t.Fatalf("RenameFile must not contain can_list_children: %s", rfRaw)
	}
}

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func TestRenamePreviewDeleteInsertAndCaseOnlyEndToEnd(t *testing.T) {
	s, _, _, localRoot := newTestServerWithPicker(t, io.Discard, false, nil)

	// Delete current name -> invalid empty name -> followed by insert -> valid.
	rawFile := filepath.Join(localRoot, "raw.name.txt")
	if err := os.WriteFile(rawFile, []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := send(s, "POST", "/api/storages/default-local/rename/preview",
		`{"file_ids":["raw.name.txt"],"rules":[{"type":"delete","config":{"delete_current_name":true,"ignore_extension":false}}]}`, nil)
	if res.Code != 200 {
		t.Fatalf("delete preview: %d %s", res.Code, res.Body)
	}
	var preview rename.PreviewResponse
	if err := json.Unmarshal(res.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Valid || len(preview.Items) != 1 || preview.Items[0].NewName != "" ||
		preview.Items[0].Details["reason"] != "NAME_EMPTY" {
		t.Fatalf("unexpected empty-name preview: %+v", preview)
	}

	res = send(s, "POST", "/storages/default-local/rename/preview",
		`{"file_ids":["raw.name.txt"],"rules":[{"type":"delete","config":{"delete_current_name":true,"ignore_extension":false}},{"type":"insert","config":{"text":"renamed.txt"}}]}`, nil)
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &preview) != nil ||
		!preview.Valid || preview.Items[0].NewName != "renamed.txt" {
		t.Fatalf("delete+insert preview: %d %s", res.Code, res.Body)
	}
	// Preview must stay read-only.
	if _, err := os.Stat(rawFile); err != nil {
		t.Fatalf("preview modified disk: %v", err)
	}

	// Case-only rename through preview and execute.
	caseFile := filepath.Join(localRoot, "album_ipad.TxT")
	if err := os.WriteFile(caseFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = send(s, "POST", "/api/storages/default-local/rename/preview", `{
		"file_ids":["album_ipad.TxT"],
		"rules":[
			{"type":"case","config":{"mode":"upper","fragments":"iPad","extension_case":"lower"}},
			{"type":"replace","config":{"search":"ALBUM","replacement":"Album"}}
		]
	}`, nil)
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &preview) != nil ||
		!preview.Valid || preview.Items[0].NewName != "Album_iPad.txt" {
		t.Fatalf("case-only preview: %d %s", res.Code, res.Body)
	}
	execRes := send(s, "POST", "/api/rename/execute", `{"preview_id":"`+preview.PreviewID+`"}`, nil)
	if execRes.Code != 200 {
		t.Fatalf("case-only execute: %d %s", execRes.Code, execRes.Body)
	}
	var executed rename.ExecuteResponse
	if err := json.Unmarshal(execRes.Body.Bytes(), &executed); err != nil {
		t.Fatal(err)
	}
	if executed.Status != rename.ExecutionCompleted || executed.Counts.Renamed != 1 {
		t.Fatalf("unexpected case-only execute response: %+v", executed)
	}
	data, err := os.ReadFile(filepath.Join(localRoot, "Album_iPad.txt"))
	if err != nil || string(data) != "content" {
		t.Fatalf("case-only renamed file invalid: %q %v", string(data), err)
	}
}

func TestRenameSerializeUserInputOrderAndReplacement(t *testing.T) {
	s, _, _, localRoot := newTestServerWithPicker(t, io.Discard, false, nil)
	for _, name := range []string{"raw-A2.txt", "raw-B2.txt"} {
		if err := os.WriteFile(filepath.Join(localRoot, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rulesJSON := `[
		{"type":"insert","config":{"text":"img_"}},
		{"type":"remove","config":{"search":"raw-"}},
		{"type":"serialize"},
		{"type":"serialize","enabled":false,"config":{"repeat":0}},
		{"type":"padding","config":{"mode":"number","length":2}},
		{"type":"replace","config":{"search":"img_","replacement":"-"}},
		{"type":"serialize","config":{"numbering_system":"alphabetic","start":26,"position":"suffix"}}
	]`

	res1 := send(s, "POST", "/api/storages/default-local/rename/preview",
		`{"file_ids":["raw-B2.txt","raw-A2.txt"],"rules":`+rulesJSON+`}`, nil)
	var first rename.PreviewResponse
	if res1.Code != 200 || json.Unmarshal(res1.Body.Bytes(), &first) != nil || !first.Valid {
		t.Fatalf("first serialize preview: %d %s", res1.Code, res1.Body)
	}
	if first.Items[0].FileID != "raw-B2.txt" || first.Items[0].NewName != "01-B02z.txt" ||
		first.Items[1].FileID != "raw-A2.txt" || first.Items[1].NewName != "02-A02ba.txt" {
		t.Fatalf("unexpected serialize items: %+v", first.Items)
	}

	// Replace with re-ordered file_ids via previous_preview_id.
	res2 := send(s, "POST", "/api/storages/default-local/rename/preview",
		`{"file_ids":["raw-A2.txt","raw-B2.txt"],"rules":`+rulesJSON+`,"previous_preview_id":"`+first.PreviewID+`"}`, nil)
	var second rename.PreviewResponse
	if res2.Code != 200 || json.Unmarshal(res2.Body.Bytes(), &second) != nil || !second.Valid {
		t.Fatalf("resorted serialize preview: %d %s", res2.Code, res2.Body)
	}
	if second.Items[0].NewName != "01-A02z.txt" || second.Items[1].NewName != "02-B02ba.txt" {
		t.Fatalf("unexpected resorted items: %+v", second.Items)
	}
	// Superseded preview must be released.
	if prog := send(s, "GET", "/api/rename/progress/"+first.PreviewID, "", nil); prog.Code != 404 {
		t.Fatalf("superseded preview should return 404, got %d %s", prog.Code, prog.Body)
	}

	execRes := send(s, "POST", "/rename/execute", `{"preview_id":"`+second.PreviewID+`"}`, nil)
	if execRes.Code != 200 || !strings.Contains(execRes.Body.String(), `"status":"completed"`) {
		t.Fatalf("execute serialize: %d %s", execRes.Code, execRes.Body)
	}
	aData, err := os.ReadFile(filepath.Join(localRoot, "01-A02z.txt"))
	bData, err2 := os.ReadFile(filepath.Join(localRoot, "02-B02ba.txt"))
	if err != nil || err2 != nil || string(aData) != "raw-A2.txt" || string(bData) != "raw-B2.txt" {
		t.Fatalf("unexpected disk contents: %q %v / %q %v", string(aData), err, string(bData), err2)
	}

	// User input rule preserves request order through preview & execute.
	subDir := filepath.Join(localRoot, "ui")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"d.txt", "b.txt", "a.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(subDir, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	uiRes := send(s, "POST", "/api/storages/default-local/rename/preview", `{
		"location":{"kind":"path","value":"ui"},
		"file_ids":["ui/d.txt","ui/b.txt","ui/a.txt","ui/c.txt"],
		"rules":[
			{"type":"insert","config":{"text":"before-"}},
			{"type":"user_input","config":{"text":"first\n\nthird"}},
			{"type":"insert","config":{"text":"after-"}}
		]
	}`, nil)
	var uiPreview rename.PreviewResponse
	if uiRes.Code != 200 || json.Unmarshal(uiRes.Body.Bytes(), &uiPreview) != nil || !uiPreview.Valid {
		t.Fatalf("user_input preview: %d %s", uiRes.Code, uiRes.Body)
	}
	wantNames := []string{"after-first.txt", "after-before-b.txt", "after-third.txt", "after-before-c.txt"}
	gotNames := make([]string, len(uiPreview.Items))
	for i, item := range uiPreview.Items {
		gotNames[i] = item.NewName
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("user_input names: got %v, want %v", gotNames, wantNames)
	}
	uiExec := send(s, "POST", "/api/rename/execute", `{"preview_id":"`+uiPreview.PreviewID+`"}`, nil)
	if uiExec.Code != 200 || !strings.Contains(uiExec.Body.String(), `"status":"completed"`) {
		t.Fatalf("user_input execute: %d %s", uiExec.Code, uiExec.Body)
	}
}

func TestRenamePreviewReleaseProgressFactoryResetAndErrors(t *testing.T) {
	s, _, _, localRoot := newTestServerWithPicker(t, io.Discard, false, nil)
	if err := os.WriteFile(filepath.Join(localRoot, "demo.txt"), []byte("demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "other.txt"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Duplicate targets block execution with 422 VALIDATION_ERROR + execution_started: false.
	dupPrev := send(s, "POST", "/api/storages/default-local/rename/preview",
		`{"file_ids":["demo.txt","other.txt"],"rules":[{"type":"serialize","config":{"position":"replace","repeat":2}}]}`, nil)
	var dupResp rename.PreviewResponse
	if dupPrev.Code != 200 || json.Unmarshal(dupPrev.Body.Bytes(), &dupResp) != nil || dupResp.Valid {
		t.Fatalf("expected invalid duplicate preview: %d %s", dupPrev.Code, dupPrev.Body)
	}
	dupExec := send(s, "POST", "/api/rename/execute", `{"preview_id":"`+dupResp.PreviewID+`"}`, nil)
	if dupExec.Code != 422 || !strings.Contains(dupExec.Body.String(), string(fault.Validation)) ||
		!strings.Contains(dupExec.Body.String(), `"execution_started":false`) {
		t.Fatalf("expected 422 VALIDATION_ERROR with execution_started=false: %d %s", dupExec.Code, dupExec.Body)
	}

	// Rule configuration errors (invalid serialize config, out-of-range, oversized number).
	for _, body := range []string{
		`{"file_ids":["demo.txt","other.txt"],"rules":[{"type":"serialize","config":{"numbering_system":"alphabetic","pad_length":2}}]}`,
		`{"file_ids":["demo.txt","other.txt"],"rules":[{"type":"serialize","config":{"numbering_system":"roman","start":3999}}]}`,
		`{"file_ids":["demo.txt"],"rules":[{"type":"serialize","config":{"start":1e400}}]}`,
	} {
		r := send(s, "POST", "/api/storages/default-local/rename/preview", body, nil)
		if r.Code != 422 || !strings.Contains(r.Body.String(), string(fault.RuleConfiguration)) {
			t.Fatalf("expected 422 RULE_CONFIGURATION_ERROR for %s, got %d %s", body, r.Code, r.Body)
		}
	}

	// Unknown preview_id on execute & progress -> 404 PREVIEW_NOT_FOUND.
	if r := send(s, "POST", "/rename/execute", `{"preview_id":"not-created"}`, nil); r.Code != 404 || !strings.Contains(r.Body.String(), string(fault.PreviewNotFound)) {
		t.Fatalf("unknown execute preview: %d %s", r.Code, r.Body)
	}
	if r := send(s, "GET", "/rename/progress/not-created", "", nil); r.Code != 404 || !strings.Contains(r.Body.String(), string(fault.PreviewNotFound)) {
		t.Fatalf("unknown progress preview: %d %s", r.Code, r.Body)
	}

	// Preview replacement, failed replacement preservation, cross-storage delete protection, idempotent DELETE.
	p1Res := send(s, "POST", "/api/storages/default-local/rename/preview", `{"file_ids":["demo.txt"]}`, nil)
	p2Res := send(s, "POST", "/api/storages/default-local/rename/preview", `{"file_ids":["demo.txt"]}`, nil)
	var p1, p2 rename.PreviewResponse
	_ = json.Unmarshal(p1Res.Body.Bytes(), &p1)
	_ = json.Unmarshal(p2Res.Body.Bytes(), &p2)

	// Failed replacement preserves p1.
	failedReplace := send(s, "POST", "/api/storages/default-local/rename/preview",
		`{"file_ids":["missing.txt"],"previous_preview_id":"`+p1.PreviewID+`"}`, nil)
	if failedReplace.Code != 422 {
		t.Fatalf("expected 422 on missing file: %d %s", failedReplace.Code, failedReplace.Body)
	}
	if prog := send(s, "GET", "/api/rename/progress/"+p1.PreviewID, "", nil); prog.Code != 200 || !strings.Contains(prog.Body.String(), `"phase":"waiting"`) {
		t.Fatalf("p1 should survive failed replacement: %d %s", prog.Code, prog.Body)
	}

	// Cross-storage DELETE returns 204 and does NOT release p1.
	if del := send(s, "DELETE", "/storages/other/rename/previews/"+p1.PreviewID, "", nil); del.Code != 204 || del.Body.Len() != 0 {
		t.Fatalf("cross-storage delete: %d %q", del.Code, del.Body.String())
	}
	if prog := send(s, "GET", "/rename/progress/"+p1.PreviewID, "", nil); prog.Code != 200 {
		t.Fatalf("cross-storage delete removed p1: %d %s", prog.Code, prog.Body)
	}

	// Matching DELETE is idempotent and returns 204.
	for range 2 {
		if del := send(s, "DELETE", "/api/storages/default-local/rename/previews/"+p1.PreviewID, "", nil); del.Code != 204 || del.Body.Len() != 0 {
			t.Fatalf("matching delete: %d %q", del.Code, del.Body.String())
		}
	}
	if prog := send(s, "GET", "/api/rename/progress/"+p1.PreviewID, "", nil); prog.Code != 404 {
		t.Fatalf("p1 should be gone after delete: %d %s", prog.Code, prog.Body)
	}

	// Executing p2 moves progress to finished; DELETE afterward keeps progress readable.
	if exec := send(s, "POST", "/api/rename/execute", `{"preview_id":"`+p2.PreviewID+`"}`, nil); exec.Code != 200 {
		t.Fatalf("execute p2: %d %s", exec.Code, exec.Body)
	}
	if del := send(s, "DELETE", "/api/storages/default-local/rename/previews/"+p2.PreviewID, "", nil); del.Code != 204 {
		t.Fatalf("delete executed p2: %d", del.Code)
	}
	if prog := send(s, "GET", "/api/rename/progress/"+p2.PreviewID, "", nil); prog.Code != 200 || !strings.Contains(prog.Body.String(), `"phase":"finished"`) {
		t.Fatalf("progress should remain finished after preview delete: %d %s", prog.Code, prog.Body)
	}

	// Factory reset clears active previews.
	p3Res := send(s, "POST", "/api/storages/default-local/rename/preview", `{"file_ids":["demo.txt"]}`, nil)
	var p3 rename.PreviewResponse
	_ = json.Unmarshal(p3Res.Body.Bytes(), &p3)
	if reset := send(s, "POST", "/api/app-settings/factory-reset", "", nil); reset.Code != 200 {
		t.Fatalf("factory reset: %d %s", reset.Code, reset.Body)
	}
	if prog := send(s, "GET", "/api/rename/progress/"+p3.PreviewID, "", nil); prog.Code != 404 {
		t.Fatalf("factory reset must clear active preview: %d %s", prog.Code, prog.Body)
	}
}

func TestRenamePreviewRequestValidationEdgeCases(t *testing.T) {
	s := newServer(t, io.Discard, false)

	// 21 rules exceed max_length=20.
	twentyOne := strings.Repeat(`{"type":"padding","config":{}},`, 20) + `{"type":"padding","config":{}}`
	badBodies := []string{
		`{}`,
		`{"file_ids":[],"rules":[]}`,
		`{"file_ids":["one.txt"],"rules":null}`,
		`{"file_ids":["one.txt"],"rules":[` + twentyOne + `]}`,
		`{"file_ids":["one.txt","two.txt"],"target_name":"new.txt"}`,
		`{"file_ids":["one.txt"],"target_name":"new.txt","rules":[{"type":"insert","config":{"text":"X"}}]}`,
		`{"file_ids":["one.txt"],"target_name":"new.txt","rules":[{"type":"insert","enabled":false}]}`,
		`{"file_ids":["one.txt"],"previous_preview_id":""}`,
		`{"file_ids":["one.txt"],"location":null}`,
	}
	for _, body := range badBodies {
		res := send(s, "POST", "/api/storages/default-local/rename/preview", body, nil)
		if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.RequestValidation)) {
			t.Fatalf("body %s: expected 422 REQUEST_VALIDATION_ERROR, got %d %s", body, res.Code, res.Body)
		}
	}
}

func TestSingleRenameHTTPContract(t *testing.T) {
	s, _, _, localRoot := newTestServerWithPicker(t, io.Discard, false, nil)
	if err := os.WriteFile(filepath.Join(localRoot, "archive.tar.gz"), []byte("file-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(localRoot, "folder.v1")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "child.txt"), []byte("child-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "occupied.txt"), []byte("occupied"), 0o644); err != nil {
		t.Fatal(err)
	}

	// File rename with uppercase UUID normalized to lowercase canonical UUID.
	opUpper := "72EC54B8-8818-42EC-9CA1-7AE217976C53"
	opLower := strings.ToLower(opUpper)
	res := send(s, "POST", "/api/storages/default-local/rename/single/execute", `{
		"operation_id":"`+opUpper+`",
		"revision":1,
		"file_id":"archive.tar.gz",
		"original_name":"archive.tar.gz",
		"target_name":"资料.tar.gz"
	}`, nil)
	if res.Code != 200 {
		t.Fatalf("single file rename: %d %s", res.Code, res.Body)
	}
	var out rename.SingleExecuteResponse
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.OperationID != opLower || out.Status != rename.ExecutionCompleted ||
		out.Counts != (rename.ResultCounts{Renamed: 1}) ||
		len(out.Items) != 1 || out.Items[0].Status != rename.StatusRenamed ||
		out.Items[0].FileID != "archive.tar.gz" ||
		out.Items[0].CurrentFile == nil || out.Items[0].CurrentFile.ID != "资料.tar.gz" {
		t.Fatalf("unexpected single file rename response: %+v", out)
	}
	// Single rename operation_id is not a preview_id.
	if exec := send(s, "POST", "/rename/execute", `{"preview_id":"`+opLower+`"}`, nil); exec.Code != 404 {
		t.Fatalf("operation_id must not exist as preview: %d", exec.Code)
	}

	// Folder rename on root route.
	res = send(s, "POST", "/storages/default-local/rename/single/execute", `{
		"operation_id":"`+opLower+`",
		"revision":1,
		"file_id":"folder.v1",
		"original_name":"folder.v1",
		"target_name":"资料.v2"
	}`, nil)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"status":"completed"`) {
		t.Fatalf("single folder rename: %d %s", res.Code, res.Body)
	}
	if data, err := os.ReadFile(filepath.Join(localRoot, "资料.v2", "child.txt")); err != nil || string(data) != "child-data" {
		t.Fatalf("child missing after folder rename: %q %v", string(data), err)
	}

	// Same-name rename succeeds with status=renamed.
	res = send(s, "POST", "/api/storages/default-local/rename/single/execute", `{
		"operation_id":"`+opLower+`",
		"revision":1,
		"file_id":"occupied.txt",
		"original_name":"occupied.txt",
		"target_name":"occupied.txt"
	}`, nil)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"status":"renamed"`) {
		t.Fatalf("same-name single rename: %d %s", res.Code, res.Body)
	}

	// Invalid names, conflict, and missing source return HTTP 200 incomplete with item error_code.
	cases := []struct {
		fileID, target string
		wantCode       fault.Code
	}{
		{"occupied.txt", "", fault.Validation},
		{"occupied.txt", "bad/name.txt", fault.Validation},
		{"occupied.txt", strings.Repeat("x", 256), fault.Validation},
		{"occupied.txt", "资料.tar.gz", fault.RenameConflict},
		{"missing.txt", "new.txt", fault.NotFound},
	}
	for _, tc := range cases {
		r := send(s, "POST", "/api/storages/default-local/rename/single/execute", `{
			"operation_id":"`+opLower+`",
			"revision":1,
			"file_id":"`+tc.fileID+`",
			"original_name":"`+tc.fileID+`",
			"target_name":"`+tc.target+`"
		}`, nil)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"status":"incomplete"`) ||
			!strings.Contains(r.Body.String(), `"`+string(tc.wantCode)+`"`) {
			t.Fatalf("single case %+v: got %d %s", tc, r.Code, r.Body)
		}
	}

	// Request validation errors (extra field, bad UUID, revision < 1, string revision, missing fields) -> 422 REQUEST_VALIDATION_ERROR.
	for _, body := range []string{
		`{"operation_id":"not-a-uuid","revision":1,"file_id":"occupied.txt","original_name":"occupied.txt","target_name":"a.txt"}`,
		`{"operation_id":"` + opLower + `","revision":0,"file_id":"occupied.txt","original_name":"occupied.txt","target_name":"a.txt"}`,
		`{"operation_id":"` + opLower + `","revision":"1","file_id":"occupied.txt","original_name":"occupied.txt","target_name":"a.txt"}`,
		`{"operation_id":"` + opLower + `","revision":1,"file_id":"","original_name":"occupied.txt","target_name":"a.txt"}`,
		`{"operation_id":"` + opLower + `","revision":1,"file_id":"occupied.txt","original_name":"occupied.txt","target_name":"a.txt","rules":[]}`,
		`{"operation_id":"` + opLower + `","revision":1,"file_id":"occupied.txt","original_name":"occupied.txt","target_name":"a.txt","location":null}`,
	} {
		r := send(s, "POST", "/api/storages/default-local/rename/single/execute", body, nil)
		if r.Code != 422 || !strings.Contains(r.Body.String(), string(fault.RequestValidation)) {
			t.Fatalf("bad single body %s: expected 422 REQUEST_VALIDATION_ERROR, got %d %s", body, r.Code, r.Body)
		}
	}

	for _, tc := range []struct{ revision, issueType string }{
		{"1.0", "int_type"},
		{"1e0", "int_type"},
		{"9223372036854775808", "int_type"},
		{"-9223372036854775809", "greater_than_equal"},
	} {
		body := `{"operation_id":"` + opLower + `","revision":` + tc.revision + `,"file_id":"occupied.txt","original_name":"occupied.txt","target_name":"a.txt"}`
		res := send(s, "POST", "/api/storages/default-local/rename/single/execute", body, nil)
		var envelope struct {
			Error struct {
				Code    fault.Code
				Details struct{ Errors []validationIssue }
			}
		}
		if res.Code != 422 || json.Unmarshal(res.Body.Bytes(), &envelope) != nil ||
			envelope.Error.Code != fault.RequestValidation || len(envelope.Error.Details.Errors) != 1 {
			t.Fatalf("revision %s: unexpected response %d %s", tc.revision, res.Code, res.Body)
		}
		issue := envelope.Error.Details.Errors[0]
		if issue.Type != tc.issueType || !slices.Equal(issue.Loc, []any{"body", "revision"}) {
			t.Fatalf("revision %s: expected %s at body.revision, got %+v", tc.revision, tc.issueType, issue)
		}
	}
}

type unknownHTTPDriver struct{}

func (unknownHTTPDriver) ProviderType() string { return "mock" }
func (unknownHTTPDriver) ExecutionLimits() storage.ExecutionLimits {
	return storage.ExecutionLimits{BatchSize: 20, Concurrency: 1}
}
func (unknownHTTPDriver) ReadDirectory(context.Context, storage.Location, storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
	loc := storage.RootLocation()
	itemLoc := storage.PathLocation("old.txt")
	canRename := true
	return storage.DirectoryListing{
		Provider: "mock",
		Location: &loc,
		Items: []storage.FileItem{{
			ID:             "old.txt",
			Name:           "old.txt",
			Path:           "old.txt",
			Location:       &itemLoc,
			ParentLocation: &loc,
			CanRename:      &canRename,
		}},
	}, nil
}
func (d unknownHTTPDriver) ListDirectory(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	return d.ReadDirectory(ctx, loc, storage.DirectoryReadOptions{})
}
func (unknownHTTPDriver) GetMetadata(context.Context, string) (storage.FileItem, error) {
	return storage.FileItem{}, &fault.Error{Code: fault.PermissionDenied, Message: "Confirmation unavailable"}
}
func (unknownHTTPDriver) GetMetadataMany(context.Context, []string) ([]storage.FileItem, error) {
	return nil, &fault.Error{Code: fault.PermissionDenied, Message: "Confirmation unavailable"}
}
func (unknownHTTPDriver) GetSingleMetadata(context.Context, string) (storage.RenameFile, error) {
	return storage.RenameFile{}, &fault.Error{Code: fault.PermissionDenied, Message: "Confirmation unavailable"}
}
func (unknownHTTPDriver) Rename(context.Context, string, string) (storage.FileItem, error) {
	return storage.FileItem{}, &fault.Error{
		Code:    fault.RenameOutcomeUnknown,
		Message: "Local rename completed but confirmation metadata could not be read",
	}
}
func (d unknownHTTPDriver) RenameSingle(ctx context.Context, id, newName string) (storage.RenameFile, error) {
	_, err := d.Rename(ctx, id, newName)
	return storage.RenameFile{}, err
}
func (d unknownHTTPDriver) RenameMany(ctx context.Context, reqs []storage.RenameRequest) map[string]storage.RenameOutcome {
	out := make(map[string]storage.RenameOutcome, len(reqs))
	for _, r := range reqs {
		_, err := d.Rename(ctx, r.FileID, r.NewName)
		out[r.FileID] = storage.RenameOutcome{Err: err}
	}
	return out
}
func (unknownHTTPDriver) ValidateName(string) *storage.NameValidationIssue                     { return nil }
func (unknownHTTPDriver) ValidateTargetName(storage.FileItem, string) *storage.NameValidationIssue { return nil }
func (unknownHTTPDriver) NormalizeName(name string) string                                     { return name }
func (unknownHTTPDriver) Close() error                                                         { return nil }

func newMockRenameServer(t *testing.T, drv storage.Driver, log io.Writer) (*Server, *storage.Manager, *rename.ExecuteService, *rename.SingleRenameService) {
	t.Helper()
	reg, err := storage.NewRegistry([]storage.ProviderDefinition{{
		Info: storage.ProviderInfo{
			ProviderType: "mock",
			ConfigSchema: []byte(`{"type":"object"}`),
			Locations:    []string{storage.LocationRoot, storage.LocationPath},
			CanRename:    true,
		},
		ValidateConfig: func(cfg map[string]any) (map[string]any, error) { return storage.CloneConfig(cfg), nil },
		DriverFactory:  func(storage.Record, storage.AuthService) (storage.Driver, error) { return drv, nil },
	}})
	if err != nil {
		t.Fatal(err)
	}
	ruleReg, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	logger := logging.New(log, false)
	dirCache := directory.NewCache(config.CacheSettings{}, directory.CacheOptions{Logger: logger})
	previews := rename.NewPreviewStore(rename.StoreOptions{})
	rec := storage.Record{
		StorageID:    "mock-1",
		ProviderType: "mock",
		Name:         "Mock",
		Config:       map[string]any{},
		Revision:     1,
		Credentials:  map[string]string{},
	}
	state := storage.State{
		SchemaVersion:   storage.StateSchemaVersion,
		Preferences:     storage.DefaultPreferences(),
		Connections:     map[string]storage.Record{"mock-1": rec},
		ConnectionOrder: []string{"mock-1"},
	}
	mgr := storage.NewManager(reg, statefile.New(filepath.Join(tmp, "settings.json"), logger), state, rec, storage.ManagerOptions{
		CacheInvalidator: dirCache,
		OnReset:          previews.Clear,
		Logger:           logger,
	})
	dirs := directory.NewService(mgr, dirCache, directory.ServiceOptions{Logger: logger})
	prevSvc := rename.NewPreviewService(mgr, dirs, rename.RegistryEngine{Registry: ruleReg}, previews, rename.ServiceOptions{Logger: logger})
	execSvc := rename.NewExecuteService(mgr, dirs, previews, prevSvc, rename.ExecuteOptions{Logger: logger})
	singleSvc := rename.NewSingleRenameService(mgr, dirs, rename.SingleOptions{Logger: logger})
	picker := folderpicker.NewService(mgr, tmp, nil)
	s := New(origin, mgr, dirs, ruleReg, picker, RenameServices{
		Store:   previews,
		Preview: prevSvc,
		Execute: execSvc,
		Single:  singleSvc,
	}, logger)
	return s, mgr, execSvc, singleSvc
}

func TestExecutionAPIPreservesUnknownStatus(t *testing.T) {
	s, _, _, _ := newMockRenameServer(t, unknownHTTPDriver{}, io.Discard)

	// Batch unknown outcome.
	prevRes := send(s, "POST", "/api/storages/mock-1/rename/preview", `{"file_ids":["old.txt"],"target_name":"new.txt"}`, nil)
	var prev rename.PreviewResponse
	if prevRes.Code != 200 || json.Unmarshal(prevRes.Body.Bytes(), &prev) != nil {
		t.Fatalf("preview: %d %s", prevRes.Code, prevRes.Body)
	}
	batchRes := send(s, "POST", "/api/rename/execute", `{"preview_id":"`+prev.PreviewID+`"}`, nil)
	if batchRes.Code != 200 ||
		!strings.Contains(batchRes.Body.String(), `"status":"incomplete"`) ||
		!strings.Contains(batchRes.Body.String(), `"unknown":1`) ||
		!strings.Contains(batchRes.Body.String(), `"error_code":"RENAME_OUTCOME_UNKNOWN"`) ||
		!strings.Contains(batchRes.Body.String(), `"actual_name":null`) {
		t.Fatalf("batch unknown response: %d %s", batchRes.Code, batchRes.Body)
	}

	// Single unknown outcome.
	singleRes := send(s, "POST", "/api/storages/mock-1/rename/single/execute", `{
		"operation_id":"72ec54b8-8818-42ec-9ca1-7ae217976c53",
		"revision":1,
		"file_id":"old.txt",
		"original_name":"old.txt",
		"target_name":"new.txt"
	}`, nil)
	if singleRes.Code != 200 ||
		!strings.Contains(singleRes.Body.String(), `"status":"incomplete"`) ||
		!strings.Contains(singleRes.Body.String(), `"unknown":1`) ||
		!strings.Contains(singleRes.Body.String(), `"error_code":"RENAME_OUTCOME_UNKNOWN"`) ||
		!strings.Contains(singleRes.Body.String(), `"actual_name":null`) {
		t.Fatalf("single unknown response: %d %s", singleRes.Code, singleRes.Body)
	}
}

type disconnectMockDriver struct {
	mu      sync.Mutex
	items   map[string]storage.FileItem
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newDisconnectMockDriver() *disconnectMockDriver {
	loc := storage.RootLocation()
	itemLoc := storage.PathLocation("old.txt")
	canRename := true
	return &disconnectMockDriver{
		items: map[string]storage.FileItem{
			"old.txt": {
				ID:             "old.txt",
				Name:           "old.txt",
				Path:           "old.txt",
				Location:       &itemLoc,
				ParentLocation: &loc,
				CanRename:      &canRename,
			},
		},
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (d *disconnectMockDriver) resetGate() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.started = make(chan struct{})
	d.release = make(chan struct{})
	d.once = sync.Once{}
}

func (d *disconnectMockDriver) ProviderType() string { return "mock" }
func (d *disconnectMockDriver) ExecutionLimits() storage.ExecutionLimits {
	return storage.ExecutionLimits{BatchSize: 1, Concurrency: 1}
}
func (d *disconnectMockDriver) ReadDirectory(context.Context, storage.Location, storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	loc := storage.RootLocation()
	items := make([]storage.FileItem, 0, len(d.items))
	for _, item := range d.items {
		items = append(items, storage.CloneFileItem(item))
	}
	return storage.DirectoryListing{Provider: "mock", Location: &loc, Items: items}, nil
}
func (d *disconnectMockDriver) ListDirectory(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	return d.ReadDirectory(ctx, loc, storage.DirectoryReadOptions{})
}
func (d *disconnectMockDriver) GetMetadata(_ context.Context, id string) (storage.FileItem, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.items[id]
	if !ok {
		return storage.FileItem{}, &fault.Error{Code: fault.NotFound, Message: "Not found"}
	}
	return storage.CloneFileItem(item), nil
}
func (d *disconnectMockDriver) GetMetadataMany(ctx context.Context, ids []string) ([]storage.FileItem, error) {
	out := make([]storage.FileItem, 0, len(ids))
	for _, id := range ids {
		item, err := d.GetMetadata(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}
func (d *disconnectMockDriver) GetSingleMetadata(ctx context.Context, id string) (storage.RenameFile, error) {
	item, err := d.GetMetadata(ctx, id)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}
func (d *disconnectMockDriver) Rename(_ context.Context, id, newName string) (storage.FileItem, error) {
	d.mu.Lock()
	started := d.started
	release := d.release
	d.once.Do(func() { close(started) })
	d.mu.Unlock()

	<-release

	d.mu.Lock()
	defer d.mu.Unlock()
	item := d.items[id]
	item.Name = newName
	item.Path = newName
	loc := storage.PathLocation(newName)
	item.Location = &loc
	d.items[id] = item
	return storage.CloneFileItem(item), nil
}
func (d *disconnectMockDriver) RenameSingle(ctx context.Context, id, newName string) (storage.RenameFile, error) {
	item, err := d.Rename(ctx, id, newName)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}
func (d *disconnectMockDriver) RenameMany(ctx context.Context, reqs []storage.RenameRequest) map[string]storage.RenameOutcome {
	out := make(map[string]storage.RenameOutcome, len(reqs))
	for _, r := range reqs {
		item, err := d.Rename(ctx, r.FileID, r.NewName)
		if err != nil {
			out[r.FileID] = storage.RenameOutcome{Err: err}
			continue
		}
		out[r.FileID] = storage.RenameOutcome{File: &item}
	}
	return out
}
func (d *disconnectMockDriver) ValidateName(string) *storage.NameValidationIssue                     { return nil }
func (d *disconnectMockDriver) ValidateTargetName(storage.FileItem, string) *storage.NameValidationIssue { return nil }
func (d *disconnectMockDriver) NormalizeName(name string) string                                     { return name }
func (d *disconnectMockDriver) Close() error                                                         { return nil }

func TestExecuteContinuesAfterHTTPClientDisconnect(t *testing.T) {
	var logBuf bytes.Buffer
	drv := newDisconnectMockDriver()
	s, mgr, execSvc, singleSvc := newMockRenameServer(t, drv, &logBuf)

	// 1. Batch execute continues after HTTP request cancellation.
	prevRes := send(s, "POST", "/api/storages/mock-1/rename/preview", `{"file_ids":["old.txt"],"target_name":"batch.txt"}`, nil)
	var prev rename.PreviewResponse
	if prevRes.Code != 200 || json.Unmarshal(prevRes.Body.Bytes(), &prev) != nil {
		t.Fatalf("preview: %d %s", prevRes.Code, prevRes.Body)
	}

	batchCtx, cancelBatch := context.WithCancel(context.Background())
	batchDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest("POST", "/api/rename/execute", strings.NewReader(`{"preview_id":"`+prev.PreviewID+`"}`))
		req = req.WithContext(batchCtx)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		batchDone <- w.Code
	}()

	select {
	case <-drv.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for batch write start")
	}
	cancelBatch()

	select {
	case code := <-batchDone:
		if code != 499 {
			t.Fatalf("expected status 499 on client disconnect, got %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP handler did not exit promptly after client disconnect")
	}
	if !mgr.IsBusy("mock-1") {
		t.Fatal("storage must remain busy while background batch finishes")
	}

	close(drv.release)
	if err := execSvc.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mgr.IsBusy("mock-1") {
		t.Fatal("storage should be free after background batch finishes")
	}
	if prog := send(s, "GET", "/api/rename/progress/"+prev.PreviewID, "", nil); prog.Code != 200 ||
		!strings.Contains(prog.Body.String(), `"phase":"finished"`) ||
		!strings.Contains(prog.Body.String(), `"processed":1`) {
		t.Fatalf("expected finished progress after background batch, got %d %s", prog.Code, prog.Body)
	}
	if item, err := drv.GetMetadata(context.Background(), "old.txt"); err != nil || item.Name != "batch.txt" {
		t.Fatalf("expected item renamed to batch.txt, got %+v %v", item, err)
	}

	// 2. Single execute continues after HTTP request cancellation.
	drv.resetGate()
	singleCtx, cancelSingle := context.WithCancel(context.Background())
	singleDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest("POST", "/api/storages/mock-1/rename/single/execute", strings.NewReader(`{
			"operation_id":"72ec54b8-8818-42ec-9ca1-7ae217976c53",
			"revision":1,
			"file_id":"old.txt",
			"original_name":"batch.txt",
			"target_name":"single.txt"
		}`))
		req = req.WithContext(singleCtx)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		singleDone <- w.Code
	}()

	select {
	case <-drv.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for single write start")
	}
	cancelSingle()

	select {
	case code := <-singleDone:
		if code != 499 {
			t.Fatalf("expected status 499 on single client disconnect, got %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("single HTTP handler did not exit promptly after client disconnect")
	}

	close(drv.release)
	if err := singleSvc.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mgr.IsBusy("mock-1") {
		t.Fatal("storage should be free after background single rename finishes")
	}
	if item, err := drv.GetMetadata(context.Background(), "old.txt"); err != nil || item.Name != "single.txt" {
		t.Fatalf("expected item renamed to single.txt, got %+v %v", item, err)
	}
	if strings.Contains(logBuf.String(), "ERROR [API]") {
		t.Fatalf("client disconnect must not log ERROR [API], got logs:\n%s", logBuf.String())
	}
}

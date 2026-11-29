package onedrive_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/onedrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type fixedAuth struct {
	token string
}

func (a fixedAuth) Status() storage.AuthorizationStatus {
	id := "acc-1"
	return storage.AuthorizationStatus{Configured: true, Connected: true, AccountID: &id}
}
func (a fixedAuth) Disconnect() error { return nil }
func (a fixedAuth) StartAuthorization(string) (storage.AuthorizationStart, error) {
	return storage.AuthorizationStart{}, nil
}
func (a fixedAuth) FinishAuthorization(context.Context, string, string) error { return nil }
func (a fixedAuth) AccessToken(context.Context, bool) (string, error) {
	if a.token == "" {
		return "fixture-token", nil
	}
	return a.token, nil
}

type cooldownClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []cooldownWaiter
	waited  chan time.Time
}

type cooldownWaiter struct {
	deadline time.Time
	ch       chan struct{}
}

func newCooldownClock(start time.Time) *cooldownClock {
	return &cooldownClock{
		now:    start.UTC(),
		waited: make(chan time.Time, 64),
	}
}

func (c *cooldownClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *cooldownClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	c.mu.Lock()
	deadline := c.now.Add(d)
	ch := make(chan struct{})
	c.waiters = append(c.waiters, cooldownWaiter{deadline: deadline, ch: ch})
	c.mu.Unlock()

	c.waited <- deadline
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *cooldownClock) Advance(target time.Time) {
	c.mu.Lock()
	c.now = target.UTC()
	var keep []cooldownWaiter
	for _, w := range c.waiters {
		if !w.deadline.After(c.now) {
			close(w.ch)
		} else {
			keep = append(keep, w)
		}
	}
	c.waiters = keep
	c.mu.Unlock()
}

func (c *cooldownClock) NextWait(t *testing.T) time.Time {
	t.Helper()
	select {
	case d := <-c.waited:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cooldown sleep")
		return time.Time{}
	}
}

func jsonResponse(status int, payload any, headers map[string]string) *http.Response {
	h := http.Header{"Content-Type": []string{"application/json"}}
	for k, v := range headers {
		h.Set(k, v)
	}
	var raw []byte
	if payload != nil {
		raw, _ = json.Marshal(payload)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

func driveItem(id, name string, isFolder bool) map[string]any {
	item := map[string]any{
		"id":                   id,
		"name":                 name,
		"size":                 12,
		"lastModifiedDateTime": "2026-09-28T08:00:00Z",
		"parentReference":      map[string]any{"path": "/drive/root:/Photos"},
	}
	if isFolder {
		item["folder"] = map[string]any{"childCount": 1}
	}
	return item
}

func folderItem(id, name, parentID string) map[string]any {
	return map[string]any{
		"id":              id,
		"name":            name,
		"folder":          map[string]any{},
		"parentReference": map[string]any{"id": parentID, "path": "/drive/root:"},
	}
}

func TestOneDriveNameValidation(t *testing.T) {
	if issue := onedrive.ValidateName("desktop.ini"); issue == nil || issue.Reason != "NAME_RESERVED_ONEDRIVE" {
		t.Fatalf("expected NAME_RESERVED_ONEDRIVE for desktop.ini, got %+v", issue)
	}
	if issue := onedrive.ValidateName(".LOCK"); issue == nil || issue.Reason != "NAME_RESERVED_ONEDRIVE" {
		t.Fatalf("expected NAME_RESERVED_ONEDRIVE for .LOCK, got %+v", issue)
	}
	if issue := onedrive.ValidateName("foo_VTI_bar"); issue == nil || issue.Reason != "NAME_RESERVED_ONEDRIVE" {
		t.Fatalf("expected NAME_RESERVED_ONEDRIVE for _vti_, got %+v", issue)
	}
	if issue := onedrive.ValidateName("~$draft.docx"); issue == nil || issue.Reason != "ONEDRIVE_NAME_INVALID_PREFIX" {
		t.Fatalf("expected ONEDRIVE_NAME_INVALID_PREFIX for ~$ prefix, got %+v", issue)
	}
	if issue := onedrive.ValidateName(" leading.txt"); issue == nil || issue.Reason != "ONEDRIVE_NAME_INVALID_PREFIX" {
		t.Fatalf("expected ONEDRIVE_NAME_INVALID_PREFIX for space prefix, got %+v", issue)
	}
	if issue := onedrive.ValidateName("valid file.txt"); issue != nil {
		t.Fatalf("valid name rejected: %+v", issue)
	}

	rootFile := storage.FileItem{ID: "1", Name: "a", ParentPath: "", IsDirectory: false}
	if issue := onedrive.ValidateTargetName(rootFile, "Forms"); issue == nil || issue.Reason != "NAME_RESERVED_IN_ROOT" {
		t.Fatalf("expected NAME_RESERVED_IN_ROOT at root, got %+v", issue)
	}
	nestedFile := storage.FileItem{ID: "2", Name: "a", ParentPath: "Sub", IsDirectory: false}
	if issue := onedrive.ValidateTargetName(nestedFile, "Forms"); issue != nil {
		t.Fatalf("nested 'Forms' should be allowed, got %+v", issue)
	}

	dirItem := storage.FileItem{ID: "3", Name: "dir", ParentPath: "Sub", IsDirectory: true}
	if issue := onedrive.ValidateTargetName(dirItem, "\u309bfolder"); issue == nil || issue.Reason != "ONEDRIVE_FOLDER_INVALID_PREFIX" {
		t.Fatalf("expected ONEDRIVE_FOLDER_INVALID_PREFIX, got %+v", issue)
	}
	if issue := onedrive.ValidateTargetName(nestedFile, "\u309bfile.txt"); issue != nil {
		t.Fatalf("file with folder-restricted prefix should be allowed, got %+v", issue)
	}

	deepFile := storage.FileItem{ID: "4", Name: "a", ParentPath: strings.Repeat("a", 390), IsDirectory: false}
	if issue := onedrive.ValidateTargetName(deepFile, strings.Repeat("b", 11)); issue == nil || issue.Reason != "ONEDRIVE_PATH_TOO_LONG" {
		t.Fatalf("expected ONEDRIVE_PATH_TOO_LONG, got %+v", issue)
	}
	if issue := onedrive.ValidateTargetName(deepFile, strings.Repeat("b", 9)); issue != nil {
		t.Fatalf("400-rune path should be allowed, got %+v", issue)
	}
}

func TestBatchRenameClassifiesGraphCodesWithoutExposingMessage(t *testing.T) {
	const upstreamMessage = "Upstream diagnostic with a private file path"
	cases := []struct {
		status       int
		innerCode    string
		expectedCode fault.Code
		wantReason   string
	}{
		{400, "nameAlreadyExists", fault.RenameConflict, ""},
		{400, "resourceModified", fault.RenameConflict, "SOURCE_CHANGED"},
		{409, "resourceModified", fault.RenameConflict, "SOURCE_CHANGED"},
		{409, "nameAlreadyExists", fault.RenameConflict, ""},
		{409, "unrecognizedCode", fault.RenameConflict, ""},
		{400, "unrecognizedCode", fault.Validation, ""},
		{412, "unrecognizedCode", fault.RenameConflict, "SOURCE_CHANGED"},
		{404, "itemNotFound", fault.NotFound, ""},
	}

	for _, tc := range cases {
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResponse(http.StatusOK, map[string]any{
					"responses": []any{
						map[string]any{
							"id":     "0",
							"status": tc.status,
							"body": map[string]any{
								"error": map[string]any{
									"code":    "generalException",
									"message": upstreamMessage,
									"innerError": map[string]any{
										"code":    tc.innerCode,
										"message": upstreamMessage,
									},
								},
							},
						},
					},
				}, nil), nil
			}),
		}
		drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
		out := drv.RenameMany(context.Background(), []storage.RenameRequest{{FileID: "a", NewName: "new.txt"}})["a"]
		var fe *fault.Error
		if !errors.As(out.Err, &fe) || fe.Code != tc.expectedCode {
			t.Fatalf("status=%d inner=%s: got %+v", tc.status, tc.innerCode, out)
		}
		gotReason, _ := fe.Details["reason"].(string)
		if gotReason != tc.wantReason {
			t.Fatalf("status=%d inner=%s: reason=%q want %q", tc.status, tc.innerCode, gotReason, tc.wantReason)
		}
		if !reflect.DeepEqual(fe.Details["provider_codes"], []string{"generalException", tc.innerCode}) ||
			fe.Details["provider_status"] != tc.status || fe.Details["graph_status"] != tc.status {
			t.Fatalf("unexpected details: %+v", fe.Details)
		}
		if strings.Contains(fe.Message, upstreamMessage) || strings.Contains(fmt.Sprint(fe.Details), upstreamMessage) {
			t.Fatalf("upstream message leaked: %+v", fe)
		}
	}
}

func TestUncertainPartPreservesSuccessAndRefusalWithoutResubmission(t *testing.T) {
	for _, uncertainStatus := range []int{408, 503} {
		var calls atomic.Int32
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				return jsonResponse(http.StatusOK, map[string]any{
					"responses": []any{
						map[string]any{"id": "0", "status": 200, "body": driveItem("a", "AA", false)},
						map[string]any{"id": "1", "status": uncertainStatus},
						map[string]any{"id": "2", "status": 429, "headers": map[string]any{"Retry-After": "0"}},
					},
				}, nil), nil
			}),
		}
		drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
		res := drv.RenameMany(context.Background(), []storage.RenameRequest{
			{FileID: "a", NewName: "AA"},
			{FileID: "b", NewName: "BB"},
			{FileID: "c", NewName: "CC"},
		})
		if calls.Load() != 1 {
			t.Fatalf("status=%d: expected 1 call without resubmission, got %d", uncertainStatus, calls.Load())
		}
		if res["a"].File == nil || res["a"].File.Name != "AA" {
			t.Fatalf("status=%d: expected item a renamed, got %+v", uncertainStatus, res["a"])
		}
		var feB, feC *fault.Error
		if !errors.As(res["b"].Err, &feB) || feB.Code != fault.RenameOutcomeUnknown {
			t.Fatalf("status=%d: expected item b unknown, got %+v", uncertainStatus, res["b"])
		}
		if !errors.As(res["c"].Err, &feC) || feC.Code != fault.RateLimit {
			t.Fatalf("status=%d: expected item c rate limited, got %+v", uncertainStatus, res["c"])
		}
	}
}

func TestVerifiedDifferentBatchNameFailsWithoutReplay(t *testing.T) {
	var calls atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return jsonResponse(http.StatusOK, map[string]any{
				"responses": []any{
					map[string]any{"id": "0", "status": 200, "body": driveItem("a", "external.txt", false)},
				},
			}, nil), nil
		}),
	}
	drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
	out := drv.RenameMany(context.Background(), []storage.RenameRequest{{FileID: "a", NewName: "new.txt"}})["a"]
	var fe *fault.Error
	if !errors.As(out.Err, &fe) || fe.Code != fault.Provider || fe.Details["actual_name"] != "external.txt" || calls.Load() != 1 {
		t.Fatalf("unexpected outcome: %+v calls=%d", out, calls.Load())
	}
}

func TestSinglePatchIncompleteMetadataIsUnknown(t *testing.T) {
	var calls atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return jsonResponse(http.StatusOK, map[string]any{}, nil), nil
		}),
	}
	drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
	_, err := drv.RenameSingle(context.Background(), "opaque-id", "new.txt")
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.RenameOutcomeUnknown || calls.Load() != 1 {
		t.Fatalf("expected RENAME_OUTCOME_UNKNOWN after 1 call, got err=%v calls=%d", err, calls.Load())
	}
}

func TestSinglePatchRetryAfterCooldownAndErrorMapping(t *testing.T) {
	t0 := time.Unix(1793318400, 0).UTC()
	dateHeader := t0.Add(60 * time.Second).Format(http.TimeFormat)

	delayCases := []struct {
		name       string
		retryAfter string
		hasHeader  bool
		delay      time.Duration
	}{
		{"seconds-60", "60", true, 60 * time.Second},
		{"http-date", dateHeader, true, 60 * time.Second},
		{"missing", "", false, time.Second},
		{"invalid", "invalid", true, time.Second},
		{"nan", "nan", true, time.Second},
		{"zero", "0", true, 0},
	}

	for _, finalStatus := range []int{403, 429} {
		for _, dc := range delayCases {
			t.Run(fmt.Sprintf("%d-%s", finalStatus, dc.name), func(t *testing.T) {
				clk := newCooldownClock(t0)
				var mu sync.Mutex
				var methods []string

				httpClient := &http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						mu.Lock()
						methods = append(methods, r.Method)
						n := len(methods)
						mu.Unlock()

						if n == 1 {
							headers := map[string]string{}
							if dc.hasHeader {
								headers["Retry-After"] = dc.retryAfter
							}
							return jsonResponse(http.StatusTooManyRequests, map[string]any{}, headers), nil
						}
						if finalStatus == 429 && n <= 4 {
							ra := "0"
							if n == 4 {
								ra = "60"
							}
							return jsonResponse(http.StatusTooManyRequests, map[string]any{}, map[string]string{"Retry-After": ra}), nil
						}
						if r.Method == http.MethodGet {
							return jsonResponse(http.StatusOK, driveItem("after", "after", false), nil), nil
						}
						return jsonResponse(http.StatusForbidden, map[string]any{
							"error": map[string]any{"code": "accessDenied", "message": "Access denied"},
						}, nil), nil
					}),
				}
				drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient, Clock: clk})

				renameDone := make(chan error, 1)
				go func() {
					_, err := drv.Rename(context.Background(), "opaque-id", "new.txt")
					renameDone <- err
				}()

				if dc.delay > 0 {
					if got := clk.NextWait(t); !got.Equal(t0.Add(dc.delay)) {
						t.Fatalf("expected wait until %v, got %v", t0.Add(dc.delay), got)
					}
					clk.Advance(t0.Add(dc.delay))
				}

				err := <-renameDone
				var fe *fault.Error
				wantCode := fault.PermissionDenied
				if finalStatus == 429 {
					wantCode = fault.RateLimit
				}
				if !errors.As(err, &fe) || fe.Code != wantCode {
					t.Fatalf("expected %s, got %v", wantCode, err)
				}
				if fe.Details["provider_status"] != finalStatus || fe.Details["graph_status"] != finalStatus {
					t.Fatalf("unexpected details: %+v", fe.Details)
				}

				if finalStatus == 429 {
					metaDone := make(chan storage.FileItem, 1)
					metaErr := make(chan error, 1)
					go func() {
						item, err := drv.GetMetadata(context.Background(), "after")
						if err != nil {
							metaErr <- err
							return
						}
						metaDone <- item
					}()
					if got := clk.NextWait(t); !got.Equal(t0.Add(dc.delay + 60*time.Second)) {
						t.Fatalf("subsequent read did not wait for extended cooldown: got %v", got)
					}
					clk.Advance(t0.Add(dc.delay + 60*time.Second))
					select {
					case item := <-metaDone:
						if item.ID != "after" {
							t.Fatalf("unexpected item: %+v", item)
						}
					case err := <-metaErr:
						t.Fatalf("metadata read failed: %v", err)
					}
				}

				wantMethods := []string{"PATCH", "PATCH"}
				if finalStatus == 429 {
					wantMethods = []string{"PATCH", "PATCH", "PATCH", "PATCH", "GET"}
				}
				mu.Lock()
				gotMethods := append([]string(nil), methods...)
				mu.Unlock()
				if !reflect.DeepEqual(gotMethods, wantMethods) {
					t.Fatalf("methods=%v want %v", gotMethods, wantMethods)
				}
			})
		}
	}
}

func TestBatchThrottleOuterAndPartExtendsSharedCooldown(t *testing.T) {
	t0 := time.Unix(1793318400, 0).UTC()

	for _, throttle := range []string{"outer", "part"} {
		t.Run("write-"+throttle, func(t *testing.T) {
			clk := newCooldownClock(t0)
			started := make(chan string, 4)
			gates := map[string]chan struct{}{
				"extend": make(chan struct{}),
				"short":  make(chan struct{}),
			}
			var mu sync.Mutex
			var batches [][]string
			attempts := map[string]int{}

			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.Method == http.MethodGet {
						parts := strings.Split(r.URL.Path, "/")
						key := parts[len(parts)-1]
						mu.Lock()
						attempts[key]++
						attempt := attempts[key]
						mu.Unlock()
						if gate, ok := gates[key]; ok && attempt == 1 {
							started <- key
							<-gate
							ra := "1"
							if key == "extend" {
								ra = "90"
							}
							return jsonResponse(http.StatusTooManyRequests, map[string]any{}, map[string]string{"Retry-After": ra}), nil
						}
						return jsonResponse(http.StatusOK, driveItem(key, key, false), nil), nil
					}

					var body struct {
						Requests []struct {
							ID  string `json:"id"`
							URL string `json:"url"`
						} `json:"requests"`
					}
					raw, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(raw, &body)
					ids := make([]string, len(body.Requests))
					for i, entry := range body.Requests {
						pathOnly, _, _ := strings.Cut(entry.URL, "?")
						segs := strings.Split(pathOnly, "/")
						ids[i] = segs[len(segs)-1]
					}
					mu.Lock()
					batches = append(batches, ids)
					batchNum := len(batches)
					mu.Unlock()

					if batchNum == 1 && throttle == "outer" {
						return jsonResponse(http.StatusTooManyRequests, map[string]any{}, map[string]string{"Retry-After": "60"}), nil
					}
					responses := make([]any, 0, len(body.Requests))
					for i, entry := range body.Requests {
						key := ids[i]
						if batchNum == 1 && key == "b" {
							responses = append(responses, map[string]any{
								"id":      entry.ID,
								"status":  429,
								"headers": map[string]any{"retry-after": "60"},
							})
						} else {
							responses = append(responses, map[string]any{
								"id":     entry.ID,
								"status": 200,
								"body":   driveItem(key, "new-"+key+".txt", false),
							})
						}
					}
					return jsonResponse(http.StatusOK, map[string]any{"responses": responses}, nil), nil
				}),
			}

			drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient, Clock: clk})
			var wg sync.WaitGroup
			for _, key := range []string{"extend", "short"} {
				wg.Add(1)
				go func(k string) {
					defer wg.Done()
					if _, err := drv.GetMetadata(context.Background(), k); err != nil {
						t.Errorf("in-flight %s failed: %v", k, err)
					}
				}(key)
				if got := <-started; got != key {
					t.Fatalf("expected %s started, got %s", key, got)
				}
			}

			batchResult := make(chan []string, 1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				res := drv.RenameMany(context.Background(), []storage.RenameRequest{
					{FileID: "a", NewName: "new-a.txt"},
					{FileID: "b", NewName: "new-b.txt"},
				})
				if res["a"].Err != nil || res["b"].Err != nil {
					t.Errorf("rename_many failed: %+v", res)
					return
				}
				batchResult <- []string{res["a"].File.Name, res["b"].File.Name}
			}()

			if got := clk.NextWait(t); !got.Equal(t0.Add(60 * time.Second)) {
				t.Fatalf("expected 60s wait, got %v", got)
			}

			// Independent driver shares neither cooldown nor cancellation state.
			independent := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient, Clock: clk})
			indItem, err := independent.GetMetadata(context.Background(), "independent")
			if err != nil || indItem.ID != "independent" {
				t.Fatalf("independent driver blocked or failed: %+v %v", indItem, err)
			}

			queuedCtx, cancelQueued := context.WithCancel(context.Background())
			queuedDone := make(chan error, 1)
			go func() {
				_, err := drv.GetMetadata(queuedCtx, "queued")
				queuedDone <- err
			}()
			if got := clk.NextWait(t); !got.Equal(t0.Add(60 * time.Second)) {
				t.Fatalf("queued request did not wait on cooldown: %v", got)
			}

			clk.Advance(t0.Add(5 * time.Second))
			close(gates["extend"])
			if got := clk.NextWait(t); !got.Equal(t0.Add(95 * time.Second)) {
				t.Fatalf("extend did not push deadline to t0+95s: %v", got)
			}
			clk.Advance(t0.Add(10 * time.Second))
			close(gates["short"])
			if got := clk.NextWait(t); !got.Equal(t0.Add(95 * time.Second)) {
				t.Fatalf("short should wait until extended t0+95s: %v", got)
			}

			clk.Advance(t0.Add(60 * time.Second))
			// Both batch retry and queued request recheck the extended deadline.
			w1, w2 := clk.NextWait(t), clk.NextWait(t)
			if !w1.Equal(t0.Add(95*time.Second)) || !w2.Equal(t0.Add(95*time.Second)) {
				t.Fatalf("expected recheck at t0+95s, got %v and %v", w1, w2)
			}

			cancelQueued()
			if err := <-queuedDone; !errors.Is(err, context.Canceled) {
				t.Fatalf("expected canceled queued request, got %v", err)
			}

			clk.Advance(t0.Add(95 * time.Second))
			wg.Wait()

			gotNames := <-batchResult
			if !reflect.DeepEqual(gotNames, []string{"new-a.txt", "new-b.txt"}) {
				t.Fatalf("unexpected names: %v", gotNames)
			}
			wantBatches := [][]string{{"a", "b"}, {"b"}}
			if throttle == "outer" {
				wantBatches = [][]string{{"a", "b"}, {"a", "b"}}
			}
			mu.Lock()
			gotBatches := batches
			queuedAttempts := attempts["queued"]
			mu.Unlock()
			if !reflect.DeepEqual(gotBatches, wantBatches) || queuedAttempts != 0 {
				t.Fatalf("batches=%v want %v queuedAttempts=%d", gotBatches, wantBatches, queuedAttempts)
			}
		})
	}
}

func TestGetMetadataManyConcurrentAndOrderPreserving(t *testing.T) {
	var mu sync.Mutex
	var active, peak int
	started := make(chan string, 5)
	release := make(chan struct{})

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				t.Fatalf("expected direct GET, got %s %s", r.Method, r.URL.Path)
			}
			segs := strings.Split(r.URL.Path, "/")
			id := segs[len(segs)-1]

			mu.Lock()
			active++
			if active > peak {
				peak = active
			}
			mu.Unlock()
			started <- id
			<-release
			mu.Lock()
			active--
			mu.Unlock()

			if id == "missing" {
				return jsonResponse(http.StatusNotFound, map[string]any{"error": map[string]any{"code": "itemNotFound"}}, nil), nil
			}
			return jsonResponse(http.StatusOK, driveItem(id, "name-"+id, false), nil), nil
		}),
	}

	drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})

	empty, err := drv.GetMetadataMany(context.Background(), nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty input: got items=%v err=%v", empty, err)
	}

	done := make(chan []storage.FileItem, 1)
	errCh := make(chan error, 1)
	go func() {
		items, err := drv.GetMetadataMany(context.Background(), []string{"1", "2", "3", "4", "5"})
		if err != nil {
			errCh <- err
			return
		}
		done <- items
	}()

	for range onedrive.ReadConcurrency {
		<-started
	}
	time.Sleep(15 * time.Millisecond)
	mu.Lock()
	if peak != onedrive.ReadConcurrency {
		mu.Unlock()
		t.Fatalf("expected peak concurrency %d, got %d", onedrive.ReadConcurrency, peak)
	}
	mu.Unlock()
	close(release)

	select {
	case err := <-errCh:
		t.Fatalf("GetMetadataMany failed: %v", err)
	case items := <-done:
		gotIDs := make([]string, len(items))
		for i, item := range items {
			gotIDs[i] = item.ID
		}
		if !reflect.DeepEqual(gotIDs, []string{"1", "2", "3", "4", "5"}) {
			t.Fatalf("order mismatch: %v", gotIDs)
		}
	}

	_, err = drv.GetMetadataMany(context.Background(), []string{"1", "missing"})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.NotFound {
		t.Fatalf("expected NOT_FOUND error, got %v", err)
	}
}

func TestExecuteServiceBatchWindowDoesNotMultiplyGraphConcurrency(t *testing.T) {
	var mu sync.Mutex
	var active, peak int
	var batchSizes []int
	started := make(chan int, 8)
	gates := make([]chan struct{}, 3)
	for i := range gates {
		gates[i] = make(chan struct{})
	}
	var callIdx atomic.Int32

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/children") {
				var items []any
				for i := range 41 {
					id := fmt.Sprintf("file-%d", i)
					item := driveItem(id, fmt.Sprintf("old-%d.txt", i), false)
					item["parentReference"] = map[string]any{"id": "root-id", "path": "/drive/root:"}
					items = append(items, item)
				}
				return jsonResponse(http.StatusOK, map[string]any{"value": items}, nil), nil
			}
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/root") {
				root := folderItem("root-id", "root", "")
				root["root"] = map[string]any{}
				return jsonResponse(http.StatusOK, root, nil), nil
			}
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/$batch") {
				var body struct {
					Requests []struct {
						ID   string            `json:"id"`
						URL  string            `json:"url"`
						Body map[string]string `json:"body"`
					} `json:"requests"`
				}
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &body)
				idx := int(callIdx.Add(1)) - 1

				mu.Lock()
				batchSizes = append(batchSizes, len(body.Requests))
				active++
				if active > peak {
					peak = active
				}
				mu.Unlock()

				started <- idx
				if idx < len(gates) {
					<-gates[idx]
				}

				mu.Lock()
				active--
				mu.Unlock()

				responses := make([]any, 0, len(body.Requests))
				for _, entry := range body.Requests {
					segs := strings.Split(entry.URL, "/")
					id := segs[len(segs)-1]
					item := driveItem(id, entry.Body["name"], false)
					item["parentReference"] = map[string]any{"id": "root-id", "path": "/drive/root:"}
					responses = append(responses, map[string]any{"id": entry.ID, "status": 200, "body": item})
				}
				return jsonResponse(http.StatusOK, map[string]any{"responses": responses}, nil), nil
			}
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
			return nil, nil
		}),
	}

	drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
	tmp := t.TempDir()
	reg, err := storage.NewRegistry([]storage.ProviderDefinition{
		{
			Info: storage.ProviderInfo{
				ProviderType: "onedrive",
				Locations:    []string{"root", "id"},
				CanRename:    true,
			},
			CacheDirectories: true,
			DriverFactory: func(storage.Record, storage.AuthService) (storage.Driver, error) {
				return drv, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := storage.Record{StorageID: "drive", ProviderType: "onedrive", Name: "Drive", Config: map[string]any{}, Revision: 1, Credentials: map[string]string{}}
	dirCache := directory.NewCache(config.CacheSettings{}, directory.CacheOptions{})
	mgr := storage.NewManager(reg, statefile.New(filepath.Join(tmp, "settings.json"), nil), storage.State{
		SchemaVersion:   storage.StateSchemaVersion,
		Preferences:     storage.DefaultPreferences(),
		Connections:     map[string]storage.Record{"drive": rec},
		ConnectionOrder: []string{"drive"},
	}, rec, storage.ManagerOptions{CacheInvalidator: dirCache})
	dirs := directory.NewService(mgr, dirCache, directory.ServiceOptions{})
	ruleReg, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	store := rename.NewPreviewStore(rename.StoreOptions{})
	previewSvc := rename.NewPreviewService(mgr, dirs, rename.RegistryEngine{Registry: ruleReg}, store, rename.ServiceOptions{})
	execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, rename.ExecuteOptions{})

	fileIDs := make([]string, 41)
	for i := range 41 {
		fileIDs[i] = fmt.Sprintf("file-%d", i)
	}
	specs, err := rules.DecodeSpecs(json.RawMessage(`[{"type":"insert","enabled":true,"config":{"position":"prefix","text":"new-"}}]`))
	if err != nil {
		t.Fatal(err)
	}
	rootLoc := storage.RootLocation()
	previewResp, err := previewSvc.Preview(context.Background(), rename.PreviewRequest{
		StorageID: "drive",
		Location:  &rootLoc,
		FileIDs:   fileIDs,
		Rules:     specs,
	})
	if err != nil || !previewResp.Valid {
		t.Fatalf("preview failed: resp=%+v err=%v", previewResp, err)
	}

	execDone := make(chan rename.ExecuteResponse, 1)
	execErr := make(chan error, 1)
	go func() {
		resp, err := execSvc.Execute(context.Background(), previewResp.PreviewID)
		if err != nil {
			execErr <- err
			return
		}
		execDone <- resp
	}()

	first, second := <-started, <-started
	if first+second != 1 {
		t.Fatalf("expected groups 0 and 1 to start first, got %d and %d", first, second)
	}
	mu.Lock()
	if active != 2 || peak != 2 {
		t.Fatalf("expected active=peak=2, got active=%d peak=%d", active, peak)
	}
	mu.Unlock()

	close(gates[1])
	if third := <-started; third != 2 {
		t.Fatalf("expected third batch to start after second finished, got %d", third)
	}
	close(gates[0])
	close(gates[2])

	select {
	case err := <-execErr:
		t.Fatalf("execute failed: %v", err)
	case resp := <-execDone:
		if resp.Status != rename.ExecutionCompleted || resp.Counts.Renamed != 41 {
			t.Fatalf("unexpected execute result: %+v", resp)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(batchSizes, []int{20, 20, 1}) || peak != 2 || active != 0 {
		t.Fatalf("unexpected batch sizes/concurrency: sizes=%v peak=%d active=%d", batchSizes, peak, active)
	}
}

func TestCanceledMetadataReadsStopDispatchingQueuedItems(t *testing.T) {
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWaiting()
	ctx, cancel := context.WithCancel(waitCtx)
	defer cancel()
	started := make(chan struct{}, onedrive.ReadConcurrency)
	var requests atomic.Int32
	drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if requests.Add(1) <= onedrive.ReadConcurrency {
				started <- struct{}{}
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		}),
	}})
	ids := make([]string, onedrive.ReadConcurrency+5)
	for i := range ids {
		ids[i] = fmt.Sprintf("item-%d", i)
	}
	done := make(chan error, 1)
	go func() {
		_, err := drv.GetMetadataMany(ctx, ids)
		done <- err
	}()
	for range onedrive.ReadConcurrency {
		select {
		case <-started:
		case <-waitCtx.Done():
			t.Fatal("initial metadata reads did not start")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled metadata read, got %v", err)
		}
	case <-waitCtx.Done():
		t.Fatal("metadata workers did not finish after cancellation")
	}
	if got := requests.Load(); got != onedrive.ReadConcurrency {
		t.Fatalf("dispatched %d metadata requests, want %d", got, onedrive.ReadConcurrency)
	}
}

func TestPaginationValidationAndDuplicateIDs(t *testing.T) {
	t.Run("verify mode follows valid pagination link and clears display paths", func(t *testing.T) {
		nextLink := onedrive.GraphRoot + "/next-page"
		var urls []string
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				urls = append(urls, r.URL.String())
				if len(urls) == 1 {
					item := driveItem("1", "Trip", true)
					item["parentReference"] = map[string]any{"id": "root-id", "path": "/drive/root:"}
					return jsonResponse(http.StatusOK, map[string]any{
						"value":           []any{item},
						"@odata.nextLink": nextLink,
					}, nil), nil
				}
				item := driveItem("2", "photo.jpg", false)
				item["parentReference"] = map[string]any{"id": "root-id", "path": "/drive/root:"}
				return jsonResponse(http.StatusOK, map[string]any{"value": []any{item}}, nil), nil
			}),
		}
		drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
		listing, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{Verify: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(urls) != 2 || !strings.Contains(urls[0], "/root/children?") || urls[1] != nextLink {
			t.Fatalf("unexpected pagination URLs: %v", urls)
		}
		if listing.DirectoryID == nil || *listing.DirectoryID != "root-id" || len(listing.Items) != 2 ||
			listing.Items[0].Name != "Trip" || !listing.Items[0].IsDirectory ||
			listing.Items[0].Path != "" || listing.Items[0].ParentPath != "" {
			t.Fatalf("unexpected verify listing: %+v", listing)
		}
	})

	badPages := []struct {
		name  string
		pages []map[string]any
	}{
		{
			"non-string-nextLink",
			[]map[string]any{{"value": []any{folderItem("one", "same", "root-id")}, "@odata.nextLink": 123}},
		},
		{
			"untrusted-host-nextLink",
			[]map[string]any{{"value": []any{folderItem("one", "same", "root-id")}, "@odata.nextLink": "https://untrusted.example/page"}},
		},
		{
			"repeated-nextLink",
			[]map[string]any{{"value": []any{folderItem("one", "same", "root-id")}, "@odata.nextLink": onedrive.GraphRoot + "/me/drive/root/children?$select=" + onedrive.DriveItemSelect + "&$top=200"}},
		},
		{
			"null-directory-item",
			[]map[string]any{{"value": []any{folderItem("one", "same", "root-id"), nil}}},
		},
		{
			"duplicate-item-id-across-pages",
			[]map[string]any{
				{"value": []any{folderItem("dup", "A", "root-id")}, "@odata.nextLink": onedrive.GraphRoot + "/page2"},
				{"value": []any{folderItem("dup", "B", "root-id")}},
			},
		},
	}
	for _, tc := range badPages {
		t.Run(tc.name, func(t *testing.T) {
			idx := 0
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					page := tc.pages[idx]
					idx++
					return jsonResponse(http.StatusOK, page, nil), nil
				}),
			}
			drv := onedrive.NewDriver(fixedAuth{}, onedrive.DriverOptions{HTTPClient: httpClient})
			_, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{Verify: true})
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.Provider || !errors.Is(err, storage.ErrDirectoryMetadataConflict) {
				t.Fatalf("%s: expected directory metadata conflict PROVIDER_ERROR, got %v", tc.name, err)
			}
		})
	}
}

type directoryGraph struct {
	mu       sync.Mutex
	folders  map[string]map[string]any
	requests []string
}

func newDirectoryGraph() *directoryGraph {
	root := folderItem("root-id", "root", "")
	root["root"] = map[string]any{}
	root["parentReference"] = map[string]any{"path": "/drive/root:", "driveId": "opaque-default-drive"}
	return &directoryGraph{
		folders: map[string]map[string]any{
			"root-id": root,
			"a":       folderItem("a", "A", "root-id"),
			"b":       folderItem("b", "B", "a"),
			"c":       folderItem("c", "C", "b"),
			"d":       folderItem("d", "D", "c"),
			"other":   folderItem("other", "Other", "root-id"),
		},
	}
}

func (g *directoryGraph) payloadLocked(key string) map[string]any {
	item := g.folders[key]
	if key == "root-id" {
		return item
	}
	ref := item["parentReference"].(map[string]any)
	parent, _ := ref["id"].(string)
	var names []string
	for parent != "" && parent != "root-id" {
		pItem := g.folders[parent]
		names = append(names, url.PathEscape(pItem["name"].(string)))
		pRef := pItem["parentReference"].(map[string]any)
		parent, _ = pRef["id"].(string)
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	out := make(map[string]any, len(item))
	for k, v := range item {
		out[k] = v
	}
	newRef := make(map[string]any, len(ref))
	for k, v := range ref {
		newRef[k] = v
	}
	newRef["path"] = "/drive/root:/" + strings.Join(names, "/")
	out["parentReference"] = newRef
	return out
}

func (g *directoryGraph) RoundTrip(r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	route := strings.TrimPrefix(r.URL.Path, "/v1.0/me/drive/")
	g.requests = append(g.requests, r.Method+" "+route)
	if route == "root" {
		return jsonResponse(http.StatusOK, g.folders["root-id"], nil), nil
	}
	parts := strings.Split(route, "/")
	key := parts[1]
	if _, ok := g.folders[key]; !ok {
		return jsonResponse(http.StatusNotFound, map[string]any{"error": map[string]any{"code": "itemNotFound"}}, nil), nil
	}
	if len(parts) == 3 && parts[2] == "children" {
		children := []any{}
		for _, item := range g.folders {
			if item["id"] == "root-id" {
				continue
			}
			ref := item["parentReference"].(map[string]any)
			if ref["id"] == key {
				children = append(children, g.payloadLocked(item["id"].(string)))
			}
		}
		return jsonResponse(http.StatusOK, map[string]any{"value": children}, nil), nil
	}
	return jsonResponse(http.StatusOK, g.payloadLocked(key), nil), nil
}

func (g *directoryGraph) popRequests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := append([]string(nil), g.requests...)
	g.requests = nil
	return out
}

func TestDirectoryNavigationCacheHintsAncestryAndRevalidation(t *testing.T) {
	graph := newDirectoryGraph()
	now := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }

	tmp := t.TempDir()
	reg, err := storage.NewRegistry([]storage.ProviderDefinition{
		onedrive.Definition(storage.ProviderInfo{
			ProviderType: "onedrive",
			Locations:    []string{"root", "id"},
			CanRename:    true,
			BrowserAuth:  true,
		}, onedrive.DefinitionOptions{
			RedirectURI: "http://localhost/callback",
			HTTPClient:  &http.Client{Transport: graph},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Replace AuthFactory with always-connected fixedAuth for directory graph testing.
	def, _ := reg.Definition("onedrive")
	def.AuthFactory = func(storage.Record, storage.AuthPersistFunc, storage.AuthGuardFunc) (storage.AuthService, error) {
		return fixedAuth{}, nil
	}
	reg2, err := storage.NewRegistry([]storage.ProviderDefinition{def})
	if err != nil {
		t.Fatal(err)
	}

	rec := storage.Record{
		StorageID:    "drive",
		ProviderType: "onedrive",
		Name:         "Drive",
		Config:       map[string]any{"client_id": "original"},
		Revision:     1,
		Credentials:  map[string]string{"account_id": "acc-1", "refresh_token": "tok"},
	}
	dirCache := directory.NewCache(config.CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 64}, directory.CacheOptions{Now: nowFn})
	mgr := storage.NewManager(reg2, statefile.New(filepath.Join(tmp, "settings.json"), nil), storage.State{
		SchemaVersion:   storage.StateSchemaVersion,
		Preferences:     storage.DefaultPreferences(),
		Connections:     map[string]storage.Record{"drive": rec},
		ConnectionOrder: []string{"drive"},
	}, rec, storage.ManagerOptions{CacheInvalidator: dirCache})
	dirs := directory.NewService(mgr, dirCache, directory.ServiceOptions{})

	// 1. Browsing root -> A -> B -> C -> D uses parent hints (1 request per hop) and repeated jumps hit cache.
	chain := []storage.Location{
		storage.RootLocation(),
		storage.IDLocation("a"),
		storage.IDLocation("b"),
		storage.IDLocation("c"),
		storage.IDLocation("d"),
	}
	var lastListing storage.DirectoryListing
	for i, loc := range chain {
		var parent *storage.Location
		if i > 0 {
			p := chain[i-1]
			parent = &p
		}
		listing, err := dirs.ListDirectory(context.Background(), "drive", loc, directory.ListOptions{
			Mode:           directory.ModeCached,
			ParentLocation: parent,
		})
		if err != nil {
			t.Fatalf("step %d failed: %v", i, err)
		}
		if len(listing.Breadcrumbs) != i+1 {
			t.Fatalf("step %d breadcrumbs=%+v", i, listing.Breadcrumbs)
		}
		if i == 0 && (listing.DriveID == nil || *listing.DriveID != "opaque-default-drive") {
			t.Fatalf("root listing missing drive_id: %+v", listing)
		}
		lastListing = listing
	}
	wantWalk := []string{"GET root", "GET items/root-id/children", "GET items/a/children", "GET items/b/children", "GET items/c/children", "GET items/d/children"}
	if got := graph.popRequests(); !reflect.DeepEqual(got, wantWalk) {
		t.Fatalf("walk requests=%v want %v", got, wantWalk)
	}

	// Repeated breadcrumb jumps hit cache without hitting Graph.
	for _, idx := range []int{1, 4, 2, 4, 1} {
		if _, err := dirs.ListDirectory(context.Background(), "drive", lastListing.Breadcrumbs[idx].Location, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
			t.Fatal(err)
		}
	}
	if got := graph.popRequests(); len(got) != 0 {
		t.Fatalf("breadcrumb jumps should hit cache, got %v", got)
	}

	// 2. Cold deep listing resolves duplicate names and slash names; navigate reuses ancestry; refresh resolves live.
	dirCache.InvalidateConnection("drive")
	graph.mu.Lock()
	graph.folders["a"]["name"] = "Same"
	graph.folders["other"]["name"] = "Same"
	graph.folders["b"]["name"] = "with/slash"
	graph.folders["nested"] = folderItem("nested", "D", "d")
	graph.mu.Unlock()

	deep, err := dirs.ListDirectory(context.Background(), "drive", storage.IDLocation("d"), directory.ListOptions{Mode: directory.ModeCached})
	if err != nil {
		t.Fatal(err)
	}
	if deep.Path != "Same/with%2Fslash/C/D" || len(deep.Breadcrumbs) != 5 || deep.Breadcrumbs[2].Name != "with/slash" {
		t.Fatalf("unexpected deep listing: path=%q crumbs=%+v", deep.Path, deep.Breadcrumbs)
	}
	wantDeep := []string{"GET root", "GET items/d", "GET items/c", "GET items/b", "GET items/a", "GET items/d/children"}
	if got := graph.popRequests(); !reflect.DeepEqual(got, wantDeep) {
		t.Fatalf("deep cold requests=%v want %v", got, wantDeep)
	}

	// Navigate to sibling branch reuses cached root + A.
	graph.mu.Lock()
	graph.folders["branch"] = folderItem("branch", "Branch", "a")
	graph.mu.Unlock()
	if _, err := dirs.ListDirectory(context.Background(), "drive", storage.IDLocation("branch"), directory.ListOptions{Mode: directory.ModeNavigate}); err != nil {
		t.Fatal(err)
	}
	if got := graph.popRequests(); !reflect.DeepEqual(got, []string{"GET items/branch", "GET items/branch/children"}) {
		t.Fatalf("navigate did not reuse cached ancestor: %v", got)
	}

	// 3. Stale hint displays old path, while ExecuteService revalidates live membership (verify=true).
	dirCache.InvalidateConnection("drive")
	if _, err := dirs.ListDirectory(context.Background(), "drive", storage.IDLocation("a"), directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	graph.mu.Lock()
	graph.folders["b"]["name"] = "B"
	graph.folders["a"]["name"] = "A"
	graph.folders["b"]["parentReference"].(map[string]any)["id"] = "other"
	graph.mu.Unlock()
	graph.popRequests()

	parentA := storage.IDLocation("a")
	stale, err := dirs.ListDirectory(context.Background(), "drive", storage.IDLocation("b"), directory.ListOptions{
		Mode:           directory.ModeCached,
		ParentLocation: &parentA,
	})
	if err != nil {
		t.Fatal(err)
	}
	if stale.ParentLocation == nil || *stale.ParentLocation != parentA {
		t.Fatalf("expected hinted parent A, got %+v", stale.ParentLocation)
	}
	if got := graph.popRequests(); !reflect.DeepEqual(got, []string{"GET items/b/children"}) {
		t.Fatalf("expected single hinted children call, got %v", got)
	}

	ruleReg, _ := rules.NewRegistry()
	store := rename.NewPreviewStore(rename.StoreOptions{})
	previewSvc := rename.NewPreviewService(mgr, dirs, rename.RegistryEngine{Registry: ruleReg}, store, rename.ServiceOptions{})
	execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, rename.ExecuteOptions{})
	targetName := "Renamed"
	locB := storage.IDLocation("b")
	snap, err := previewSvc.Preview(context.Background(), rename.PreviewRequest{
		StorageID:  "drive",
		Location:   &locB,
		FileIDs:    []string{"c"},
		TargetName: &targetName,
	})
	if err != nil || !snap.Valid {
		t.Fatalf("preview failed: %+v %v", snap, err)
	}
	// Move C out of B before Execute; verify mode must detect membership change and reject with PREVIEW_EXPIRED.
	graph.mu.Lock()
	graph.folders["c"]["parentReference"].(map[string]any)["id"] = "other"
	graph.mu.Unlock()
	graph.popRequests()
	_, err = execSvc.Execute(context.Background(), snap.PreviewID)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.PreviewExpired {
		t.Fatalf("expected PREVIEW_EXPIRED after live revalidation, got %v", err)
	}
	if got := graph.popRequests(); !reflect.DeepEqual(got, []string{"GET items/b/children"}) {
		t.Fatalf("expected single verify children call, got %v", got)
	}

	// 4. Connection revision update invalidates cached directory ancestors.
	if _, err := mgr.Update("drive", storage.UpdateRequest{Config: map[string]any{"client_id": "replacement"}}); err != nil {
		t.Fatal(err)
	}
	graph.mu.Lock()
	graph.folders["a"]["name"] = "New connection"
	graph.mu.Unlock()
	graph.popRequests()
	reopened, err := dirs.ListDirectory(context.Background(), "drive", storage.IDLocation("a"), directory.ListOptions{Mode: directory.ModeCached})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Revision == nil || *reopened.Revision != 2 || reopened.Breadcrumbs[1].Name != "New connection" {
		t.Fatalf("revision change did not invalidate cached ancestors: %+v", reopened)
	}
}

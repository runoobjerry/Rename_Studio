package onedrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

var errInvalidGraphJSON = errors.New("invalid graph json")

// ClientOptions configures optional collaborators for OneDrive's Graph API client.
type ClientOptions struct {
	HTTPClient *http.Client
	Timeout    time.Duration
	Clock      cloud.Clock
	Logger     *logging.Logger
}

// Client wraps *cloud.Client with Microsoft Graph JSON decoding and error mapping.
type Client struct {
	*cloud.Client
}

// NewClient constructs a OneDrive Graph API client.
func NewClient(auth storage.AuthService, opts ClientOptions) *Client {
	return &Client{
		Client: cloud.NewClient(cloud.ClientConfig{
			ProviderType:           ProviderType,
			LogModule:              "OneDrive",
			Auth:                   auth,
			HTTPClient:             opts.HTTPClient,
			Timeout:                opts.Timeout,
			Clock:                  opts.Clock,
			Logger:                 opts.Logger,
			TransportReadErrorMsg:  "Microsoft Graph request failed",
			TransportWriteErrorMsg: "Remote write outcome is unknown; metadata must be checked",
			MapError: func(status int, _ http.Header, body []byte) *fault.Error {
				return MapGraphError(status, ExtractGraphCodes(body))
			},
			IsRetryableStatus: cloud.DefaultRetryableStatus,
		}),
	}
}

func (c *Client) getJSON(ctx context.Context, endpoint string, out any) error {
	resp, err := c.Do(ctx, cloud.Request{
		Method: http.MethodGet,
		URL:    endpoint,
	})
	if err != nil {
		return err
	}
	if err := cloud.DecodeJSONObject(resp.Body, out); err != nil {
		return &fault.Error{
			Code:    fault.Provider,
			Message: "Microsoft Graph returned invalid data",
			Details: map[string]any{"provider_type": ProviderType},
			Cause:   fmt.Errorf("%w: %v", errInvalidGraphJSON, err),
		}
	}
	return nil
}

type graphErrorEnvelope struct {
	Error *graphErrorNode `json:"error"`
}

type graphErrorNode struct {
	Code            string          `json:"code"`
	InnerError      *graphErrorNode `json:"innerError"`
	InnerErrorLower *graphErrorNode `json:"innererror"`
}

// ExtractGraphCodes walks a Microsoft Graph error payload and extracts outer and innerError codes.
// Malformed bodies or non-string code entries are ignored safely.
func ExtractGraphCodes(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var env graphErrorEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil
	}
	var codes []string
	for cur := env.Error; cur != nil; {
		if cur.Code != "" {
			codes = append(codes, cur.Code)
		}
		if cur.InnerError != nil {
			cur = cur.InnerError
		} else {
			cur = cur.InnerErrorLower
		}
	}
	return codes
}

var graphStatusSpecs = map[int]cloud.ErrorSpec{
	http.StatusUnauthorized:       {Code: fault.Authentication, Message: "OneDrive authorization failed"},
	http.StatusForbidden:          {Code: fault.PermissionDenied, Message: "OneDrive permission denied"},
	http.StatusNotFound:           {Code: fault.NotFound, Message: "OneDrive item was not found"},
	http.StatusPreconditionFailed: {Code: fault.RenameConflict, Message: "OneDrive item changed before the request could be applied", Reason: "SOURCE_CHANGED"},
	http.StatusConflict:           {Code: fault.RenameConflict, Message: "OneDrive rename conflict"},
	http.StatusTooManyRequests:    {Code: fault.RateLimit, Message: "Microsoft Graph rate limit reached"},
	http.StatusBadRequest:         {Code: fault.Validation, Message: "Microsoft Graph rejected the request"},
}

// MapGraphError maps Microsoft Graph HTTP statuses and error codes into stable application faults
// without exposing raw upstream error messages.
func MapGraphError(status int, codes []string) *fault.Error {
	spec, ok := graphStatusSpecs[status]
	if !ok {
		spec = cloud.ErrorSpec{
			Code:    fault.Provider,
			Message: "Microsoft Graph request failed",
		}
	}
	if status == http.StatusBadRequest || status == http.StatusConflict {
		switch {
		case slices.Contains(codes, "resourceModified"):
			spec = graphStatusSpecs[http.StatusPreconditionFailed]
		case slices.Contains(codes, "nameAlreadyExists"):
			spec = cloud.ErrorSpec{
				Code:    fault.RenameConflict,
				Message: "An item with the target name already exists in OneDrive",
			}
		}
	}
	return cloud.NewMappedError(ProviderType, "graph_status", status, codes, spec)
}

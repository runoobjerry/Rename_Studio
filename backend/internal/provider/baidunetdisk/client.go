package baidunetdisk

import (
	"net/http"
	"strconv"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

// UserAgent is the required User-Agent header for Baidu Netdisk XPan API calls.
const UserAgent = "pan.baidu.com"

// ClientOptions configures optional collaborators for Baidu Netdisk's API client.
type ClientOptions struct {
	HTTPClient *http.Client
	Timeout    time.Duration
	Clock      cloud.Clock
	Logger     *logging.Logger
}

// Client wraps *cloud.Client with query access_token injection, required User-Agent,
// HTTP 200 errno inspection, and a single forced token refresh per request.
type Client struct {
	*cloud.Client
}

// NewClient constructs a Baidu Netdisk API client.
func NewClient(tokens storage.TokenSource, opts ClientOptions) *Client {
	return &Client{
		Client: cloud.NewClient(cloud.ClientConfig{
			ProviderType:           ProviderType,
			LogModule:              "BaiduNetdisk",
			Auth:                   tokens,
			HTTPClient:             opts.HTTPClient,
			Timeout:                opts.Timeout,
			Clock:                  opts.Clock,
			Logger:                 opts.Logger,
			TransportReadErrorMsg:  "Baidu Netdisk is unavailable",
			TransportWriteErrorMsg: "Baidu Netdisk write outcome is unknown; verify metadata before continuing",
			ApplyAuth:              applyQueryAuth,
			InspectSuccess:         inspectBaiduSuccess,
			MapError: func(status int, _ http.Header, body []byte) *fault.Error {
				return MapBaiduHTTPError(status, body)
			},
			MaxAuthRefreshes: 1,
		}),
	}
}

func applyQueryAuth(req *http.Request, token string) {
	q := req.URL.Query()
	q.Set("access_token", token)
	req.URL.RawQuery = q.Encode()
	req.Header.Set("User-Agent", UserAgent)
}

func inspectBaiduSuccess(status int, _ http.Header, body []byte) *fault.Error {
	var env errorEnvelope
	if err := cloud.DecodeJSONObject(body, &env); err != nil {
		// Leave malformed JSON to the caller (or write Accept hook) so uncertain writes stay unknown.
		return nil
	}
	if errno, failed := extractEffectiveErrno(env); failed {
		return MapBaiduErrno(status, errno)
	}
	return nil
}

func extractEffectiveErrno(env errorEnvelope) (int, bool) {
	if env.Errno != 0 && env.Errno != 12 {
		return env.Errno, true
	}
	for _, item := range env.Info {
		if item.Errno != 0 {
			return item.Errno, true
		}
	}
	return env.Errno, env.Errno != 0
}

var baiduStatusSpecs = map[int]cloud.ErrorSpec{
	http.StatusUnauthorized:    {Code: fault.Authentication, Message: "Baidu Netdisk authorization was rejected; reconnect the account"},
	http.StatusForbidden:       {Code: fault.PermissionDenied, Message: "Baidu Netdisk permission denied"},
	http.StatusNotFound:        {Code: fault.NotFound, Message: "Baidu Netdisk item is missing or inaccessible"},
	http.StatusTooManyRequests: {Code: fault.RateLimit, Message: "Baidu Netdisk rate limit reached"},
	http.StatusBadRequest:      {Code: fault.Validation, Message: "Baidu Netdisk rejected the request; refresh before continuing"},
}

// MapBaiduHTTPError classifies a non-2xx Baidu Netdisk HTTP response, preferring an
// embedded Baidu errno when present.
func MapBaiduHTTPError(status int, body []byte) *fault.Error {
	if fe := inspectBaiduSuccess(status, nil, body); fe != nil {
		return fe
	}
	spec, ok := baiduStatusSpecs[status]
	if !ok {
		spec = cloud.ErrorSpec{
			Code:    fault.Provider,
			Message: "Baidu Netdisk request failed",
		}
	}
	return cloud.NewMappedError(ProviderType, "baidu_status", status, nil, spec)
}

// MapBaiduErrno maps a Baidu Netdisk API errno into a stable application fault without
// leaking raw upstream response text.
func MapBaiduErrno(status int, errno int) *fault.Error {
	var spec cloud.ErrorSpec
	switch errno {
	case -6, 110, 111, 112, 31045:
		spec = cloud.ErrorSpec{
			Code:    fault.Authentication,
			Message: "Baidu Netdisk authorization was rejected; reconnect the account",
		}
	case 31034, 9013, 31326, 31024:
		spec = cloud.ErrorSpec{
			Code:    fault.RateLimit,
			Message: "Baidu Netdisk rate limit reached",
		}
	case -8, 31061:
		spec = cloud.ErrorSpec{
			Code:    fault.RenameConflict,
			Message: "A file or folder with the target name already exists",
		}
	case -9, 31066, 31062:
		spec = cloud.ErrorSpec{
			Code:    fault.NotFound,
			Message: "Baidu Netdisk item is missing or inaccessible",
		}
	case -3, 10, 31041, 31064:
		spec = cloud.ErrorSpec{
			Code:    fault.PermissionDenied,
			Message: "Baidu Netdisk permission denied",
		}
	case -7, 2, 31023, 31063:
		spec = cloud.ErrorSpec{
			Code:    fault.Validation,
			Message: "Baidu Netdisk rejected the request; check the filename or path",
		}
	default:
		spec = cloud.ErrorSpec{
			Code:    fault.Provider,
			Message: "Baidu Netdisk request failed",
		}
	}
	return cloud.NewMappedError(ProviderType, "baidu_status", status, []string{strconv.Itoa(errno)}, spec)
}

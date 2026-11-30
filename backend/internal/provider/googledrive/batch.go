package googledrive

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type batchSubRequest struct {
	Method       string
	PathAndQuery string
	ContentType  string
	Body         []byte
}

type batchSubResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

func (r batchSubResponse) IsSuccess() bool {
	return r.StatusCode >= 200 && r.StatusCode < 300
}

// buildBatchRequest encodes sub-requests into a Google Drive v3 multipart/mixed payload.
func buildBatchRequest(reqs []batchSubRequest) (contentType string, payload []byte, err error) {
	var rawBoundary [16]byte
	if _, err := rand.Read(rawBoundary[:]); err != nil {
		return "", nil, err
	}
	boundary := "rename-studio-" + hex.EncodeToString(rawBoundary[:])
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.SetBoundary(boundary); err != nil {
		return "", nil, err
	}

	for i, req := range reqs {
		hdr := textproto.MIMEHeader{
			"Content-Type": {"application/http"},
			"Content-ID":   {strconv.Itoa(i)},
		}
		part, err := writer.CreatePart(hdr)
		if err != nil {
			return "", nil, err
		}
		var inner bytes.Buffer
		fmt.Fprintf(&inner, "%s %s HTTP/1.1\r\n", req.Method, req.PathAndQuery)
		if req.ContentType != "" {
			fmt.Fprintf(&inner, "Content-Type: %s\r\n", req.ContentType)
		}
		if len(req.Body) > 0 {
			fmt.Fprintf(&inner, "Content-Length: %d\r\n", len(req.Body))
		}
		inner.WriteString("\r\n")
		if len(req.Body) > 0 {
			inner.Write(req.Body)
			inner.WriteString("\r\n")
		}
		if _, err := part.Write(inner.Bytes()); err != nil {
			return "", nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return "", nil, err
	}
	return "multipart/mixed; boundary=" + boundary, buf.Bytes(), nil
}

// parseBatchResponse decodes a Google Drive v3 multipart/mixed batch response and verifies
// complete, unique Content-ID matching for all expectedCount parts in request order.
func parseBatchResponse(contentType string, body []byte, expectedCount int) ([]batchSubResponse, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/mixed" || params["boundary"] == "" {
		return nil, &fault.Error{
			Code:    fault.Provider,
			Message: "Google Drive returned an invalid metadata batch",
		}
	}

	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	results := make([]batchSubResponse, expectedCount)
	seen := make([]bool, expectedCount)
	count := 0

	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Google Drive returned an invalid metadata batch",
				Cause:   err,
			}
		}

		idx, ok := parseResponseContentID(part.Header.Get("Content-ID"), expectedCount)
		if !ok || seen[idx] {
			_ = part.Close()
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Google Drive returned invalid metadata batch IDs",
			}
		}

		partMediaType, _, mtErr := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if mtErr != nil || partMediaType != "application/http" {
			_ = part.Close()
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Google Drive returned an invalid metadata batch part",
			}
		}

		raw, readErr := io.ReadAll(part)
		_ = part.Close()
		if readErr != nil {
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Google Drive returned an invalid metadata batch part",
				Cause:   readErr,
			}
		}

		sub, parseErr := parseEmbeddedHTTPResponse(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		seen[idx] = true
		results[idx] = sub
		count++
	}

	if count != expectedCount {
		return nil, &fault.Error{
			Code:    fault.Provider,
			Message: "Google Drive omitted a metadata batch response",
		}
	}
	return results, nil
}

func parseResponseContentID(raw string, expectedCount int) (int, bool) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "<")
	cleaned = strings.TrimSuffix(cleaned, ">")
	suffix, ok := strings.CutPrefix(cleaned, "response-")
	if !ok || suffix == "" {
		return 0, false
	}
	idx, err := strconv.Atoi(suffix)
	if err != nil || idx < 0 || idx >= expectedCount || strconv.Itoa(idx) != suffix {
		return 0, false
	}
	return idx, true
}

func parseEmbeddedHTTPResponse(raw []byte) (batchSubResponse, error) {
	invalidResp := func(cause error) (batchSubResponse, error) {
		return batchSubResponse{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Google Drive returned an invalid metadata HTTP response",
			Cause:   cause,
		}
	}
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), nil)
	if err != nil {
		return invalidResp(err)
	}
	subBody, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return invalidResp(readErr)
	}
	return batchSubResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       subBody,
	}, nil
}

package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type authStartResponse struct {
	AuthorizationURL string `json:"authorization_url"`
	RedirectURI      string `json:"redirect_uri"`
}

type authCallbackPayload struct {
	Type      string         `json:"type"`
	StorageID *string        `json:"storage_id"`
	Status    string         `json:"status"`
	Message   string         `json:"message"`
	ErrorCode *fault.Code    `json:"error_code"`
	Details   map[string]any `json:"details"`
}

func (s *Server) getAuthStatus(r *http.Request) (any, error) {
	auth, err := s.storages.Auth(r.PathValue("storage_id"), true)
	if err != nil {
		return nil, err
	}
	return auth.Status(), nil
}

func (s *Server) startAuth(r *http.Request) (any, error) {
	start, err := s.storages.StartAuthorization(r.PathValue("storage_id"), s.redirectURI)
	if err != nil {
		return nil, err
	}
	return authStartResponse{
		AuthorizationURL: start.AuthorizationURL,
		RedirectURI:      s.redirectURI,
	}, nil
}

func (s *Server) disconnectAuth(r *http.Request) (any, error) {
	storageID := r.PathValue("storage_id")
	auth, err := s.storages.Auth(storageID, true)
	if err != nil {
		return nil, err
	}
	if err := auth.Disconnect(); err != nil {
		return nil, err
	}
	s.logger.Printf(slog.LevelInfo, "Auth", "Storage authorization removed storage_id=%s", storageID)
	return response{status: http.StatusNoContent}, nil
}

func (s *Server) authCallback(r *http.Request) (any, error) {
	q := r.URL.Query()
	storageID, err := s.storages.FinishAuthorization(r.Context(), q.Get("code"), q.Get("state"), q.Get("error"))

	var storageIDPtr *string
	if storageID != "" {
		storageIDPtr = &storageID
	}

	payload := authCallbackPayload{
		Type:      "storage-auth",
		StorageID: storageIDPtr,
		Details:   map[string]any{},
	}
	var status int
	var displayMessage string
	var logCode fault.Code

	if err == nil {
		status = http.StatusOK
		payload.Status = "connected"
		payload.Message = "Storage connected. You can close this window."
		displayMessage = "The account is connected. You can close this window."
		s.logger.Printf(slog.LevelInfo, "Auth", "Storage authorization completed storage_id=%s", storageID)
	} else {
		status = http.StatusBadRequest
		payload.Status = "failed"
		displayMessage = "Authorization could not be completed. Return to connection settings, check the configuration, and authorize again."

		if fe, ok := errors.AsType[*fault.Error](err); ok {
			logCode = fe.Code
			payload.Message = fe.Message
			if len(fe.Details) > 0 {
				payload.Details = fe.Details
			}
		} else {
			logCode = fault.Internal
			payload.Message = "An unexpected error occurred"
		}
		payload.ErrorCode = &logCode

		if storageID != "" {
			s.logger.Printf(slog.LevelWarn, "Auth", "Storage authorization failed error_code=%s storage_id=%s", logCode, storageID)
		} else {
			s.logger.Printf(slog.LevelWarn, "Auth", "Storage authorization failed error_code=%s", logCode)
		}
	}

	// json.Marshal escapes '<', '>', '&', U+2028, and U+2029 so embedded script data cannot break out.
	payloadJSON, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return nil, marshalErr
	}
	originJSON, _ := json.Marshal(s.origin)

	html := fmt.Sprintf(
		`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Account authorization</title></head><body><p>%s</p><script>if(window.opener)window.opener.postMessage(%s,%s);setTimeout(()=>window.close(),500);</script></body></html>`,
		displayMessage,
		payloadJSON,
		originJSON,
	)
	return htmlResponse{
		status: status,
		body:   []byte(html),
		code:   logCode,
	}, nil
}

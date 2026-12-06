package httpapi

import (
	"net/http"
	"slices"
	"strings"
)

const corsMethods = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
const corsHeaders = "Accept, Accept-Language, Content-Language, Content-Type"

var (
	allowedCORSMethods = strings.Split(corsMethods, ", ")
	allowedCORSHeaders = strings.Split(strings.ToLower(corsHeaders), ", ")
)

func cors(w http.ResponseWriter, r *http.Request, allowed string) (int, bool) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return 0, false
	}
	h := w.Header()
	if origin == allowed {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Add("Vary", "Origin")
	}
	method := r.Header.Get("Access-Control-Request-Method")
	if r.Method != http.MethodOptions || method == "" {
		return 0, false
	}
	h.Set("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", corsMethods)
	h.Set("Access-Control-Allow-Headers", corsHeaders)
	h.Set("Access-Control-Max-Age", "600")
	var failures []string
	if origin != allowed {
		failures = append(failures, "origin")
	}
	if !slices.Contains(allowedCORSMethods, method) {
		failures = append(failures, "method")
	}
	if headers := r.Header.Get("Access-Control-Request-Headers"); headers != "" {
		for header := range strings.SplitSeq(strings.ToLower(headers), ",") {
			if !slices.Contains(allowedCORSHeaders, strings.TrimSpace(header)) {
				failures = append(failures, "headers")
				break
			}
		}
	}
	status, message := http.StatusOK, "OK"
	if len(failures) > 0 {
		status, message = http.StatusBadRequest, "Disallowed CORS "+strings.Join(failures, ", ")
	}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(message))
	return status, true
}

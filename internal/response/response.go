// Package response writes the JSON bodies every meta endpoint shares.
package response

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

// Error is the body of every failed request, in the format of decision 0016: error and
// message always, the other fields when they apply.
type Error struct {
	Error     string   `json:"error"`
	Reason    string   `json:"reason,omitempty"`
	Message   string   `json:"message"`
	Parameter string   `json:"parameter,omitempty"`
	Position  int      `json:"position,omitempty"`
	Expected  []string `json:"expected,omitempty"`
}

// WriteJSON sends value as JSON with status.
func WriteJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		// The status code is already sent, so logging is the only thing left to do.
		slog.Warn("response not written", "error", err)
	}
}

// WriteError sends an Error body with status.
func WriteError(writer http.ResponseWriter, status int, code, message string) {
	WriteJSON(writer, status, Error{Error: code, Message: message})
}

// WithJSONErrors serves router, and answers requests no route serves with a JSON error like
// every other error of the API, instead of the router's plain text.
func WithJSONErrors(router *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if _, pattern := router.Handler(request); pattern != "" {
			router.ServeHTTP(writer, request)
			return
		}
		writeUnmatched(writer, request, router)
	})
}

// writeUnmatched lets the router decide between 404 and 405, and which methods to put in
// Allow, then answers in JSON.
func writeUnmatched(writer http.ResponseWriter, request *http.Request, router *http.ServeMux) {
	outcome := &statusRecorder{header: http.Header{}}
	router.ServeHTTP(outcome, request)
	switch outcome.status {
	case http.StatusNotFound:
		WriteJSON(writer, http.StatusNotFound, Error{
			Error: "not_found", Reason: "unknown_route", Message: "no route " + request.Method + " " + request.URL.Path,
		})
	case http.StatusMethodNotAllowed:
		allow := outcome.header.Get("Allow")
		writer.Header().Set("Allow", allow)
		WriteJSON(writer, http.StatusMethodNotAllowed, Error{
			Error: "method_not_allowed", Message: request.Method + " is not accepted on " + request.URL.Path, Expected: strings.Split(allow, ", "),
		})
	default:
		// Redirects to the clean form of a path: nothing to translate.
		router.ServeHTTP(writer, request)
	}
}

// statusRecorder keeps the status and headers a handler writes, and drops its body.
type statusRecorder struct {
	header http.Header
	status int
}

func (recorder *statusRecorder) Header() http.Header { return recorder.header }

func (recorder *statusRecorder) WriteHeader(status int) { recorder.status = status }

func (recorder *statusRecorder) Write(body []byte) (int, error) {
	if recorder.status == 0 {
		recorder.status = http.StatusOK
	}
	return len(body), nil
}

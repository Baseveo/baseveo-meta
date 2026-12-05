// Package response writes the JSON bodies every meta endpoint shares.
package response

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Error is the body of every failed request.
type Error struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// WriteJSON sends value as JSON with status.
func WriteJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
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

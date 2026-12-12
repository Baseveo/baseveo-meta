// Package response writes the JSON bodies every meta endpoint shares. Error bodies come from
// httperror in baseveo-go.
package response

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/baseveo/baseveo-go/httperror"
)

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

// WriteError sends an error body in the shared format with only a code and a message.
func WriteError(writer http.ResponseWriter, status int, code, message string) {
	httperror.Write(writer, status, httperror.Response{Error: code, Message: message})
}

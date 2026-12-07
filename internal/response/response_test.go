package response_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/response"
)

func TestWritesAnErrorWithItsCodeAndMessage(t *testing.T) {
	recorder := httptest.NewRecorder()

	response.WriteError(recorder, http.StatusUnauthorized, "missing_identity", "requests must come through the gateway")

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Equal(t, "nosniff", recorder.Header().Get("X-Content-Type-Options"))
	assert.JSONEq(t, `{"error":"missing_identity","message":"requests must come through the gateway"}`, recorder.Body.String())
}

func TestWritesAValueAsJSON(t *testing.T) {
	recorder := httptest.NewRecorder()

	response.WriteJSON(recorder, http.StatusOK, map[string][]string{"schemas": {"public"}})

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	assert.JSONEq(t, `{"schemas":["public"]}`, recorder.Body.String())
}

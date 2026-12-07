package response_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/response"
)

func newRouter() http.Handler {
	router := http.NewServeMux()
	router.HandleFunc("POST /query", func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusTeapot) })
	return response.WithJSONErrors(router)
}

func TestUnknownRoutesAnswerInJSON(t *testing.T) {
	recorder := httptest.NewRecorder()

	newRouter().ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/nope", nil))

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.Equal(t, "nosniff", recorder.Header().Get("X-Content-Type-Options"))
	assert.JSONEq(t, `{"error":"not_found","reason":"unknown_route","message":"no route GET /nope"}`, recorder.Body.String())
}

func TestUnacceptedMethodsListTheAcceptedOnes(t *testing.T) {
	recorder := httptest.NewRecorder()

	newRouter().ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/query", nil))

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	assert.Equal(t, "POST", recorder.Header().Get("Allow"))
	assert.JSONEq(t, `{"error":"method_not_allowed","message":"GET is not accepted on /query","expected":["POST"]}`, recorder.Body.String())
}

func TestMatchedRoutesRunAsUsual(t *testing.T) {
	recorder := httptest.NewRecorder()

	newRouter().ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/query", nil))

	assert.Equal(t, http.StatusTeapot, recorder.Code)
}

package identity_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/identity"
)

func TestRequireServiceRoleLetsOnlyServiceRoleThrough(t *testing.T) {
	tests := []struct {
		name       string
		role       string
		wantStatus int
	}{
		{name: "service role", role: "service_role", wantStatus: http.StatusTeapot},
		{name: "anonymous", role: "anon", wantStatus: http.StatusForbidden},
		{name: "signed-in user", role: "authenticated", wantStatus: http.StatusForbidden},
		{name: "not through the gateway", role: "", wantStatus: http.StatusUnauthorized},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			next := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusTeapot) })
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/schemas/public/tables", nil)
			if test.role != "" {
				request.Header.Set(identity.RoleHeader, test.role)
			}
			recorder := httptest.NewRecorder()

			identity.RequireServiceRole(next).ServeHTTP(recorder, request)

			assert.Equal(t, test.wantStatus, recorder.Code)
		})
	}
}

func TestRefusalsSayWhichKeyIsNeeded(t *testing.T) {
	tests := []struct {
		name     string
		role     string
		expected string
	}{
		{
			name: "anonymous", role: "anon",
			expected: `{"error":"forbidden","reason":"role_not_allowed","message":"the meta API needs the service_role key","parameter":"apikey","expected":["service_role"]}`,
		},
		{
			name: "not through the gateway", role: "",
			expected: `{"error":"missing_identity","message":"requests must come through the gateway"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/schemas", nil)
			if test.role != "" {
				request.Header.Set(identity.RoleHeader, test.role)
			}
			recorder := httptest.NewRecorder()

			identity.RequireServiceRole(http.NotFoundHandler()).ServeHTTP(recorder, request)

			assert.JSONEq(t, test.expected, recorder.Body.String())
		})
	}
}

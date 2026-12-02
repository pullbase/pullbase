package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pullbase/pullbase/server/pkg/auth"
	"github.com/pullbase/pullbase/server/pkg/models"
)

func TestRoleMiddleware(t *testing.T) {
	envID := int64(1)
	admin := &auth.Claims{Role: models.RoleAdmin}
	user := &auth.Claims{Role: models.RoleUser}
	viewer := &auth.Claims{Role: models.RoleViewer}
	agent := &auth.Claims{Role: models.RoleAgent}
	scopedAdmin := &auth.Claims{Role: models.RoleAdmin, EnvironmentID: &envID}
	scopedViewer := &auth.Claims{Role: models.RoleViewer, EnvironmentID: &envID}

	adminOrUser := []string{models.RoleAdmin, models.RoleUser}

	tests := []struct {
		name       string
		middleware func(http.Handler) http.Handler
		method     string
		claims     *auth.Claims // nil means no claims in the request
		want       int
	}{
		{"requireRoles allows a listed role", requireRoles(adminOrUser...), http.MethodPost, user, http.StatusOK},
		{"requireRoles denies an unlisted role", requireRoles(adminOrUser...), http.MethodGet, viewer, http.StatusForbidden},
		{"requireRoles denies an environment-scoped token", requireRoles(adminOrUser...), http.MethodGet, scopedAdmin, http.StatusForbidden},
		{"requireRoles denies a request without claims", requireRoles(adminOrUser...), http.MethodGet, nil, http.StatusForbidden},

		{"requireRolesToWrite lets GET through", requireRolesToWrite(adminOrUser...), http.MethodGet, viewer, http.StatusOK},
		{"requireRolesToWrite lets HEAD through", requireRolesToWrite(adminOrUser...), http.MethodHead, viewer, http.StatusOK},
		{"requireRolesToWrite denies POST", requireRolesToWrite(adminOrUser...), http.MethodPost, viewer, http.StatusForbidden},
		{"requireRolesToWrite denies PUT", requireRolesToWrite(adminOrUser...), http.MethodPut, viewer, http.StatusForbidden},
		{"requireRolesToWrite denies DELETE", requireRolesToWrite(adminOrUser...), http.MethodDelete, agent, http.StatusForbidden},
		{"requireRolesToWrite denies OPTIONS", requireRolesToWrite(adminOrUser...), http.MethodOptions, viewer, http.StatusForbidden},
		{"requireRolesToWrite allows a listed role to write", requireRolesToWrite(adminOrUser...), http.MethodDelete, admin, http.StatusOK},
		{"requireRolesToWrite denies an environment-scoped write", requireRolesToWrite(adminOrUser...), http.MethodPut, scopedAdmin, http.StatusForbidden},

		{"requireEnvironmentScopeOrRoles allows an environment-scoped token", requireEnvironmentScopeOrRoles(adminOrUser...), http.MethodPut, scopedViewer, http.StatusOK},
		{"requireEnvironmentScopeOrRoles allows a listed role", requireEnvironmentScopeOrRoles(adminOrUser...), http.MethodPut, user, http.StatusOK},
		{"requireEnvironmentScopeOrRoles denies an unlisted role", requireEnvironmentScopeOrRoles(adminOrUser...), http.MethodPut, viewer, http.StatusForbidden},
		{"requireEnvironmentScopeOrRoles denies a request without claims", requireEnvironmentScopeOrRoles(adminOrUser...), http.MethodPut, nil, http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequest(tt.method, "/", nil)
			if tt.claims != nil {
				req = req.WithContext(context.WithValue(req.Context(), UserClaimsKey, tt.claims))
			}
			rec := httptest.NewRecorder()

			tt.middleware(next).ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("got status %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

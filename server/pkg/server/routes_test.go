//go:build integration
// +build integration

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chi "github.com/go-chi/chi/v5"
	"github.com/pullbase/pullbase/server/pkg/models"
	server "github.com/pullbase/pullbase/server/pkg/server"
	"github.com/pullbase/pullbase/server/pkg/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// managementRoutes lists every route in the management group and the roles that
// may call it. Environment-scoped tokens may call none of them. A route may end
// with a query string that the request needs.
var managementRoutes = []struct {
	method string
	route  string
	body   func(f routeFixture) string
	roles  []string
}{
	{"GET", "/api/v1/users", nil, adminOnly},
	{"POST", "/api/v1/users", func(f routeFixture) string {
		return fmt.Sprintf(`{"username":"%s-new","password":"a-long-password-123","role":"viewer"}`, f.name)
	}, adminOnly},
	{"DELETE", "/api/v1/users/{userID}", func(f routeFixture) string {
		return fmt.Sprintf(`{"confirm_username":"%s"}`, f.name)
	}, adminOnly},
	{"POST", "/api/v1/validate-config", func(f routeFixture) string { return `{}` }, allRoles},
	{"GET", "/api/v1/tokens/expiring", nil, adminOrUser},

	{"POST", "/api/v1/servers/", func(f routeFixture) string {
		return fmt.Sprintf(`{"id":"%s-new","name":"%s-new","environment_id":%d}`, f.name, f.name, f.envID)
	}, adminOrUser},
	{"GET", "/api/v1/servers/", nil, allRoles},
	{"GET", "/api/v1/servers/{serverID}", nil, allRoles},
	{"PUT", "/api/v1/servers/{serverID}", func(f routeFixture) string {
		return fmt.Sprintf(`{"name":"%s-renamed"}`, f.name)
	}, adminOrUser},
	{"DELETE", "/api/v1/servers/{serverID}", nil, adminOrUser},
	{"POST", "/api/v1/servers/{serverID}/toggle-auto-reconcile", nil, adminOrUser},
	{"GET", "/api/v1/servers/{serverID}/status/history", nil, allRoles},
	{"GET", "/api/v1/servers/{serverID}/drift", nil, allRoles},
	{"GET", "/api/v1/servers/{serverID}/tokens", nil, adminOrUser},
	{"POST", "/api/v1/servers/{serverID}/tokens", func(f routeFixture) string {
		return `{"description":"route test"}`
	}, adminOrUser},
	{"DELETE", "/api/v1/servers/{serverID}/tokens/{tokenID}", nil, adminOrUser},
	{"GET", "/api/v1/servers/{serverID}/install", nil, adminOrUser},
	{"GET", "/api/v1/servers/{serverID}/install-script?token={agentToken}", nil, adminOrUser},

	{"POST", "/api/v1/environments/", func(f routeFixture) string {
		return fmt.Sprintf(`{"name":"%s-new","repo_url":"https://github.com/example/%s-new.git","installation_id":1}`, f.name, f.name)
	}, adminOrUser},
	{"GET", "/api/v1/environments/", nil, allRoles},
	{"GET", "/api/v1/environments/{environmentID}", nil, allRoles},
	{"PUT", "/api/v1/environments/{environmentID}", func(f routeFixture) string {
		return fmt.Sprintf(`{"name":"%s-renamed","repo_url":"https://github.com/example/%s.git","installation_id":1}`, f.name, f.name)
	}, adminOrUser},
	{"DELETE", "/api/v1/environments/{environmentID}", nil, adminOrUser},
	{"POST", "/api/v1/environments/{environmentID}/toggle-auto-reconcile", nil, adminOrUser},
	{"POST", "/api/v1/environments/{environmentID}/test-webhook", nil, adminOrUser},
	{"POST", "/api/v1/environments/{id}/rollback", func(f routeFixture) string {
		return `{"to_commit":"cccccccc"}`
	}, adminOrUser},
	{"GET", "/api/v1/environments/{id}/rollbacks", nil, allRoles},
	{"GET", "/api/v1/environments/{id}/commits", nil, allRoles},
	{"GET", "/api/v1/webhook-statuses", nil, allRoles},
	{"GET", "/api/v1/environments/health", nil, allRoles},
	{"GET", "/api/v1/rollbacks/{id}", nil, allRoles},
	{"GET", "/api/v1/metrics/drift", nil, allRoles},
	{"GET", "/api/v1/metrics/reconciliation", nil, allRoles},
	{"GET", "/api/v1/metrics/connectivity", nil, allRoles},
}

var (
	adminOnly   = []string{models.RoleAdmin}
	adminOrUser = []string{models.RoleAdmin, models.RoleUser}
	allRoles    = []string{models.RoleAdmin, models.RoleUser, models.RoleViewer}
)

// otherRoutes lists the /api/v1 routes outside the management group. Each has its
// own rule and its own tests.
var otherRoutes = map[string]bool{
	"GET /api/v1/healthz":                   true,
	"GET /api/v1/readyz":                    true,
	"GET /api/v1/bootstrap/status":          true,
	"POST /api/v1/bootstrap/admin":          true,
	"POST /api/v1/auth/login":               true,
	"GET /api/v1/serverinfo/{serverID}":     true,
	"GET /api/v1/agent/serverinfo":          true,
	"PUT /api/v1/agent/status":              true,
	"GET /api/v1/agent/git-token":           true,
	"GET /api/v1/auth/me":                   true,
	"PUT /api/v1/servers/{serverID}/status": true,
}

// routeFixture holds fresh records for one request, so a request that deletes or
// changes a record does not affect the next one.
type routeFixture struct {
	name       string
	envID      int64
	serverID   string
	tokenID    int
	agentToken string
	userID     int
	rollbackID int64
}

var fixtureCount atomic.Int64

func newRouteFixture(t *testing.T, ts *testServer, notifyURL string) routeFixture {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("route-fixture-%d", fixtureCount.Add(1))

	env, err := ts.Repo.CreateEnvironment(ctx, name, "https://github.com/example/"+name+".git", "main", false)
	require.NoError(t, err)
	_, err = ts.Repo.DB.ExecContext(ctx, "UPDATE environments SET notification_webhook_url = $1 WHERE id = $2", notifyURL, env.ID)
	require.NoError(t, err)

	srv, err := ts.Repo.CreateServer(ctx, name, env.ID)
	require.NoError(t, err)

	plainToken, err := token.GenerateToken()
	require.NoError(t, err)
	agentToken, err := ts.Repo.CreateAgentToken(ctx, token.HashToken(plainToken), srv.ID, name, nil, nil)
	require.NoError(t, err)

	require.NoError(t, ts.Repo.CreateUser(ctx, name, "a-long-password-123", models.RoleViewer))
	user, err := ts.Repo.GetUser(ctx, name)
	require.NoError(t, err)

	event := &models.RollbackEvent{
		EnvironmentID: env.ID,
		FromCommit:    "aaaaaaaa",
		ToCommit:      "bbbbbbbb",
		InitiatedBy:   "route-test",
		Status:        "completed",
		CreatedAt:     time.Now(),
	}
	require.NoError(t, ts.Repo.CreateRollbackEvent(ctx, event))

	return routeFixture{
		name:       name,
		envID:      env.ID,
		serverID:   srv.ID,
		tokenID:    agentToken.ID,
		agentToken: plainToken,
		userID:     user.ID,
		rollbackID: event.ID,
	}
}

func (f routeFixture) path(route string) string {
	id := strconv.FormatInt(f.envID, 10)
	if strings.HasPrefix(route, "/api/v1/rollbacks/") {
		id = strconv.FormatInt(f.rollbackID, 10)
	}
	return strings.NewReplacer(
		"{serverID}", f.serverID,
		"{environmentID}", strconv.FormatInt(f.envID, 10),
		"{tokenID}", strconv.Itoa(f.tokenID),
		"{userID}", strconv.Itoa(f.userID),
		"{agentToken}", f.agentToken,
		"{id}", id,
	).Replace(route)
}

func doRequest(t *testing.T, ts *testServer, method, path, body, bearer string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, ts.Server.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := ts.Server.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(respBody)
}

// loginForServer logs in the way legacy agents do, which returns a token scoped
// to the server's environment.
func loginForServer(t *testing.T, ts *testServer, username, serverID string) string {
	t.Helper()
	status, body := doRequest(t, ts, "POST", "/api/v1/auth/login",
		fmt.Sprintf(`{"username":%q,"password":"password123","server_id":%q}`, username, serverID), "")
	require.Equal(t, http.StatusOK, status, body)
	var resp server.LoginResponse
	require.NoError(t, json.Unmarshal([]byte(body), &resp))
	claims, err := ts.API.Auth.ValidateToken(resp.AccessToken)
	require.NoError(t, err)
	require.NotNil(t, claims.EnvironmentID, "expected an environment-scoped token")
	return resp.AccessToken
}

func TestManagementRoutesTableCoversEveryRoute(t *testing.T) {
	ts := setupTestServer(t)
	defer ts.Cleanup()

	inTable := make(map[string]bool)
	for _, rt := range managementRoutes {
		path, _, _ := strings.Cut(rt.route, "?")
		inTable[rt.method+" "+path] = true
	}

	err := chi.Walk(ts.Router, func(method, route string, handler http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		key := method + " " + route
		if strings.HasPrefix(route, "/api/v1/") && !otherRoutes[key] {
			assert.True(t, inTable[key], "route %s is missing from managementRoutes", key)
		}
		return nil
	})
	require.NoError(t, err)
}

func TestManagementRoutesEnforceRoles(t *testing.T) {
	ts := setupTestServer(t)
	defer ts.Cleanup()

	notify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer notify.Close()

	scoped := newRouteFixture(t, ts, notify.URL)
	scopedTokens := map[string]string{
		"environment-scoped admin": loginForServer(t, ts, ts.Users["admin"].Username, scoped.serverID),
		"environment-scoped user":  loginForServer(t, ts, ts.Users["user"].Username, scoped.serverID),
	}

	for _, rt := range managementRoutes {
		t.Run(rt.method+" "+rt.route, func(t *testing.T) {
			for _, role := range []string{models.RoleAdmin, models.RoleUser, models.RoleViewer} {
				f := newRouteFixture(t, ts, notify.URL)
				body := ""
				if rt.body != nil {
					body = rt.body(f)
				}
				status, respBody := doRequest(t, ts, rt.method, f.path(rt.route), body, ts.Tokens[role])
				if slices.Contains(rt.roles, role) {
					assert.True(t, status >= 200 && status < 300, "%s: expected 2xx, got %d: %s", role, status, respBody)
				} else {
					assert.Equal(t, http.StatusForbidden, status, "%s: %s", role, respBody)
				}
			}

			for name, bearer := range scopedTokens {
				body := ""
				if rt.body != nil {
					body = rt.body(scoped)
				}
				status, respBody := doRequest(t, ts, rt.method, scoped.path(rt.route), body, bearer)
				assert.Equal(t, http.StatusForbidden, status, "%s: %s", name, respBody)
			}
		})
	}
}

func TestEnvironmentScopedTokenRoutes(t *testing.T) {
	ts := setupTestServer(t)
	defer ts.Cleanup()

	inEnv := newRouteFixture(t, ts, "")
	otherEnv := newRouteFixture(t, ts, "")
	scopedToken := loginForServer(t, ts, ts.Users["user"].Username, inEnv.serverID)
	statusBody := `{"commit_hash":"abc1234","is_drifted":false,"status":"running"}`

	t.Run("auth/me accepts an environment-scoped token", func(t *testing.T) {
		status, body := doRequest(t, ts, "GET", "/api/v1/auth/me", "", scopedToken)
		assert.Equal(t, http.StatusOK, status, body)
	})

	t.Run("status update for a server in the token's environment", func(t *testing.T) {
		status, body := doRequest(t, ts, "PUT", "/api/v1/servers/"+inEnv.serverID+"/status", statusBody, scopedToken)
		assert.Equal(t, http.StatusOK, status, body)
	})

	t.Run("status update for a server in another environment", func(t *testing.T) {
		status, body := doRequest(t, ts, "PUT", "/api/v1/servers/"+otherEnv.serverID+"/status", statusBody, scopedToken)
		assert.Equal(t, http.StatusForbidden, status, body)
	})

	for role, want := range map[string]int{
		models.RoleAdmin:  http.StatusOK,
		models.RoleUser:   http.StatusOK,
		models.RoleViewer: http.StatusForbidden,
	} {
		t.Run("status update with "+role+" token", func(t *testing.T) {
			status, body := doRequest(t, ts, "PUT", "/api/v1/servers/"+otherEnv.serverID+"/status", statusBody, ts.Tokens[role])
			assert.Equal(t, want, status, body)
		})
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFetchServerInfoSendsCredentials(t *testing.T) {
	tests := []struct {
		name              string
		agentToken        string
		username          string
		password          string
		rejectAgentTokens bool // like servers without credential checks on this route
		requireAuth       bool
		wantHeaders       []string
		wantErr           bool
	}{
		{name: "agent token", agentToken: "pbt_abc", wantHeaders: []string{"Bearer pbt_abc"}},
		{name: "username and password", username: "agent", password: "secret", wantHeaders: []string{"Bearer jwt-for-srv-1"}},
		{name: "server that rejects agent tokens", agentToken: "pbt_abc", rejectAgentTokens: true, wantHeaders: []string{"Bearer pbt_abc", ""}},
		{name: "no credentials", wantHeaders: []string{""}},
		{name: "no credentials when the server requires them", requireAuth: true, wantHeaders: []string{""}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotHeaders []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/auth/login":
					var body map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					if body["username"] != "agent" || body["password"] != "secret" || body["server_id"] != "srv-1" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "jwt-for-srv-1"})
				case "/api/v1/serverinfo/srv-1":
					auth := r.Header.Get("Authorization")
					gotHeaders = append(gotHeaders, auth)
					if (tt.rejectAgentTokens && strings.HasPrefix(auth, "Bearer pbt_")) || (tt.requireAuth && auth == "") {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					_ = json.NewEncoder(w).Encode(ServerInfo{GitRepoURL: "https://example.com/repo.git", GitBranch: "main", ConfigPath: "config.yaml", AutoReconcile: true})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			info, err := fetchServerInfo(srv.Client(), srv.URL, "srv-1", tt.agentToken, tt.username, tt.password)

			assert.Equal(t, tt.wantHeaders, gotHeaders)
			if tt.wantErr {
				assert.ErrorContains(t, err, "status code 401")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, ServerInfo{GitRepoURL: "https://example.com/repo.git", GitBranch: "main", ConfigPath: "config.yaml", AutoReconcile: true}, info)
		})
	}
}

func TestVersionString(t *testing.T) {
	t.Run("returns correct format with default values", func(t *testing.T) {
		result := VersionString()

		assert.Contains(t, result, "pullbase-agent version")
		assert.Contains(t, result, Version)
		assert.Contains(t, result, GitCommit)
		assert.Contains(t, result, BuildTime)
	})

	t.Run("includes all version components", func(t *testing.T) {
		originalVersion := Version
		originalCommit := GitCommit
		originalBuildTime := BuildTime
		defer func() {
			Version = originalVersion
			GitCommit = originalCommit
			BuildTime = originalBuildTime
		}()

		Version = "v1.2.3"
		GitCommit = "abc123"
		BuildTime = "2025-01-01T00:00:00Z"

		result := VersionString()

		assert.Equal(t, "pullbase-agent version v1.2.3 (commit: abc123, built: 2025-01-01T00:00:00Z)", result)
	})

	t.Run("format matches expected pattern", func(t *testing.T) {
		result := VersionString()

		assert.True(t, strings.HasPrefix(result, "pullbase-agent version "))
		assert.Contains(t, result, "(commit: ")
		assert.Contains(t, result, ", built: ")
		assert.True(t, strings.HasSuffix(result, ")"))
	})
}

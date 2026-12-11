//go:build integration
// +build integration

package gitmonitor

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/pullbase/pullbase/server/pkg/logging"
	"github.com/pullbase/pullbase/server/pkg/models"
	"github.com/pullbase/pullbase/server/pkg/rollback"
	"github.com/pullbase/pullbase/server/pkg/testutil"
	"github.com/stretchr/testify/require"
)

func setupTestDatabase(t *testing.T) *testutil.TestDB {
	t.Helper()
	return testutil.SetupTestDB(t)
}

// MockServerRepository implements ServerRepository for testing
type MockServerRepository struct{}

func (m *MockServerRepository) GetServersByEnvironment(ctx context.Context, environmentID int64) ([]models.Server, error) {
	return []models.Server{}, nil
}

func (m *MockServerRepository) UpdateTargetCommitHash(ctx context.Context, serverName, commitHash string) error {
	return nil
}

type stubInstallationTokenProvider struct {
	token string
	err   error
}

func (s *stubInstallationTokenProvider) GetInstallationToken(ctx context.Context, installationID int64) (string, time.Time, error) {
	if s.err != nil {
		return "", time.Time{}, s.err
	}
	return s.token, time.Now().Add(time.Hour), nil
}

func TestEnvironmentMonitor_AddEnvironment(t *testing.T) {
	tdb := setupTestDatabase(t)
	ctx := tdb.Context()

	// Test database connection
	tdb.WaitForDBConnection()

	logger := logging.NewLogger(logging.Options{Format: "text", Output: io.Discard})

	encryptionKey := make([]byte, 32)
	for i := range encryptionKey {
		encryptionKey[i] = byte(i)
	}

	repo := tdb.EnvironmentRepository()
	mockServerRepo := &MockServerRepository{}
	router := NewWebhookRouter(logger, nil)
	webhookManager := NewWebhookManager(router, logger, repo)
	monitor := NewEnvironmentMonitor(webhookManager, logger, encryptionKey, repo, mockServerRepo, &stubInstallationTokenProvider{token: "dummy-token"})

	monitor.RegisterProvider(ProviderGitHub, NewGitHubProvider())

	env := &Environment{
		Name:           "test-env",
		RepoURL:        "https://github.com/testuser/testrepo",
		Provider:       ProviderGitHub,
		InstallationID: 1234,
		WebhookURL:     "https://example.com/webhooks/github",
		Status:         string(StatusPending),
	}

	err := monitor.AddEnvironment(ctx, env)

	// This will fail because we can't register webhooks without real credentials
	// but we can verify the environment was saved to database
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to register webhook")

	// Verify environment was saved to database
	savedEnv, err := repo.GetEnvironment(ctx, env.ID)
	require.NoError(t, err)
	require.NotNil(t, savedEnv)
	require.Equal(t, "test-env", savedEnv.Name)
	require.Equal(t, "https://github.com/testuser/testrepo", savedEnv.RepoURL)
	require.Equal(t, ProviderGitHub, savedEnv.Provider)
	require.Equal(t, int64(1234), savedEnv.InstallationID)
	require.NotEmpty(t, savedEnv.WebhookSecret)
}

func TestEnvironmentMonitor_Encryption(t *testing.T) {
	tdb := setupTestDatabase(t)

	// Test database connection
	tdb.WaitForDBConnection()

	encryptionKey := make([]byte, 32)
	for i := range encryptionKey {
		encryptionKey[i] = byte(i)
	}

	logger := logging.NewLogger(logging.Options{Format: "text", Output: io.Discard})
	repo := tdb.EnvironmentRepository()
	router := NewWebhookRouter(logger, nil)
	webhookManager := NewWebhookManager(router, logger, repo)
	mockServerRepo := &MockServerRepository{}

	monitor := NewEnvironmentMonitor(webhookManager, logger, encryptionKey, repo, mockServerRepo, &stubInstallationTokenProvider{token: "dummy-token"})

	originalSecret := "test-secret-123"

	encrypted, err := monitor.encryptSecret(originalSecret)
	require.NoError(t, err)
	require.NotEqual(t, originalSecret, encrypted)

	decrypted, err := monitor.decryptSecret(encrypted)
	require.NoError(t, err)
	require.Equal(t, originalSecret, decrypted)
}

func TestEnvironmentMonitor_GetEnvironmentByRepoURL(t *testing.T) {
	tdb := setupTestDatabase(t)
	ctx := tdb.Context()

	// Test database connection
	tdb.WaitForDBConnection()

	repo := tdb.EnvironmentRepository()

	encryptionKey := make([]byte, 32)
	for i := range encryptionKey {
		encryptionKey[i] = byte(i)
	}

	env := &Environment{
		Name:           "test-env",
		RepoURL:        "https://github.com/testuser/testrepo",
		Branch:         "main",
		DeployPath:     "config.yaml",
		Provider:       ProviderGitHub,
		InstallationID: 5678,
		WebhookSecret:  "test-secret",
		WebhookURL:     "https://example.com/webhooks/github",
		Status:         string(StatusPending),
	}

	// Save environment directly to database
	err := repo.CreateEnvironment(ctx, env)
	require.NoError(t, err)

	// Test lookup by repository URL and branch
	foundEnv, err := repo.GetEnvironmentByRepoURLAndBranch(ctx, "https://github.com/testuser/testrepo", "main")
	require.NoError(t, err)
	require.NotNil(t, foundEnv)
	require.Equal(t, env.Name, foundEnv.Name)
	require.Equal(t, env.RepoURL, foundEnv.RepoURL)

	// Test lookup for non-existent branch
	notFoundEnv, err := repo.GetEnvironmentByRepoURLAndBranch(ctx, "https://github.com/testuser/testrepo", "develop")
	require.NoError(t, err)
	require.Nil(t, notFoundEnv)

	// Test lookup for non-existent repository
	notFoundEnv, err = repo.GetEnvironmentByRepoURLAndBranch(ctx, "https://github.com/nonexistent/repo", "main")
	require.NoError(t, err)
	require.Nil(t, notFoundEnv)
}

func TestGitHubProvider_ParseRepoURL(t *testing.T) {
	provider := NewGitHubProvider()

	testCases := []struct {
		name     string
		repoURL  string
		expected struct {
			owner string
			repo  string
		}
		shouldErr bool
	}{
		{
			name:    "HTTPS URL",
			repoURL: "https://github.com/testuser/testrepo",
			expected: struct {
				owner string
				repo  string
			}{
				owner: "testuser",
				repo:  "testrepo",
			},
			shouldErr: false,
		},
		{
			name:    "HTTPS URL with .git",
			repoURL: "https://github.com/testuser/testrepo.git",
			expected: struct {
				owner string
				repo  string
			}{
				owner: "testuser",
				repo:  "testrepo",
			},
			shouldErr: false,
		},
		{
			name:    "SSH URL",
			repoURL: "git@github.com:testuser/testrepo.git",
			expected: struct {
				owner string
				repo  string
			}{
				owner: "testuser",
				repo:  "testrepo",
			},
			shouldErr: false,
		},
		{
			name:      "Invalid URL",
			repoURL:   "invalid-url",
			shouldErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			owner, repo, err := provider.parseRepoURL(tc.repoURL)

			if tc.shouldErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.expected.owner, owner)
			require.Equal(t, tc.expected.repo, repo)
		})
	}
}

func TestWebhookStatus_UpdateStatus(t *testing.T) {
	tdb := setupTestDatabase(t)

	// Test database connection
	tdb.WaitForDBConnection()

	logger := logging.NewLogger(logging.Options{Format: "text", Output: io.Discard})
	repo := tdb.EnvironmentRepository()
	router := NewWebhookRouter(logger, nil)
	webhookManager := NewWebhookManager(router, logger, repo)

	webhookManager.updateStatus(1, ProviderGitHub, "active", "")

	status, exists := webhookManager.GetStatus(1)
	require.True(t, exists)
	require.Equal(t, "active", status.Status)
	require.Equal(t, int64(1), status.EnvironmentID)
}

func TestEnvironmentMonitor_WebhookRollbackIntegration(t *testing.T) {
	tdb := setupTestDatabase(t)
	ctx := tdb.Context()

	logger := logging.NewLogger(logging.Options{Format: "text", Output: io.Discard})

	encryptionKey := make([]byte, 32)
	for i := range encryptionKey {
		encryptionKey[i] = byte(i)
	}

	repo := tdb.EnvironmentRepository()
	mockServerRepo := &MockServerRepository{}
	router := NewWebhookRouter(logger, nil)
	webhookManager := NewWebhookManager(router, logger, repo)
	monitor := NewEnvironmentMonitor(webhookManager, logger, encryptionKey, repo, mockServerRepo, &stubInstallationTokenProvider{token: "dummy-token"})

	// Create a mock rollback service
	mockRollbackService := &MockRollbackService{
		rollbackRequests: make(chan *rollback.RollbackRequest, 1),
	}
	monitor.SetRollbackService(mockRollbackService)

	// Add an environment
	env := &Environment{
		Name:           "test-env",
		RepoURL:        "https://github.com/testuser/testrepo",
		Branch:         "main",
		DeployPath:     "config.yaml",
		Provider:       ProviderGitHub,
		InstallationID: 91011,
		WebhookSecret:  "test-secret",
		WebhookURL:     "https://example.com/webhooks/github",
		Status:         string(StatusPending),
		DeployedCommit: stringPtr("abc123"),
	}

	// Save environment directly to database to avoid webhook registration
	err := repo.CreateEnvironment(ctx, env)
	require.NoError(t, err)

	savedEnv, err := repo.GetEnvironmentByRepoURLAndBranch(ctx, env.RepoURL, env.Branch)
	require.NoError(t, err)
	require.NotNil(t, savedEnv)

	savedEnv.DeployedCommit = stringPtr("abc123")
	err = repo.UpdateEnvironment(ctx, savedEnv)
	require.NoError(t, err)

	monitor.environments[savedEnv.ID] = savedEnv

	// Create a webhook event with rollback trigger
	event := &WebhookEvent{
		Provider:   ProviderGitHub,
		EventType:  "push",
		Repository: "https://github.com/testuser/testrepo",
		Branch:     "main",
		CommitHash: "def456",
		CommitMsg:  "feat: new feature [ROLLBACK]",
		Author:     "testuser",
		Timestamp:  time.Now(),
	}

	// Process the webhook event
	err = monitor.HandleWebhookEvent(ctx, event)
	require.NoError(t, err)

	// Wait for rollback request to be made
	select {
	case rollbackReq := <-mockRollbackService.rollbackRequests:
		require.Equal(t, savedEnv.ID, rollbackReq.EnvironmentID)
		require.Equal(t, "abc123", rollbackReq.ToCommit)
		require.Equal(t, "webhook-system", rollbackReq.InitiatedBy)
		require.Contains(t, rollbackReq.Reason, "Auto-rollback triggered by commit def456")
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for rollback request")
	}
}

// TestEnvironmentMonitor_AutoRollbackPropagatesToServers runs an auto-rollback end to end: It checks that 
// a push whose commit message contains a rollback trigger goes through the real rollback service, and every
// server in the environment ends up targeting the previous commit again, not just the environment.
func TestEnvironmentMonitor_AutoRollbackPropagatesToServers(t *testing.T) {
	tdb := setupTestDatabase(t)
	ctx := tdb.Context()

	logger := logging.NewLogger(logging.Options{Format: "text", Output: io.Discard})

	encryptionKey := make([]byte, 32)
	for i := range encryptionKey {
		encryptionKey[i] = byte(i)
	}

	envRepo := tdb.EnvironmentRepository()
	mainRepo := tdb.Repository()
	router := NewWebhookRouter(logger, nil)
	webhookManager := NewWebhookManager(router, logger, envRepo)
	// The real repository, so the push updates real servers' target commits
	monitor := NewEnvironmentMonitor(webhookManager, logger, encryptionKey, envRepo, mainRepo, &stubInstallationTokenProvider{token: "dummy-token"})

	// The real rollback service; only the GitHub commit check is stubbed out
	monitor.SetRollbackService(rollback.NewService(mainRepo, &stubRollbackGitMonitor{}, logger))

	const previousCommit = "abc123"
	const triggerCommit = "def456"

	env := &Environment{
		Name:           "auto-rollback-env",
		RepoURL:        "https://github.com/testuser/auto-rollback-repo",
		Branch:         "main",
		DeployPath:     "config.yaml",
		Provider:       ProviderGitHub,
		InstallationID: 91012,
		WebhookSecret:  "test-secret",
		WebhookURL:     "https://example.com/webhooks/github",
		Status:         string(StatusActive),
	}
	require.NoError(t, envRepo.CreateEnvironment(ctx, env))

	// The environment starts deployed at previousCommit, so the push below has a commit to roll back to
	env.DeployedCommit = stringPtr(previousCommit)
	require.NoError(t, envRepo.UpdateEnvironment(ctx, env))

	server1 := tdb.CreateTestServer("auto-rollback-server-1", env.ID)
	server2 := tdb.CreateTestServer("auto-rollback-server-2", env.ID)
	t.Log(server1.TargetCommitHash)
	t.Log(server2.TargetCommitHash)

	// A push whose message contains a rollback trigger
	event := &WebhookEvent{
		Provider:   ProviderGitHub,
		EventType:  "push",
		Repository: env.RepoURL,
		Branch:     env.Branch,
		CommitHash: triggerCommit,
		CommitMsg:  "feat: new feature [ROLLBACK]",
		Author:     "testuser",
		Timestamp:  time.Now(),
	}
	require.NoError(t, monitor.HandleWebhookEvent(ctx, event))

	// The auto-rollback runs in the background; wait until it has finished
	var rollbackEvent *models.RollbackEvent
	testutil.Poll(t, func() (bool, error) {
		events, err := mainRepo.ListRollbackEvents(ctx, env.ID, 1, 0)
		if err != nil || len(events) == 0 {
			return false, err
		}
		rollbackEvent = events[0]
		return rollbackEvent.Status == "completed" || rollbackEvent.Status == "failed", nil
	}, testutil.PollOptions{Timeout: 10 * time.Second, Interval: 50 * time.Millisecond, Message: "auto-rollback to finish"})

	require.Equal(t, "completed", rollbackEvent.Status, "auto-rollback did not complete")
	require.Equal(t, previousCommit, rollbackEvent.ToCommit)

	// The environment is back on the previous commit
	updatedEnv, err := envRepo.GetEnvironment(ctx, env.ID)
	require.NoError(t, err)
	require.NotNil(t, updatedEnv.DeployedCommit)
	require.Equal(t, previousCommit, *updatedEnv.DeployedCommit)

	// Every server in the environment targets the previous commit again, so agents roll back too
	for _, id := range []string{server1.ID, server2.ID} {
		srv, err := mainRepo.GetServerByID(ctx, id)
		require.NoError(t, err)
		require.NotNil(t, srv)
		require.NotNil(t, srv.TargetCommitHash, "server %s has no target commit after auto-rollback", id)
		require.Equal(t, previousCommit, *srv.TargetCommitHash, "server %s did not roll back", id)
	}
}

// stubRollbackGitMonitor stands in for the GitHub-backed rollback.GitMonitor: every commit exists
// and checking one out always succeeds.
type stubRollbackGitMonitor struct{}

func (s *stubRollbackGitMonitor) CommitExists(ctx context.Context, repoURL, commit string) (bool, error) {
	return true, nil
}

func (s *stubRollbackGitMonitor) CheckoutCommit(ctx context.Context, repoURL, commit string) error {
	return nil
}

// MockRollbackService is a mock implementation for testing
var _ rollback.RollbackService = (*MockRollbackService)(nil)

type MockRollbackService struct {
	rollbackRequests chan *rollback.RollbackRequest
}

func (m *MockRollbackService) InitiateRollback(ctx context.Context, req *rollback.RollbackRequest) (*rollback.RollbackResponse, error) {
	m.rollbackRequests <- req
	return &rollback.RollbackResponse{
		RollbackID: 1,
		Status:     "pending",
		Message:    "Rollback initiated successfully",
	}, nil
}

func (m *MockRollbackService) GetRollbackStatus(ctx context.Context, rollbackID int64) (*models.RollbackEvent, error) {
	return &models.RollbackEvent{
		ID:            rollbackID,
		EnvironmentID: 1,
		FromCommit:    "def456",
		ToCommit:      "abc123",
		Status:        "completed",
		InitiatedBy:   "webhook-system",
		Reason:        "Auto-rollback triggered",
		CreatedAt:     time.Now(),
	}, nil
}

func (m *MockRollbackService) ListRollbacks(ctx context.Context, environmentID int64, limit, offset int) ([]*models.RollbackEvent, error) {
	return []*models.RollbackEvent{}, nil
}

func (m *MockRollbackService) GetAvailableCommits(ctx context.Context, environmentID int64, limit int) ([]*models.CommitInfo, error) {
	return []*models.CommitInfo{}, nil
}

func (m *MockRollbackService) ValidateRollbackRequest(ctx context.Context, req *rollback.RollbackRequest) error {
	return nil
}

// Helper function to create string pointer
func stringPtr(s string) *string {
	return &s
}

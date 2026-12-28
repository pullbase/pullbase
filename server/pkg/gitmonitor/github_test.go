package gitmonitor

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

// signGitHub builds an X-Hub-Signature-256 header value the way GitHub does.
func signGitHub(payload []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestGitHubProvider_ValidateSignature(t *testing.T) {
	provider := NewGitHubProvider()

	const secret = "webhook-secret-value"
	payload := []byte(`{"ref":"refs/heads/main","after":"abc123"}`)
	valid := signGitHub(payload, secret)

	// Same length as a valid signature, differing only in the final hex digit,
	// so a length check alone can't reject it.
	lastByteFlipped := valid[:len(valid)-1] + "0"
	if lastByteFlipped == valid {
		lastByteFlipped = valid[:len(valid)-1] + "1"
	}

	testCases := []struct {
		name      string
		payload   []byte
		signature string
		secret    string
		wantErr   bool
	}{
		{
			name:      "valid signature",
			payload:   payload,
			signature: valid,
			secret:    secret,
		},
		{
			// Test vector from GitHub's "Validating webhook deliveries" docs; guards
			// against the test helper (signGithub) and the implementation sharing the same bug.
			name:      "GitHub documented test vector",
			payload:   []byte("Hello, World!"),
			signature: "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17",
			secret:    "It's a Secret to Everybody",
		},
		{
			name:      "signed with a different secret",
			payload:   payload,
			signature: signGitHub(payload, "some-other-secret"),
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "payload tampered after signing",
			payload:   []byte(`{"ref":"refs/heads/main","after":"evil999"}`),
			signature: valid,
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "last hex digit wrong",
			payload:   payload,
			signature: lastByteFlipped,
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "truncated signature",
			payload:   payload,
			signature: valid[:len(valid)-8],
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "missing sha256= prefix",
			payload:   payload,
			signature: valid[len("sha256="):],
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "legacy sha1= prefix",
			payload:   payload,
			signature: "sha1=" + valid[len("sha256="):],
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "prefix only",
			payload:   payload,
			signature: "sha256=",
			secret:    secret,
			wantErr:   true,
		},
		{
			name:      "empty signature",
			payload:   payload,
			signature: "",
			secret:    secret,
			wantErr:   true,
		},
		{
			// A correct HMAC made with an empty key must still be rejected.
			name:      "empty secret",
			payload:   payload,
			signature: signGitHub(payload, ""),
			secret:    "",
			wantErr:   true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := provider.ValidateSignature(tc.payload, tc.signature, tc.secret)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestGitcodeLoginRequiresRedirectURI(t *testing.T) {
	t.Setenv("GITCODE_CLIENT_ID", "test-client")
	t.Setenv("GITCODE_CLIENT_SECRET", "test-secret")
	reachedGitcode := false
	h := newTestHandler(Config{})
	h.googleOAuthHTTPClient = &http.Client{Transport: googleRoundTripper(func(*http.Request) (*http.Response, error) {
		reachedGitcode = true
		return nil, errors.New("unexpected request")
	})}
	req := httptest.NewRequest(http.MethodPost, "/auth/gitcode", strings.NewReader(`{"code":"test-code"}`))
	var got struct {
		Error string `json:"error"`
	}

	testutil.Call(t, h.GitcodeLogin, req).Want(http.StatusBadRequest).JSON(&got)

	if got.Error == "" {
		t.Fatal("want an error message alongside the 400")
	}
	if reachedGitcode {
		t.Fatal("a request without redirect_uri must be rejected before GitCode is called")
	}
}

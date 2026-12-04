package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type zenRoundTrip func(*http.Request) (*http.Response, error)

func (f zenRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestZenSetupRequestGuards(t *testing.T) {
	z := newZenSetup()
	h := z.wrap(http.NotFoundHandler(), "fixture")
	for _, x := range []struct {
		host, origin, token, body string
		want                      int
	}{
		{"test.invalid", origin, "fixture", `{"action":"download","consent":true}`, 403},
		{host, "http://test.invalid", "fixture", `{"action":"download","consent":true}`, 403},
		{host, origin, "wrong", `{"action":"download","consent":true}`, 403},
		{host, origin, "fixture", `{"action":"download","consent":false}`, 400},
		{host, origin, "fixture", `{"action":"pull-arbitrary-model","consent":true}`, 400},
	} {
		req := httptest.NewRequest("POST", "/api/zen/setup", strings.NewReader(x.body))
		req.Host = x.host
		req.Header.Set("Origin", x.origin)
		req.Header.Set("X-QuizRank-Token", x.token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != x.want {
			t.Fatalf("got %d want %d", w.Code, x.want)
		}
		if z.snapshot().Busy {
			t.Fatal("unapproved setup started")
		}
	}
}

func TestZenModelReuseAndInference(t *testing.T) {
	prior := ollamaClient
	t.Cleanup(func() { ollamaClient = prior })
	sawChat := false
	ollamaClient = &http.Client{Transport: zenRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "127.0.0.1:11434" {
			t.Fatal("remote inference request")
		}
		var body string
		switch r.URL.Path {
		case "/api/tags":
			body = `{"models":[{"name":"qwen3:0.6b","digest":"` + recommendedDigest + `"}]}`
		case "/api/chat":
			sawChat = true
			body = `{"message":{"content":"4"}}`
		default:
			t.Fatalf("installed model should never be downloaded again: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	z := newZenSetup()
	if err := z.modelAndTest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !sawChat || z.snapshot().Stage != "ready" {
		t.Fatal("readiness not gated by inference")
	}
}

func TestInstallerRejectsTampering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "OllamaSetup.exe")
	if err := os.WriteFile(path, []byte("tampered fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if verifyInstaller(path) {
		t.Fatal("unverified installer accepted")
	}
	if err := installerClient.CheckRedirect(httptest.NewRequest("GET", "https://github.com.example.invalid/file", nil), nil); err == nil {
		t.Fatal("untrusted download host accepted")
	}
}

func TestModelPullProgress(t *testing.T) {
	prior := ollamaClient
	t.Cleanup(func() { ollamaClient = prior })
	ollamaClient = &http.Client{Transport: zenRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != ollamaOrigin+"/api/pull" || r.Method != http.MethodPost {
			t.Fatalf("unexpected pull endpoint: %v", r.URL)
		}
		payload, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(payload), recommendedModel) {
			t.Fatal("unexpected model pull payload")
		}
		events := "{\"status\":\"pulling layer\",\"total\":522640096,\"completed\":261320048}\n{\"status\":\"success\"}\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(events))}, nil
	})}
	z := newZenSetup()
	if err := z.pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	if state := z.snapshot(); state.Done != modelBytes/2 || state.Total != modelBytes {
		t.Fatalf("incorrect byte progress: %+v", state)
	}
}

func TestLivePinnedInstallerDownload(t *testing.T) {
	dir := os.Getenv("QUIZRANK_TEST_INSTALLER_HOME")
	if dir == "" {
		t.Skip("set QUIZRANK_TEST_INSTALLER_HOME to a dedicated workspace cache for the official download")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("workspace cache must be absolute")
	}
	z := &zenSetup{cacheDir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 44*time.Minute)
	defer cancel()
	if err := z.download(ctx); err != nil {
		t.Fatal(err)
	}
	if z.snapshot().Stage != "downloaded" || !verifyInstaller(z.installerPath()) {
		t.Fatal("download did not pass SHA-256 verification")
	}
}

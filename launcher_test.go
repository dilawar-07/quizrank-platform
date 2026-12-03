package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type testOllama func(*http.Request) (*http.Response, error)

func (f testOllama) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }
func fakeResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestStudentLaunchSurface(t *testing.T) {
	app := handler([]byte("student"), []byte("client"), "test-token")
	for _, test := range []struct {
		method, path, host, requestOrigin, token string
		status                                   int
	}{
		{"GET", "/?code=short-lived", host, "", "", 200},
		{"GET", "/quizrank-cloud.js", host, "", "", 200},
		{"GET", "/admin.html", host, "", "", 404},
		{"GET", "/api/admin/models", host, "", "", 404},
		{"GET", "/api/zen/status", "example.invalid", "", "test-token", 403},
		{"GET", "/api/zen/status", host, "", "", 403},
		{"POST", "/api/zen", host, "http://example.invalid", "test-token", 403},
	} {
		request := httptest.NewRequest(test.method, test.path, nil)
		request.Host = test.host
		request.Header.Set("Origin", test.requestOrigin)
		request.Header.Set("X-QuizRank-Token", test.token)
		reply := httptest.NewRecorder()
		app.ServeHTTP(reply, request)
		if reply.Code != test.status {
			t.Errorf("%s %s: got %d want %d", test.method, test.path, reply.Code, test.status)
		}
		if reply.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Error("missing referrer restriction")
		}
	}
}

func TestLocalModelFilteringAndErrors(t *testing.T) {
	original := ollamaClient
	t.Cleanup(func() { ollamaClient = original })
	chatRequests := 0
	ollamaClient = &http.Client{Transport: testOllama(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "127.0.0.1:11434" {
			t.Fatalf("unexpected Ollama address %s", r.URL.Host)
		}
		if r.URL.Path == "/api/tags" {
			return fakeResponse(200, `{"models":[{"name":"model-local"},{"name":"test:cloud"},{"name":"alias","remote_host":"remote"}]}`), nil
		}
		chatRequests++
		return fakeResponse(500, `{"error":"model requires more system memory"}`), nil
	})}
	models, err := localModels(context.Background())
	if err != nil || len(models) != 1 || models[0] != "model-local" {
		t.Fatalf("incorrect local models %v %v", models, err)
	}
	for _, test := range []struct{ model, message string }{
		{"test:cloud", "not installed locally"},
		{"model-local", "could not fit in memory"},
	} {
		request := httptest.NewRequest("POST", "/api/zen", strings.NewReader(`{"message":"test","model":"`+test.model+`"}`))
		request.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		sendZen(reply, request)
		if reply.Code != 503 || !strings.Contains(reply.Body.String(), test.message) {
			t.Fatalf("model %s: %d %s", test.model, reply.Code, reply.Body.String())
		}
	}
	if chatRequests != 1 {
		t.Fatalf("unexpected chat requests: %d", chatRequests)
	}
}

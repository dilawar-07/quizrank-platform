// QuizRank's student-only Windows launcher.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const host = "127.0.0.1:17384"
const origin = "http://" + host
const defaultModel = "qwen3:0.6b"
const ollamaOrigin = "http://127.0.0.1:11434"

var inferenceSlot = make(chan struct{}, 1)
var ollamaClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil},
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

type ollamaError struct {
	status int
	detail string
}

func (e *ollamaError) Error() string { return fmt.Sprintf("Ollama status %d", e.status) }

func response(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, message string) {
	response(w, status, map[string]string{"error": message})
}
func ollama(ctx context.Context, path string, payload any, dest any) error {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		method = http.MethodPost
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, ollamaOrigin+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := ollamaClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&failure)
		return &ollamaError{status: res.StatusCode, detail: failure.Error}
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2000000)).Decode(dest)
}

func localModels(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var tags struct {
		Models []struct {
			Name        string `json:"name"`
			RemoteModel string `json:"remote_model"`
			RemoteHost  string `json:"remote_host"`
		} `json:"models"`
	}
	if err := ollama(ctx, "/api/tags", nil, &tags); err != nil {
		return nil, err
	}
	models := make([]string, 0, len(tags.Models))
	for _, entry := range tags.Models {
		if entry.Name != "" && len(entry.Name) <= 200 && entry.RemoteModel == "" && entry.RemoteHost == "" && !strings.Contains(strings.ToLower(entry.Name), ":cloud") {
			models = append(models, entry.Name)
		}
	}
	slices.Sort(models)
	return slices.Compact(models), nil
}

type zenRequest struct {
	Message string `json:"message"`
	Model   string `json:"model"`
	Context *struct {
		Prompt      string `json:"prompt"`
		Options     any    `json:"options"`
		Submitted   bool   `json:"submitted"`
		Explanation string `json:"explanation"`
	} `json:"context"`
}

func clampText(value string, max int) string {
	runes := []rune(value)
	if len(runes) > max {
		return string(runes[:max])
	}
	return value
}

func sendZen(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		fail(w, 400, "JSON required.")
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	var input zenRequest
	if decoder.Decode(&input) != nil || strings.TrimSpace(input.Message) == "" || len([]rune(input.Message)) > 1200 || decoder.Decode(new(any)) != io.EOF {
		fail(w, 400, "Enter a question of up to 1200 characters.")
		return
	}
	select {
	case inferenceSlot <- struct{}{}:
		defer func() { <-inferenceSlot }()
	default:
		fail(w, 429, "Zen is busy. Try again shortly.")
		return
	}
	models, err := localModels(r.Context())
	if err != nil {
		fail(w, 503, "Could not connect to Ollama. Start Ollama on this computer and retry.")
		return
	}
	model := input.Model
	if model == "" {
		model = defaultModel
	}
	if !slices.Contains(models, model) {
		fail(w, 503, "This model is not installed locally. Choose an installed model or install one in Ollama.")
		return
	}

	message := input.Message
	if c := input.Context; c != nil {
		message += "\nPractice question: " + clampText(c.Prompt, 2000) + "\nOptions: " + clampText(fmt.Sprint(c.Options), 1000)
		if c.Submitted {
			message += "\nExplanation: " + clampText(c.Explanation, 2000)
		} else {
			message += "\nGive a conceptual hint without revealing the answer."
		}
	}
	system := "You are Zen, a computer science study tutor. Explain clearly, acknowledge uncertainty, keep responses age appropriate, and give hints for unfinished practice. Do not claim to evaluate official exams."
	payload := map[string]any{"model": model, "messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": message}},
		"stream": false, "options": map[string]int{"num_predict": 512, "num_ctx": 2048}}
	if strings.HasPrefix(strings.ToLower(model), "qwen3:") {
		payload["think"] = false
	}

	ctx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
	defer cancel()
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := ollama(ctx, "/api/chat", payload, &out); err != nil {
		var apiErr *ollamaError
		if errors.As(err, &apiErr) {
			detail := strings.ToLower(apiErr.detail)
			if strings.Contains(detail, "memory") || strings.Contains(detail, "allocat") {
				fail(w, 503, "The model could not fit in memory. Choose a smaller installed model or close other applications.")
				return
			}
			if apiErr.status == http.StatusBadRequest || apiErr.status == http.StatusNotFound {
				fail(w, 503, "This model could not run a chat request. Choose another installed text model.")
				return
			}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			fail(w, 504, "Ollama timed out. Retry with a smaller installed model.")
			return
		}
		fail(w, 503, "Ollama could not respond. Check that it is running and retry.")
		return
	}
	if strings.TrimSpace(out.Message.Content) == "" {
		fail(w, 502, "Zen returned no answer. Try a shorter question.")
		return
	}
	response(w, 200, map[string]string{"reply": strings.TrimSpace(out.Message.Content), "model": model})
}

func handler(page, cloud []byte, token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		if r.Host != host {
			fail(w, 403, "Invalid host.")
			return
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/quizrank-cloud.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			_, _ = w.Write(cloud)
			return
		}
		isStatus := r.Method == http.MethodGet && r.URL.Path == "/api/zen/status"
		isChat := r.Method == http.MethodPost && r.URL.Path == "/api/zen"
		if !isStatus && !isChat {
			fail(w, 404, "Not found.")
			return
		}
		if (isChat && r.Header.Get("Origin") != origin) || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-QuizRank-Token")), []byte(token)) != 1 {
			fail(w, 403, "Local request authorization failed.")
			return
		}
		if isStatus {
			models, err := localModels(r.Context())
			if err != nil {
				fail(w, 503, "Ollama is not connected. Start it locally and refresh.")
				return
			}
			response(w, 200, map[string]any{"models": models, "default_model": defaultModel})
			return
		}
		sendZen(w, r)
	}
}

func openBrowser() {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", origin+"/")
	case "darwin":
		cmd = exec.Command("open", origin+"/")
	default:
		cmd = exec.Command("xdg-open", origin+"/")
	}
	if err := cmd.Start(); err != nil {
		log.Println("Open the URL manually:", origin)
	}
}
func main() {
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	folder := filepath.Dir(executable)
	page, err := os.ReadFile(filepath.Join(folder, "index.html"))
	if err != nil {
		log.Fatal("Extract the entire QuizRank ZIP before opening QuizRank.exe. index.html is missing.")
	}
	cloud, err := os.ReadFile(filepath.Join(folder, "quizrank-cloud.js"))
	if err != nil {
		log.Fatal("Extract the entire QuizRank ZIP before opening QuizRank.exe. quizrank-cloud.js is missing.")
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		log.Fatal("Could not initialize the local launcher.")
	}
	token := hex.EncodeToString(key)
	page = bytes.ReplaceAll(page, []byte("__QR_LOCAL_TOKEN__"), []byte(token))
	listener, err := net.Listen("tcp", host)
	if err != nil {
		log.Fatal("Cannot start QuizRank on ", host, ". Close any other QuizRank launcher using that port and try again.")
	}
	defer listener.Close()
	log.Println("QuizRank:", origin+"/")
	log.Println("Keep this window open. Offline practice is available. Ollama is optional for Zen.")
	if os.Getenv("QUIZRANK_NO_BROWSER") != "1" {
		go openBrowser()
	}
	server := &http.Server{Handler: newZenSetup().wrap(handler(page, cloud, token), token), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 195 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	log.Fatal(server.Serve(listener))
}

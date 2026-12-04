// Windows Zen Setup keeps all inference and model management on loopback.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const installerVersion = "0.40.19"
const installerURL = "https://github.com/ollama/ollama/releases/download/v" + installerVersion + "/OllamaSetup.exe"
const installerSHA256 = "8b5714e2516809bd8b95d136d42846df2d98b87df514cd5508eb69b5e5f43143"
const installerBytes int64 = 1953925384
const recommendedModel = "qwen3:0.6b"
const modelBytes int64 = 522640096
const recommendedDigest = "7df6b6e09427a769808717c0a93cadc4ae99ed4eb8bf5ca557c90846becea435"
const gib = 1 << 30

var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var memoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
var diskStatus = kernel32.NewProc("GetDiskFreeSpaceExW")
var rtlGetVersion = syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")

func windowsBuild() uint32 {
	var info struct {
		size, major, minor, build, platform uint32
		servicePack                         [128]uint16
	}
	info.size = uint32(unsafe.Sizeof(info))
	if status, _, _ := rtlGetVersion.Call(uintptr(unsafe.Pointer(&info))); status != 0 {
		return 0
	}
	return info.build
}

type memoryInfo struct {
	length, load                                                                 uint32
	total, available, totalPage, availPage, totalVirtual, availVirtual, extended uint64
}

func systemResources(path string) (available, total, disk uint64) {
	m := memoryInfo{length: uint32(unsafe.Sizeof(memoryInfo{}))}
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&m))); ok != 0 {
		available, total = m.available, m.total
	}
	if p, err := syscall.UTF16PtrFromString(path); err == nil {
		diskStatus.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&disk)), 0, 0)
	}
	return
}

type setupState struct {
	Stage       string `json:"stage"`
	Message     string `json:"message"`
	Done        int64  `json:"done"`
	Total       int64  `json:"total"`
	Busy        bool   `json:"busy"`
	Cancellable bool   `json:"cancellable"`
}

type zenSetup struct {
	mu       sync.Mutex
	state    setupState
	cancel   context.CancelFunc
	cacheDir string
}

func newZenSetup() *zenSetup {
	folder, err := os.UserCacheDir()
	if err != nil {
		folder = os.TempDir()
	}
	return &zenSetup{cacheDir: filepath.Join(folder, "QuizRank", "ZenSetup"), state: setupState{Stage: "idle"}}
}

func (z *zenSetup) snapshot() setupState {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.state
}

func (z *zenSetup) update(stage, message string, done, total int64) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.state.Stage = stage
	z.state.Message = message
	z.state.Done = done
	z.state.Total = total
}

func (z *zenSetup) begin(action string) bool {
	z.mu.Lock()
	if z.state.Busy {
		z.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	z.cancel = cancel
	z.state = setupState{Stage: action, Message: "Preparing…", Busy: true, Cancellable: action != "install"}
	z.mu.Unlock()
	go func() {
		var err error
		if build := windowsBuild(); runtime.GOARCH != "amd64" || (build != 0 && build < 19045) {
			err = errors.New("Zen setup requires Windows 10 22H2 or later on a Windows x64 device.")
		} else {
			switch action {
			case "download":
				err = z.download(ctx)
			case "install":
				err = z.install()
			case "model":
				err = z.modelAndTest(ctx)
			}
		}
		z.mu.Lock()
		defer z.mu.Unlock()
		z.state.Busy = false
		z.state.Cancellable = false
		z.cancel = nil
		if ctx.Err() != nil {
			z.state.Stage = "cancelled"
			z.state.Message = "Setup cancelled. You can retry."
		} else if err != nil {
			z.state.Stage = "error"
			z.state.Message = err.Error()
		}
		cancel()
	}()
	return true
}

func (z *zenSetup) cancelJob() {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.cancel != nil && z.state.Cancellable {
		z.cancel()
	}
}

func installedOllama() string {
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Ollama", "ollama.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Ollama", "ollama.exe"),
		filepath.Join(home, "AppData", "Local", "Programs", "Ollama", "ollama.exe"),
	} {
		if filepath.IsAbs(p) {
			if stat, err := os.Stat(p); err == nil && stat.Mode().IsRegular() {
				return p
			}
		}
	}
	return ""
}

func (z *zenSetup) installerPath() string {
	return filepath.Join(z.cacheDir, "OllamaSetup-"+installerVersion+".exe")
}

func bundledInstaller() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	path := filepath.Join(filepath.Dir(exe), "AI", "OllamaSetup.exe")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() == installerBytes {
		return path
	}
	return ""
}

func verifyInstaller(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, installerBytes+1))
	return err == nil && n == installerBytes && hex.EncodeToString(h.Sum(nil)) == installerSHA256
}

var installerClient = &http.Client{
	Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 45 * time.Second},
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		host := r.URL.Hostname()
		if len(via) >= 5 || r.URL.Scheme != "https" || (host != "github.com" && host != "release-assets.githubusercontent.com" && host != "objects.githubusercontent.com") {
			return errors.New("untrusted installer redirect")
		}
		return nil
	},
}

func (z *zenSetup) download(ctx context.Context) error {
	if installedOllama() != "" {
		z.update("installed", "Ollama is already installed.", 0, 0)
		return nil
	}
	home, _ := os.UserHomeDir()
	_, _, homeDisk := systemResources(home)
	if homeDisk > 0 && homeDisk < 5*gib {
		return errors.New("Free at least 5 GB on your user drive for Ollama and the recommended model.")
	}
	if path := bundledInstaller(); path != "" {
		z.update("checking", "Verifying the bundled official installer…", 0, 0)
		if verifyInstaller(path) {
			z.update("downloaded", "Bundled official installer verified. Ready to install.", installerBytes, installerBytes)
			return nil
		}
		return errors.New("The bundled installer failed its SHA-256 check. Re-extract a verified ZIP.")
	}
	if err := os.MkdirAll(z.cacheDir, 0700); err != nil {
		return errors.New("QuizRank could not create its download folder.")
	}
	path := z.installerPath()
	z.update("checking", "Checking for an existing verified download…", 0, 0)
	if verifyInstaller(path) {
		z.update("downloaded", "Official installer verified. Ready to install.", installerBytes, installerBytes)
		return nil
	}
	partial := path + ".partial"
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return errors.New("Could not open the installer download file.")
	}
	defer f.Close()
	existing, err := f.Stat()
	if err != nil {
		return errors.New("Could not check the partial installer.")
	}
	offset := existing.Size()
	if offset > installerBytes {
		if err = f.Truncate(0); err != nil {
			return errors.New("Could not reset the partial installer.")
		}
		offset = 0
	}
	_, _, disk := systemResources(z.cacheDir)
	remaining := uint64(installerBytes - offset)
	if homeDisk > 0 && homeDisk < 5*gib+remaining {
		return errors.New("Free more space for the installer and model. A first setup may need about 7 GB.")
	}
	if disk > 0 && disk < remaining+(256<<20) {
		return errors.New("Free more disk space for the installer download.")
	}
	if offset < installerBytes {
		if err = z.transferInstaller(ctx, f, offset); err != nil {
			return err
		}
	}
	if err = f.Close(); err != nil {
		return errors.New("Could not finalize the download.")
	}
	z.update("checking", "Verifying the official installer’s SHA-256…", installerBytes, installerBytes)
	if !verifyInstaller(partial) {
		_ = os.Remove(partial)
		return errors.New("Installer integrity verification failed. It was not run. Download it again.")
	}
	if err = os.Rename(partial, path); err != nil {
		return errors.New("Could not store the verified installer.")
	}
	z.update("downloaded", "Official installer verified. Ready to install.", installerBytes, installerBytes)
	return nil
}

func (z *zenSetup) transferInstaller(ctx context.Context, f *os.File, total int64) error {
	timeout, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	stall := time.AfterFunc(90*time.Second, cancel)
	defer stall.Stop()
	request, err := http.NewRequestWithContext(timeout, http.MethodGet, installerURL, nil)
	if err != nil {
		return errors.New("QuizRank could not prepare the download.")
	}
	if total > 0 {
		request.Header.Set("Range", "bytes="+strconv.FormatInt(total, 10)+"-")
	}
	response, err := installerClient.Do(request)
	if err != nil {
		return errors.New("Could not download from official GitHub Releases. Check your connection and retry.")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		if err = f.Truncate(0); err != nil {
			return errors.New("Could not reset the partial installer.")
		}
		total = 0
	case http.StatusPartialContent:
		expected := fmt.Sprintf("bytes %d-%d/%d", total, installerBytes-1, installerBytes)
		if response.Header.Get("Content-Range") != expected {
			return errors.New("GitHub returned an unexpected installer range. Select Retry.")
		}
	default:
		return errors.New("GitHub did not return the pinned Ollama installer. Retry later.")
	}
	if _, err = f.Seek(total, io.SeekStart); err != nil {
		return errors.New("Could not resume the installer download.")
	}
	buffer := make([]byte, 256*1024)
	z.update("download", "Downloading the official Ollama installer…", total, installerBytes)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			stall.Reset(90 * time.Second)
			total += int64(n)
			if total > installerBytes {
				return errors.New("The installer download had an unexpected size.")
			}
			if _, err := f.Write(buffer[:n]); err != nil {
				return errors.New("The installer could not be saved. Check free disk space.")
			}
			z.update("download", "Downloading the official Ollama installer…", total, installerBytes)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return errors.New("The installer download stopped. Select Retry to resume.")
		}
	}
	if total != installerBytes {
		return errors.New("The download is incomplete. Select Retry to resume.")
	}
	return nil
}

func (z *zenSetup) install() error {
	if installedOllama() != "" {
		z.update("installed", "Ollama is already installed.", 0, 0)
		return nil
	}
	z.update("checking", "Verifying the installer before Windows opens it…", 0, 0)
	path := bundledInstaller()
	if path == "" {
		path = z.installerPath()
	}
	if !verifyInstaller(path) {
		return errors.New("A verified installer is required. Download Ollama again.")
	}
	z.update("install", "Complete the official Ollama installer. To cancel, close its window.", 0, 0)
	command := exec.Command(path)
	command.Env = ollamaEnvironment()
	if err := command.Run(); err != nil {
		return errors.New("Ollama installation was cancelled or failed. Check the Windows message and try again.")
	}
	if installedOllama() == "" {
		return errors.New("Ollama was not detected in its standard Windows install folder. Reopen its installer or open Ollama from Start.")
	}
	z.update("installed", "Ollama installed. Set up the recommended model next.", 0, 0)
	return nil
}

func ollamaEnvironment() []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env)+2)
	for _, v := range env {
		key, _, _ := strings.Cut(v, "=")
		if !strings.EqualFold(key, "OLLAMA_HOST") && !strings.EqualFold(key, "OLLAMA_NO_CLOUD") {
			filtered = append(filtered, v)
		}
	}
	return append(filtered, "OLLAMA_HOST=127.0.0.1:11434", "OLLAMA_NO_CLOUD=1")
}

func (z *zenSetup) startLocal(ctx context.Context) error {
	if _, err := localModels(ctx); err == nil {
		return nil
	}
	path := installedOllama()
	if path == "" {
		return errors.New("Install Ollama before setting up the model.")
	}
	z.update("starting", "Starting the local Ollama server…", 0, 0)
	cmd := exec.Command(path, "serve")
	cmd.Env = ollamaEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return errors.New("Could not start Ollama. Open it from the Windows Start menu and retry.")
	}
	go cmd.Wait()
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		if _, err := localModels(deadline); err == nil {
			return nil
		}
		select {
		case <-deadline.Done():
			return errors.New("Ollama did not start on port 11434. Close conflicting software or open Ollama and retry.")
		case <-time.After(400 * time.Millisecond):
		}
	}
}

type modelTag struct {
	Name        string `json:"name"`
	Digest      string `json:"digest"`
	RemoteModel string `json:"remote_model"`
	RemoteHost  string `json:"remote_host"`
}

func recommendedTag(ctx context.Context) (modelTag, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var tags struct {
		Models []modelTag `json:"models"`
	}
	if err := ollama(ctx, "/api/tags", nil, &tags); err != nil {
		return modelTag{}, err
	}
	for _, tag := range tags.Models {
		if tag.Name == recommendedModel && tag.RemoteHost == "" && tag.RemoteModel == "" {
			return tag, nil
		}
	}
	return modelTag{}, nil
}

func (z *zenSetup) pull(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ollamaOrigin+"/api/pull",
		strings.NewReader(`{"model":"qwen3:0.6b","stream":true}`))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := ollamaClient.Do(req)
	if err != nil {
		return errors.New("Ollama could not start the model download.")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("Ollama rejected the model download. Check your connection and disk space.")
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 32<<20))
	var complete bool
	for {
		var step struct {
			Status, Digest, Error string
			Total, Completed      int64
		}
		if err := dec.Decode(&step); err == io.EOF {
			break
		} else if err != nil {
			return errors.New("The model download was interrupted. Select Retry.")
		}
		if step.Error != "" {
			return errors.New("Ollama could not download the model. Check your connection and free disk space.")
		}
		if step.Status == "success" {
			complete = true
			break
		}
		if step.Total >= modelBytes {
			z.update("model", "Downloading Qwen3 0.6B…", min(step.Completed, step.Total), step.Total)
		} else if step.Status == "verifying sha256 digest" {
			z.update("verify", "Ollama is verifying the model files…", 0, 0)
		}
	}
	if !complete {
		return errors.New("The model download did not complete. Select Retry.")
	}
	return nil
}

func (z *zenSetup) modelAndTest(ctx context.Context) error {
	if runtime.GOARCH != "amd64" {
		return errors.New("This Zen setup package requires Windows x64.")
	}
	home, _ := os.UserHomeDir()
	available, total, disk := systemResources(home)
	if total > 0 && total < 4*gib || available > 0 && available < gib {
		return errors.New("Zen needs more memory. Close other applications and retry.")
	}
	if err := z.startLocal(ctx); err != nil {
		return err
	}
	tag, err := recommendedTag(ctx)
	if err != nil {
		return errors.New("Could not inspect installed Ollama models.")
	}
	if tag.Name == "" {
		if disk > 0 && disk < uint64(modelBytes)+256<<20 {
			return errors.New("Free at least 1 GB for the recommended model.")
		}
		z.update("model", "Connecting to the official Ollama model registry…", 0, modelBytes)
		if err = z.pull(ctx); err != nil {
			return err
		}
		tag, err = recommendedTag(ctx)
	}
	z.update("verify", "Verifying the installed model…", 0, 0)
	if err != nil || strings.TrimPrefix(tag.Digest, "sha256:") != recommendedDigest {
		return errors.New("The installed Qwen model does not match the tested model digest. You can select an existing model manually.")
	}
	z.update("inference", "Running a real local inference test…", 0, 0)
	testCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	var out struct{ Message struct{ Content string } }
	payload := map[string]any{"model": recommendedModel, "think": false, "stream": false, "keep_alive": 0,
		"messages": []map[string]string{{"role": "user", "content": "What is 2 + 2? Reply with the number."}},
		"options":  map[string]int{"num_predict": 32, "num_ctx": 1024}}
	if err := ollama(testCtx, "/api/chat", payload, &out); err != nil || strings.TrimSpace(out.Message.Content) == "" {
		var apiErr *ollamaError
		if errors.As(err, &apiErr) && strings.Contains(strings.ToLower(apiErr.detail), "memory") {
			return errors.New("Ollama reported insufficient memory. Close other apps and retry.")
		}
		return errors.New("Ollama did not complete the local inference test. Check that it is running and retry.")
	}
	z.update("ready", "Zen AI is ready.", 0, 0)
	return nil
}

func (z *zenSetup) wrap(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/zen/setup" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != host || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-QuizRank-Token")), []byte(token)) != 1 {
			fail(w, 403, "Local request authorization failed.")
			return
		}
		if r.Method == http.MethodGet {
			home, _ := os.UserHomeDir()
			free, total, disk := systemResources(home)
			models, err := localModels(r.Context())
			tag := modelTag{}
			if err == nil {
				tag, _ = recommendedTag(r.Context())
			}
			response(w, 200, map[string]any{"job": z.snapshot(), "installed": installedOllama() != "" || err == nil, "running": err == nil,
				"models": models, "recommended_ready": strings.TrimPrefix(tag.Digest, "sha256:") == recommendedDigest,
				"ram_free": free, "ram_total": total, "disk_free": disk, "installer_version": installerVersion,
				"bundled_installer": bundledInstaller() != "", "installer_bytes": installerBytes, "model_bytes": modelBytes, "recommended_model": recommendedModel, "windows_build": windowsBuild()})
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Origin") != origin || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			fail(w, 403, "Local JSON request required.")
			return
		}
		var body struct {
			Action  string
			Consent bool
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil {
			fail(w, 400, "Invalid setup request.")
			return
		}
		if body.Action == "cancel" {
			z.cancelJob()
			response(w, 200, z.snapshot())
			return
		}
		if !body.Consent {
			fail(w, 400, "Please confirm this setup step.")
			return
		}
		switch body.Action {
		case "download", "install", "model":
			if !z.begin(body.Action) {
				fail(w, 409, "Zen setup is already running.")
				return
			}
		default:
			fail(w, 400, "Unknown setup action.")
			return
		}
		response(w, 202, z.snapshot())
	})
}

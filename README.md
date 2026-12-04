# QuizRank V6.0 Student Edition

QuizRank is a localhost learning and exam application with offline practice and an optional local Ollama tutor. This development branch prepares the V6.0 Windows candidate. The published V5.0 release is still available.

## Install on Windows

Download the student ZIP from [GitHub Releases](https://github.com/dilawar-07/quizrank-platform/releases) from the V6.0 pre-release. Extract the entire ZIP and double-click `QuizRank.exe`. Keep the launcher window open. The app opens at `http://127.0.0.1:17384/`. See [the Windows guide](README-Windows.txt) for file layout, unsigned-build details and troubleshooting. The Go EXE needs no Python.

Use **Continue offline** for local practice. Online accounts and official exams use Supabase. GitHub and Google require the operator to enable their OAuth providers. See [authentication](AUTHENTICATION.md) and [synchronization](SYNCHRONIZATION.md).

## V6.0 Windows pre-release

Download the lightweight Windows x64 ZIP and its checksum from the [V6.0 pre-release](https://github.com/dilawar-07/quizrank-platform/releases/tag/v6.0.0). [V5.0 remains the stable release](https://github.com/dilawar-07/quizrank-platform/releases/tag/v5.0-windows-fa47454).

The Go launcher is unsigned. Extract the complete ZIP, keep Windows security enabled, and stop if Windows blocks the executable. For Zen, use the integrated setup to download the verified official Ollama installer directly. [Zen setup](ZEN-SETUP.md)

## Use Zen

Install [Ollama for Windows](https://ollama.com/download/windows), start it, and explicitly install a compatible local model such as `ollama pull qwen3:0.6b`. Open Zen, refresh the available models and select an installed model. The launcher keeps inference on the device. Local hardware and the model determine the time and memory required.

## Development

Use the Go version pinned in `.go-version`. Run `go test launcher.go launcher_test.go zen_setup_windows.go zen_setup_windows_test.go` and build with `go build -trimpath -o QuizRank.exe launcher.go zen_setup_windows.go`. The manual GitHub Actions workflow builds a verification artifact. It does not publish a GitHub Release.

The student distribution contains the EXE, student HTML, shared Auth client and installation guide. The private admin app is distributed separately.

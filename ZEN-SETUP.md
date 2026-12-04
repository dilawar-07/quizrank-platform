# Zen setup on Windows

Open **Zen → Zen setup and diagnostics** in the Go launcher. QuizRank displays Windows hardware resources, Ollama availability, the installed model count and readiness of the recommended Qwen model.

1. Review the available RAM and free disk space. Setup targets Windows 10 22H2 or newer on x64. Allow at least 4 GB total RAM and about 7 GB of free storage for a first installation. Hardware acceleration and response time depend on the machine.
2. Approve the download. QuizRank downloads Ollama **0.40.19** directly from its official GitHub release and reports transfer progress. It runs the installer only after checking the pinned size and SHA-256.
3. Approve opening the official installer and finish its Windows prompts. You can close the installer's window to cancel that step. Keep Defender, SmartScreen and Smart App Control enabled.
4. Approve installing Qwen3 0.6B, or just run the inference check if the verified model is already installed. QuizRank starts Ollama on loopback if needed, shows model download progress, verifies the model's digest and runs a local inference check.
5. When Zen shows **Zen AI is ready**, select an installed model in the composer. Shared recommendations from the private admin dashboard do not install models.

The download is around 1.95 GB for the installer and 523 MB for the model. Neither file is bundled in the ZIP. Windows package downloads are cancellable before starting the interactive installer, and failed steps can be retried. The setup endpoint only accepts same-origin requests with the launch token.

[Official Ollama Windows guide](https://docs.ollama.com/windows) · [Qwen3 model](https://ollama.com/library/qwen3:0.6b)

The student EXE remains unsigned. Extract the full ZIP, verify SHA256SUMS.txt, and keep Windows security enabled. No Python or paid service is required for the student launcher or local inference.

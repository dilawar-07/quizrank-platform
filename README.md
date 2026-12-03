# QuizRank V5.0 — Student Edition

Online Examination and Quiz Assessment Platform with practice quizzes, performance analytics, coding demos and Zen local AI tutor.

## Run on Windows

1. Download this repository with **Code → Download ZIP** and extract it.
2. Install Python 3.10+ from https://www.python.org/downloads/windows/.
3. Double-click Start-QuizRank.cmd (or run `py -3 launcher.py` from the project folder).
4. The local server opens http://127.0.0.1:17384/ in your browser. Keep the launcher open.
5. For Zen, install Ollama from https://ollama.com/download/windows and run `ollama pull qwen3:0.6b` once. Keep Ollama running.

For a frontend-only preview, open index.html directly. Local AI requires the launcher and installed model. Model files and third-party installers are not bundled. Hardware requirements vary.

## Development status

This is a local **demo**, not a production examination service. Accounts, sample questions and scores are browser-local and are not secure official records. Do not enter real student records or real passwords. Supabase authentication, centralized exam scoring and data synchronization are planned, not yet connected. The private admin app and credentials are not distributed in this repository. The public launcher only serves the student page and local Zen API. Its revised student-only version still requires testing, including actual Windows execution and inference.

Keep Windows security enabled. No unsigned custom EXE is included. Do not expose the local Python server to the network.

## Source

- index.html — QuizRank student frontend
- launcher.py — student-only loopback server and Ollama proxy
- Start-QuizRank.cmd — Windows launcher

## Windows executable

Download the Windows student ZIP from the repository's Releases tab when the build is published. The source ZIP does not contain the EXE. Extract the entire release ZIP and open QuizRank.exe. The Windows build is unsigned and unverified on Windows; the Python launcher remains available. The Go source is launcher.go.

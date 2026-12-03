"""QuizRank V5.0 student-only local demo. Python 3.10+; not a production server."""
import hmac, json, os, secrets, sys, threading, webbrowser
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.request import Request, build_opener, ProxyHandler, HTTPRedirectHandler
from urllib.error import HTTPError, URLError

ROOT = Path(__file__).resolve().parent
HOST = '127.0.0.1:17384'
ORIGIN = 'http://' + HOST
MODEL = 'qwen3:0.6b'
TOKEN = secrets.token_hex(32)
INFERENCE = threading.BoundedSemaphore(1)

class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None

OPENER = build_opener(ProxyHandler({}), NoRedirect())

def ollama(path, payload=None, timeout=8):
    req = Request('http://127.0.0.1:11434' + path,
        data=None if payload is None else json.dumps(payload).encode(),
        headers={'Content-Type': 'application/json'})
    with OPENER.open(req, timeout=timeout) as r:
        return json.loads(r.read(2_000_001))

def local_models():
    models = ollama('/api/tags').get('models', [])
    return {m['name'] for m in models if isinstance(m.get('name'), str)
            and 'cloud' not in m['name'].lower()
            and not m.get('remote_model') and not m.get('remote_host')}

class Handler(BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        # Email callbacks can carry one-time authorization codes in the request URL.
        pass

    def setup(self):
        super().setup()
        self.connection.settimeout(15)

    def send_bytes(self, status, body, kind='application/json; charset=utf-8'):
        self.send_response(status)
        for k, v in {'Content-Type': kind, 'Content-Length': str(len(body)),
                     'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff',
                     'Referrer-Policy': 'no-referrer', 'X-Frame-Options': 'SAMEORIGIN'}.items():
            self.send_header(k, v)
        self.end_headers()
        try:
            self.wfile.write(body)
        except (BrokenPipeError, ConnectionResetError):
            pass

    def reply(self, status, **obj):
        self.send_bytes(status, json.dumps(obj, ensure_ascii=False).encode())

    def do_GET(self):
        if self.headers.get('Host') != HOST:
            return self.reply(403, error='Invalid host.')
        if self.path.split('?', 1)[0] == '/quizrank-cloud.js':
            return self.send_bytes(200, (ROOT/'quizrank-cloud.js').read_bytes(), 'text/javascript; charset=utf-8')
        if self.path == '/api/zen/status':
            if not hmac.compare_digest(self.headers.get('X-QuizRank-Token', ''), TOKEN):
                return self.reply(403, error='Local request authorization failed.')
            try:
                return self.reply(200, models=sorted(local_models()), default_model=MODEL)
            except (OSError, ValueError, URLError):
                return self.reply(503, error='Ollama is not connected. Start it locally and refresh.')
        if self.path.split('?', 1)[0] in ('/', '/index.html'):
            return self.send_bytes(200, (ROOT/'index.html').read_bytes().replace(
                b'__QR_LOCAL_TOKEN__', TOKEN.encode()), 'text/html; charset=utf-8')
        return self.reply(404, error='Not found.')

    def read_json(self):
        try:
            n = int(self.headers.get('Content-Length', '0'))
            if not 0 < n <= 16384 or self.headers.get_content_type() != 'application/json':
                raise ValueError()
            d = json.loads(self.rfile.read(n))
            if not isinstance(d, dict):
                raise ValueError()
            return d
        except (ValueError, UnicodeError, OSError):
            self.reply(400, error='Invalid JSON request.')
            return None

    def do_POST(self):
        if self.headers.get('Host') != HOST or self.headers.get('Origin') != ORIGIN:
            return self.reply(403, error='Local origin required.')
        if self.path != '/api/zen':
            return self.reply(404, error='Not found.')
        if not hmac.compare_digest(self.headers.get('X-QuizRank-Token', ''), TOKEN):
            return self.reply(403, error='Local request authorization failed.')
        d = self.read_json()
        if d is None:
            return
        message = d.get('message')
        if not isinstance(message, str) or not message.strip() or len(message) > 1200:
            return self.reply(400, error='Enter a question of up to 1200 characters.')
        if not INFERENCE.acquire(blocking=False):
            return self.reply(429, error='Zen is busy. Try again shortly.')
        try:
            model = d.get('model') or MODEL
            if not isinstance(model, str) or model not in local_models():
                return self.reply(503, error='Choose an installed local model in Ollama.')
            context = d.get('context')
            if isinstance(context, dict):
                message += '\nPractice question: '+str(context.get('prompt',''))[:2000]
                message += '\nOptions: '+str(context.get('options',''))[:1000]
                if context.get('submitted') is True:
                    message += '\nExplanation: '+str(context.get('explanation',''))[:2000]
                else:
                    message += '\nGive a conceptual hint without revealing the answer.'
            system = ('You are Zen, a computer science study tutor for students. '
                      'Explain clearly, acknowledge uncertainty, keep explanations age appropriate, '
                      'and give hints for unfinished practice. Do not claim to evaluate official examinations.')
            payload = {'model': model, 'messages': [{'role':'system','content':system},
                       {'role':'user','content':message}], 'stream':False, 'think':False,
                       'options':{'num_predict':512,'num_ctx':2048}}
            if model.lower().startswith('qwen3:'):
                payload['think'] = False
            out = ollama('/api/chat', payload, timeout=180)
            answer = out.get('message', {}).get('content', '')
            if not isinstance(answer, str) or not answer.strip():
                return self.reply(502, error='Zen returned no answer. Try a shorter question.')
            return self.reply(200, reply=answer.strip())
        except HTTPError as error:
            try:
                raw = json.loads(error.read(16384))
                detail = str(raw.get('error', '')).lower()
            except (ValueError, AttributeError, OSError):
                detail = ''
            finally:
                error.close()
            if 'memory' in detail or 'allocat' in detail:
                return self.reply(503, error='The model could not fit in memory. Choose a smaller installed model.')
            if error.code in (400, 404):
                return self.reply(503, error='This model does not support chat. Choose another local text model.')
            return self.reply(503, error='Ollama could not respond. Verify that it is running.')
        except (OSError, ValueError, URLError):
            return self.reply(503, error='Zen is unavailable or timed out. Check Ollama and the model.')
        finally:
            INFERENCE.release()

def main():
    if sys.version_info < (3, 10):
        raise SystemExit('Python 3.10 or later is required.')
    if not (ROOT/'index.html').is_file():
        raise SystemExit('Extract the complete download first; index.html is missing.')
    try:
        server = ThreadingHTTPServer(('127.0.0.1', 17384), Handler)
    except OSError as e:
        raise SystemExit('Cannot start QuizRank. Close another launcher or check port 17384. '+str(e))
    print('QuizRank: '+ORIGIN+'/', flush=True)
    print('Keep this window open. Ctrl+C stops the server. Ollama must run for Zen.', flush=True)
    if os.environ.get('QUIZRANK_NO_BROWSER') != '1':
        threading.Timer(.4, lambda: webbrowser.open(ORIGIN+'/')).start()
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()

if __name__ == '__main__':
    main()

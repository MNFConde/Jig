"""Native TUI acceptance for Crush's opt-in Jig control socket."""
import json
import os
import socketserver
import subprocess as sp
import sys
import tempfile
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

if not __debug__:
    raise RuntimeError('Run without -O to enable probe assertions')
if len(sys.argv) < 2:
    raise SystemExit('usage: probe.py CRUSH_BINARY --control')

binary = str(Path(sys.argv[1]).resolve())
root_tmp = tempfile.TemporaryDirectory(prefix='jig-p5-')
root = Path(root_tmp.name)
project = root / 'project'
project.mkdir()
crush_sock = str(root / 'crush.sock')
control_sock = str(root / 'control.sock')
tmux_sock = str(root / 'tmux.sock')
env = dict(HOME=str(root), PATH=os.environ['PATH'], TERM='xterm-256color',
           CRUSH_CLIENT_SERVER='1', XDG_RUNTIME_DIR=str(root), LANG='C.UTF-8',
           CRUSH_DISABLE_PROVIDER_AUTO_UPDATE='1',
           HTTPS_PROXY='http://127.0.0.1:1', HTTP_PROXY='http://127.0.0.1:1',
           NO_PROXY='127.0.0.1,localhost', JIG_CONTROL_SOCKET=control_sock)
model_requests = []
control_requests = []
control_lock = threading.Lock()


class Model(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers['content-length'])))
        model_requests.append(str(data.get('messages', [])))
        delta = dict(role='assistant', content='MODEL_CHAT_OK')
        def chunk(value, finish):
            return json.dumps(dict(id='chatcmpl-p5', created=int(time.time()),
                                   model='probe', object='chat.completion.chunk',
                                   choices=[dict(index=0, delta=value,
                                                 message=value, finish_reason=finish)]))
        if data.get('stream'):
            body = ('data: ' + chunk(delta, None) + '\n\n' +
                    'data: ' + chunk({}, 'stop') + '\n\n' + 'data: [DONE]\n\n')
            self.send_response(200)
            self.send_header('Content-Type', 'text/event-stream')
            self.end_headers()
            self.wfile.write(body.encode())
        else:
            self.send_response(200)
            self.send_header('Content-Type', 'application/json')
            self.end_headers()
            self.wfile.write(json.dumps(dict(id='chatcmpl-p5', choices=[dict(
                index=0, message=delta, finish_reason='stop')])).encode())


class ControlHandler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        with control_lock:
            control_requests.append(self.path)
        action = self.path.removeprefix('/v1/')
        body = f'phase={action}-ready\n'.encode('ascii')
        self.send_response(200)
        self.send_header('Content-Type', 'text/plain; charset=us-ascii')
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class UnixHTTPServer(socketserver.UnixStreamServer):
    allow_reuse_address = True


model = ThreadingHTTPServer(('127.0.0.1', 0), Model)
threading.Thread(target=model.serve_forever, daemon=True).start()
cfg = dict(options=dict(disable_default_providers=True,
                        disable_provider_auto_update=True, disable_metrics=True),
           providers=dict(local=dict(type='openai-compat',
                                     base_url=f'http://127.0.0.1:{model.server_port}/v1',
                                     api_key='test', models=[dict(id='probe', name='Probe',
                                                                  context_window=65536)])),
           models={name: dict(provider='local', model='probe') for name in ('large', 'small')})
(project / 'crush.json').write_text(json.dumps(cfg))
client_id = str(uuid.uuid4())
curl = ['curl', '-sS', '--unix-socket', crush_sock]
api_url = 'http://localhost/v1'
server = None
event_stream = None
tui_started = False
control_server = None


def api(path, data=None, status=200):
    raw = sp.check_output(curl + ['-m', '8', '-w', '%{http_code}', api_url + path] +
                          ([] if data is None else ['--json', json.dumps(data)]))
    assert int(raw[-3:]) == status, (path, raw[:400], raw[-3:])
    return json.loads(raw[:-3] or b'null')


def boot_crush():
    global server, workspace
    Path(crush_sock).unlink(missing_ok=True)
    server = sp.Popen([binary, 'server', '--host', 'unix://' + crush_sock],
                      cwd=project, env=env, stdout=sp.DEVNULL)
    for _ in range(120):
        if Path(crush_sock).exists():
            return
        if server.poll() is not None:
            raise RuntimeError('Crush server exited during startup')
        time.sleep(.05)
    raise RuntimeError('Crush server socket did not appear')


def start_control():
    global control_server
    Path(control_sock).unlink(missing_ok=True)
    control_server = UnixHTTPServer(control_sock, ControlHandler)
    threading.Thread(target=control_server.serve_forever, daemon=True).start()


def stop_control():
    global control_server
    if control_server:
        control_server.shutdown()
        control_server.server_close()
        control_server = None
    Path(control_sock).unlink(missing_ok=True)


tm = ['tmux', '-S', tmux_sock]


def tui(*args):
    return sp.check_output(tm + list(args), cwd=project, env=env, text=True)


def submit(text):
    tui('set-buffer', '-b', 'jig-paste', text)
    tui('paste-buffer', '-p', '-b', 'jig-paste')
    time.sleep(.2)
    tui('send-keys', 'Enter')


def wait_for(predicate, label, seconds=6):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        if predicate():
            return
        time.sleep(.1)
    raise RuntimeError(f'timed out waiting for {label}; pane: {tui("capture-pane", "-p")[-700:]}')


try:
    (project / 'AGENTS.md').write_text('Probe')
    boot_crush()
    workspace = '/workspaces/' + api('/workspaces', dict(path=str(project),
                                                              client_id=client_id))['id']
    session_id = api(workspace + '/sessions', dict(title='Jig P5 Control'))['id']
    event_stream = sp.Popen(curl + ['-N', api_url + workspace + '/events?client_id=' + client_id],
                            stdout=sp.PIPE, stderr=sp.DEVNULL)
    threading.Thread(target=lambda: sum(1 for _ in event_stream.stdout),
                     daemon=True).start()
    time.sleep(.2)
    api(workspace + '/current-session?client_id=' + client_id,
        dict(session_id=session_id))
    api(workspace + '/agent/init', dict(interactive=True))
    assert api(workspace + '/agent')['is_ready']
    start_control()
    tui('new-session', '-d', '-x', '130', '-y', '42', binary, '--host',
        'unix://' + crush_sock, '--session', session_id)
    tui_started = True
    def ready():
        pane = tui('capture-pane', '-p')
        if 'choose a provider and model' in pane and 'Probe' in pane:
            tui('send-keys', 'Enter')
            time.sleep(.5)
        return 'NORMAL' in pane

    wait_for(ready, 'TUI normal mode', seconds=10)
    time.sleep(.2)
    assert not model_requests, ('model called before probe actions', model_requests)

    # Pasting the slash command prevents the native command palette from opening.
    actions = ['start', 'status', 'continue', 'cancel', 'resume']
    for action in actions:
        before_model = len(model_requests)
        submit('/jig ' + action)
        expected_path = '/v1/' + action
        until = time.monotonic() + 6
        while time.monotonic() < until and control_requests.count(expected_path) != 1:
            if len(model_requests) != before_model:
                raise RuntimeError(f'/jig {action} fell back to model chat')
            time.sleep(.1)
        assert control_requests.count(expected_path) == 1, (action, control_requests)
        wait_for(lambda: f'phase={action}-ready' in tui('capture-pane', '-p'),
                 f'{action} status echo')
        assert len(model_requests) == before_model, (action, model_requests)
        print(action, 'one host request, zero model requests, status echoed')

    assert control_requests == ['/v1/' + name for name in actions], control_requests
    # Host loss is reported locally. There is no chat fallback or background retry.
    stop_control()
    before_model = len(model_requests)
    submit('/jig status')
    wait_for(lambda: 'outcome unknown' in tui('capture-pane', '-p'),
             'disconnected-host diagnostic', seconds=5)
    time.sleep(.25)
    assert len(model_requests) == before_model, model_requests
    assert control_requests == ['/v1/' + name for name in actions], control_requests
    print('host disconnect reported; no fallback and no retry')

    # A user reconnects the host, then explicitly asks for status.
    start_control()
    submit('/jig status')
    wait_for(lambda: control_requests.count('/v1/status') == 2,
             'explicit status after reconnect')
    wait_for(lambda: 'phase=status-ready' in tui('capture-pane', '-p'),
             'reconnected status echo')
    assert len(model_requests) == before_model
    print('reconnect verified by explicit /jig status')

    # Ordinary chat still follows the original model path.
    submit('ordinary chat sentinel')
    wait_for(lambda: any('ordinary chat sentinel' in text for text in model_requests),
             'ordinary chat model request')
    wait_for(lambda: 'MODEL_CHAT_OK' in tui('capture-pane', '-p'), 'ordinary chat reply')
    chat_requests = model_requests[before_model:]
    assert chat_requests and all('ordinary chat sentinel' in text for text in chat_requests), chat_requests
    print('ordinary chat: model path and normal reply; requests', len(chat_requests))

    # First-run provider selection can open another session on older builds.
    history = [api(workspace + '/sessions/' + session['id'] + '/messages')
               for session in api(workspace + '/sessions')]
    history_text = str(history)
    assert 'ordinary chat sentinel' in history_text
    assert all('/jig ' + name not in history_text for name in actions)
    assert '/jig status' not in history_text
    print('control text absent from chat history')
finally:
    if tui_started:
        sp.run(tm + ['kill-server'], stderr=sp.DEVNULL, env=env)
    if event_stream:
        event_stream.terminate()
    stop_control()
    if server:
        server.terminate()
        try:
            server.wait(5)
        except sp.TimeoutExpired:
            server.kill()
            server.wait()
    model.shutdown()
    root_tmp.cleanup()

"""Linux integration probe. Pass a local Crush executable. Requires curl and tmux."""
import json, os, subprocess as sp, tempfile, time, threading, uuid, queue, sys
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
if not __debug__:
    raise RuntimeError('Run without -O to enable probe assertions')
binary = str(Path(sys.argv[1]).resolve())
td = tempfile.TemporaryDirectory()
root = Path(td.name)
project = root / 'project'
project.mkdir()
sock = str(root / 'c.sock')
env = dict(HOME=str(root), PATH=os.environ['PATH'], TERM='xterm-256color', CRUSH_CLIENT_SERVER='1', XDG_RUNTIME_DIR=str(root), LANG='C.UTF-8')
mode = 'normal'
started = threading.Event()

class Model(BaseHTTPRequestHandler):

    def log_message(self, *a):
        pass

    def do_POST(self):
        d = json.loads(self.rfile.read(int(self.headers['content-length'])))
        tool = None
        if d.get('tools') and d['messages'][-1]['role'] == 'user':
            started.set()
            if mode == 'cancel':
                time.sleep(8)
                return
            if mode == 'read':
                tool = ('view', dict(file_path=str(project / 'sample.txt')))
            if mode == 'deny':
                tool = ('write', dict(file_path=str(project / 'denied.txt'), content='NO'))
            if mode == 'ask':
                tool = ('question', dict(questions=[dict(type='yes_no', question='Proceed?', description='Probe')]))
        delta = dict(role='assistant', content='JIG_OK')
        if tool:
            delta = dict(role='assistant', tool_calls=[dict(index=0, id='call_' + mode, type='function', function=dict(name=tool[0], arguments=json.dumps(tool[1])))])

        def resp(v, finish):
            return json.dumps(dict(id='chatcmpl-test', created=int(time.time()), model='probe', object='chat.completion.chunk', choices=[dict(index=0, delta=v, message=v, finish_reason=finish)]))
        finish = 'tool_calls' if tool else 'stop'
        self.send_response(200)
        self.send_header('Content-Type', 'text/event-stream' if d.get('stream') else 'application/json')
        self.end_headers()
        body = 'data: ' + resp(delta, None) + '\n\ndata: ' + resp({}, finish) + '\n\ndata: [DONE]\n\n' if d.get('stream') else resp(delta, finish)
        self.wfile.write(body.encode())
model = ThreadingHTTPServer(('127.0.0.1', 0), Model)
threading.Thread(target=model.serve_forever, daemon=True).start()
env.update(CRUSH_DISABLE_PROVIDER_AUTO_UPDATE='1', HTTPS_PROXY='http://127.0.0.1:1', HTTP_PROXY='http://127.0.0.1:1', NO_PROXY='127.0.0.1,localhost')
cfg = dict(options=dict(disable_default_providers=True, disable_provider_auto_update=True, disable_metrics=True), providers=dict(local=dict(type='openai-compat', base_url=f'http://127.0.0.1:{model.server_port}/v1', api_key='test', models=[dict(id='probe', name='Probe', context_window=65536)])), models={x: dict(provider='local', model='probe') for x in ['large', 'small']})
(project / 'crush.json').write_text(json.dumps(cfg))
cid = str(uuid.uuid4())
curl = ['curl', '-sS', '--unix-socket', sock]
url = 'http://localhost/v1'

def api(path, data=None, status=200):
    raw = sp.check_output(curl + ['-m', '8', '-w', '%{http_code}', url + path] + ([] if data is None else ['--json', json.dumps(data)]))
    assert int(raw[-3:]) == status, (path, raw[:400], raw[-3:])
    return json.loads(raw[:-3] or b'null')

def boot():
    global server, ws
    server = sp.Popen([binary, 'server', '--host', 'unix://' + sock], cwd=project, env=env, stdout=sp.DEVNULL)
    for _ in range(100):
        if Path(sock).exists():
            break
        time.sleep(0.05)
    ws = '/workspaces/' + api('/workspaces', dict(path=str(project), client_id=cid))['id']

def events():
    global stream, q
    q = queue.Queue()
    stream = sp.Popen(curl + ['-N', url + ws + '/events?client_id=' + cid], stdout=sp.PIPE)

    def read(s, buffer):
        for line in s.stdout:
            if line.startswith(b'data:'):
                buffer.put(json.loads(line[5:]))
    threading.Thread(target=read, args=(stream, q), daemon=True).start()
    time.sleep(0.2)
    api(ws + '/current-session?client_id=' + cid, dict(session_id=sid))

def stop(p):
    p.terminate()
    try:
        p.wait(5)
    except sp.TimeoutExpired:
        p.kill()
        p.wait()

def messages():
    return api(ws + '/sessions/' + sid + '/messages')
try:
    (project / 'sample.txt').write_text('JIG_SAMPLE')
    (project / 'AGENTS.md').write_text('Probe')
    boot()
    sid = api(ws + '/sessions', dict(title='Jig Probe'))['id']
    events()
    api(ws + '/agent/init', dict(interactive=True))
    assert api(ws + '/agent')['is_ready']
    tm = ['tmux', '-S', str(root / 'tmux.sock')]

    def tui(*args):
        return sp.check_output(tm + list(args), cwd=project, env=env, text=True)
    tui('new-session', '-d', '-x', '130', '-y', '42', binary, '--host', 'unix://' + sock, '--session', sid)
    time.sleep(1)
    for mode in ['normal', 'read', 'deny', 'ask', 'cancel']:
        rid = str(uuid.uuid4())
        started.clear()
        api(ws + '/agent', dict(run_id=rid, session_id=sid, prompt='JIG_' + mode), 202)
        if mode == 'cancel':
            assert started.wait(5)
            api(ws + '/agent/sessions/' + sid + '/cancel', {})
        seen = False
        while True:
            try:
                ev = q.get(timeout=8)
            except queue.Empty:
                print(mode, seen, str(messages()[-1])[:450], tui('capture-pane', '-p').strip()[-300:])
                raise
            t, p = (ev['type'], ev['payload'])
            p = p.get('payload', p)
            if t == 'permission_request':
                assert mode == 'deny'
                for _ in range(40):
                    if 'Deny' in tui('capture-pane', '-p'):
                        break
                    time.sleep(0.1)
                else:
                    raise RuntimeError('missing TUI approval')
                time.sleep(0.6)
                tui('send-keys', 'Escape')
                seen = True
            if t == 'question_batch_request':
                assert p['session_id'] == sid
                answer = dict(request_id=p['questions'][0]['id'], selected_ids=['yes'])
                assert api(ws + '/questions/answer', dict(batch_request_id=p['id'], responses=[answer]))['resolved']
                seen = True
            if t == 'run_complete' and p.get('run_id') == rid:
                print(mode, p.get('text'), p.get('cancelled', False))
                assert p['session_id'] == sid and (seen or mode in ['normal', 'read', 'cancel'])
                if mode in ['normal', 'ask']:
                    assert p.get('text') == 'JIG_OK'
                assert bool(p.get('cancelled')) == (mode == 'cancel')
                break
        if mode == 'read':
            assert 'JIG_SAMPLE' in str(messages())
        assert not (project / 'denied.txt').exists()
        if mode == 'normal':
            stream.terminate()
            stream.wait()
            events()
            assert 'JIG_OK' in str(messages())
            print('reconnect OK')
            for _ in range(50):
                screen = tui('capture-pane', '-p')
                if 'JIG_OK' in screen and 'JIG_normal' in screen:
                    break
                time.sleep(0.1)
            else:
                raise RuntimeError(screen.strip()[:700])
            tui('send-keys', '-l', 'JIG_FROM_TUI')
            time.sleep(0.25)
            tui('send-keys', 'Enter')
            for _ in range(50):
                history = messages()
                if 'JIG_FROM_TUI' in str(history[-2:]) and 'JIG_OK' in str(history[-1]):
                    break
                time.sleep(0.1)
            else:
                raise RuntimeError(tui('capture-pane', '-p').strip()[-500:])
            print('TUI bidirectional OK')
    before = messages()
    assert len(before) >= 13
    assert not (project / 'denied.txt').exists()
    tui('kill-server')
    stop(stream)
    stop(server)
    boot()
    assert [x['id'] for x in messages()] == [x['id'] for x in before]
    print('restart OK', len(before))
finally:
    if 'tm' in globals():
        sp.run(tm + ['kill-server'], stderr=sp.DEVNULL, env=env)
    for name in ['stream', 'server']:
        if name in globals():
            stop(globals()[name])
    model.shutdown()

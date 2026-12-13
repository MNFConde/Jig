"""Isolated P5 host. No external projects or credentials."""
import socketserver
import subprocess as sp
import threading
import time
from http.server import BaseHTTPRequestHandler


def exercise(project, binary, env, bridge, go_env, written, implementation, cancel):
    root = project.parent
    (project / 'AGENTS.md').write_text('Probe')
    socket = str(root / 'control.sock')
    tm = ['tmux', '-S', str(root / 'tmux.sock')]
    process = None
    state = 'idle'
    calls = []

    def refresh():
        nonlocal state, process
        if process is not None and process.poll() is not None:
            if process.returncode:
                state = 'unknown'
            else:
                state = 'paused' if state == 'step1' else 'completed'
            process = None
        return state

    class Host(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            nonlocal state, process
            refresh()
            calls.append(self.path)
            if (state, self.path) in [('idle', '/v1/start'), ('paused', '/v1/resume'),
                                     ('paused', '/v1/continue')]:
                cmd = 'start' if state == 'idle' else 'resume'
                process = sp.Popen([bridge, cmd], cwd=project, env=go_env)
                state = 'step1' if cmd == 'start' else 'step2'
            elif self.path == '/v1/cancel' and cancel and state == 'step1' and written.is_set():
                run = implementation(project)
                url = f"http://localhost/v1{run['Workspace']}/agent/sessions/{run['Session']}/cancel"
                sp.run(['curl', '-fsS', '-m', '2', '--unix-socket', env['CRUSH_SOCKET'],
                        '--json', '{}', url], check=True)
                state = 'cancelling'
            self.send_response(200)
            self.end_headers()
            self.wfile.write(('JIG-' + state).encode())

    def tui(*args):
        return sp.check_output(tm + list(args), cwd=project, text=True,
                               env=dict(env, TERM='xterm-256color', LANG='C.UTF-8',
                                        JIG_CONTROL_SOCKET=socket), timeout=5)

    def connect():
        tui('new-session', '-d', '-x', '130', '-y', '42', binary,
            '--host', 'unix://' + env['CRUSH_SOCKET'])
        for _ in range(100):
            pane = tui('capture-pane', '-p')
            if 'choose a provider and model' in pane and 'Jig P2 Fake' in pane:
                tui('send-keys', 'Enter')
                time.sleep(.5)
            if 'NORMAL' in pane:
                return
            time.sleep(.1)
        raise TimeoutError(tui('capture-pane', '-p'))

    def send(action, expected):
        tui('send-keys', '-l', '/jig ' + action)
        time.sleep(.2)
        tui('send-keys', 'Enter')
        for _ in range(50):
            screen = tui('capture-pane', '-p')
            if 'JIG-' + expected in screen:
                return
            time.sleep(.1)
        raise AssertionError((calls, screen))

    def wait(expected):
        for _ in range(600):
            if refresh() == expected:
                return
            time.sleep(.1)
        raise AssertionError((state, expected))

    with socketserver.UnixStreamServer(socket, Host) as host:
        thread = threading.Thread(target=host.serve_forever, daemon=True)
        thread.start()
        try:
            connect()
            send('start', 'step1')
            if cancel:
                if not written.wait(25):
                    raise TimeoutError('no post-write call')
                send('cancel', 'cancelling')
                wait('unknown')
                send('status', 'unknown')
                expected = ['start', 'cancel', 'status']
            else:
                tui('kill-server')
                wait('paused')
                connect()
                send('status', 'paused')
                send('resume', 'step2')
                wait('completed')
                send('status', 'completed')
                expected = ['start', 'status', 'resume', 'status']
            assert calls == ['/v1/' + action for action in expected], calls
            print('P5 TUI verified', calls, state)
        finally:
            sp.run(tm + ['kill-server'], stderr=sp.DEVNULL)
            host.shutdown()
            thread.join()
            if process is not None and process.poll() is None:
                process.kill()
                process.wait()

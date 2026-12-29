"""Exercise a built ctxwire binary on a POSIX pseudo-terminal (Python 3)."""
import http.client
import http.server
import os
import pty
import re
import secrets
import select
import signal
import subprocess
import sys
import tempfile
import termios
import threading
import time
from contextlib import contextmanager

binary = sys.argv[1]
secret = secrets.token_hex(32)
listen = ["-listen", "127.0.0.1:0"]
release = threading.Event()


class Gateway(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path.startswith(("/external/", "/future/")):
            body = self.rfile.read(int(self.headers["Content-Length"]))
            self.send_response(200)
            self.end_headers()
            self.wfile.write(self.path.encode() + b"\n" + body)
            return
        if not self.path.startswith("/v1/messages?private="):
            self.send_error(404)
            return
        self.rfile.read(int(self.headers["Content-Length"]))
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"first")
        if self.path.endswith("hold"):
            release.wait(5)
        self.wfile.write(b"last")

    def log_message(self, *args):
        pass


@contextmanager
def terminal(*args):
    master, slave = pty.openpty()
    initial = termios.tcgetattr(slave)
    proc = subprocess.Popen([binary, *args], stdin=slave, stdout=slave, stderr=slave)

    def until(marker):
        data = b""
        deadline = time.monotonic() + 8
        while time.monotonic() < deadline:
            if select.select([master], [], [], 0.2)[0]:
                data += os.read(master, 8192)
                assert b"private" not in data
                assert secret.encode() not in data
                if marker in data:
                    return data
        raise AssertionError(marker)

    try:
        yield proc, master, until
        assert proc.wait(timeout=5) == 0
        assert termios.tcgetattr(slave) == initial
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        os.close(master)
        os.close(slave)


def address(screen):
    return re.search(rb"127\.0\.0\.1:\d+", screen)[0].decode()


def request(addr, query):
    conn = http.client.HTTPConnection(addr, timeout=5)
    conn.request("POST", "/v1/messages?private=" + query, b"private" * 1000)
    response = conn.getresponse()
    assert response.read(5) == b"first"
    return response


for setting in (None, "", secret):
    if setting is None:
        os.environ.pop("CTXWIRE_TOKEN", None)
    else:
        os.environ["CTXWIRE_TOKEN"] = setting
    status = b"token on" if setting else b"token off"
    release.clear()
    with tempfile.TemporaryDirectory() as cache, http.server.HTTPServer(
        ("127.0.0.1", 0), Gateway
    ) as gateway:
        threading.Thread(target=gateway.serve_forever, daemon=True).start()
        origin = "http://localhost:%d" % gateway.server_port
        with terminal(*listen, "-mode", "server", "-cache", cache, "-target", origin) as server:
            screen = server[2](b"Disk ")
            assert status in screen
            addr = address(screen)
            target = ["-target", "http://" + addr]
            with terminal(*listen, "-mode", "client", *target) as client:
                screen = client[2](b"Tunnel:")
                assert status in screen
                client_addr = address(screen)
                for route in ("/external/direct/claudecode/v1/messages",
                              "/external/codex/v1/responses",
                              "/external/cline/v1/chat/completions",
                              "/future/%6dixed%20path/%7Euser/"):
                    uri = route + "?repeat=a+b&repeat=%2f&empty="
                    conn = http.client.HTTPConnection(client_addr, timeout=5)
                    body = b' { "opaque":true }\n'
                    conn.request("POST", uri, body)
                    assert conn.getresponse().read() == uri.encode() + b"\n" + body
                    conn.close()
                assert request(client_addr, "test").read() == b"last"
                for _, fd, until in (client, server):
                    os.write(fd, b"r")
                    until(b"/v1/messages")
                if hasattr(termios, "tcsetwinsize"):
                    termios.tcsetwinsize(client[1], (18, 88))
                    os.write(client[1], b"r")
                    client[2](b"HTTP 200")
                with terminal("-mode", "tui", *target) as attached:
                    assert status in attached[2](b"SERVER  LIVE")
                    os.write(attached[1], b"q")
                streaming = request(client_addr, "hold")
                os.write(client[1], b"q")
                client[2](b"\x1b[?1049l")
                assert client[0].poll() is None
                release.set()
                assert streaming.read() == b"last"
            os.write(server[1], b"\x03")
        gateway.shutdown()

    with terminal(*listen, "-tui") as ui:
        ui[2](b"stops client")
        ui[0].send_signal(signal.SIGTERM)
    with terminal(*listen, "-tui=false") as logs:
        assert b"\x1b" not in logs[2](b"listening on")
        logs[0].terminate()
    with subprocess.Popen([binary, *listen], stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as daemon:
        assert select.select([daemon.stderr], [], [], 5)[0]
        assert b"HTTP is plaintext" in daemon.stderr.readline()
        line = daemon.stderr.readline()
        assert status in line and b"listening on" in line and secret.encode() not in line
        daemon.terminate()
        assert daemon.wait(timeout=5) == 0 and not daemon.stdout.read()

for mode in ("client", "server", "tui"):
    for invalid in ("short", " " * 40, secret + " bad"):
        result = subprocess.run([binary, "-mode", mode], capture_output=True, timeout=5,
                                env=dict(os.environ, CTXWIRE_TOKEN=invalid))
        assert result.returncode and b"CTXWIRE_TOKEN" in result.stderr
        assert invalid.encode() not in result.stderr
for args in (["-listen", "0.0.0.0:0"], ["-listen", "localhost:0"],
             ["-mode", "tui", "-target", "http://example.com"]):
    result = subprocess.run([binary, *args], capture_output=True, timeout=5,
                            env=dict(os.environ, CTXWIRE_TOKEN=""))
    assert result.returncode and b"loopback" in result.stderr
for arg in ("-tui=true", "-tui=invalid"):
    result = subprocess.run([binary, arg], stdin=subprocess.DEVNULL,
                            capture_output=True, timeout=5)
    assert result.returncode != 0 and b"tui" in result.stderr
print("Terminal, stream drain, detach, signals and headless checks passed")

# Startup validation only. No network requests to the example targets.
with tempfile.TemporaryDirectory() as cache:
    for mode in ("client", "server"):
        args = [binary, *listen, "-mode", mode, "-cache", cache, "-target"]
        for url in ("http://localhost:9000", "http://192.168.1.2", "http://[fd00::1]",
                    "http://gateway.example", "http://203.0.113.10", "https://example.com"):
            if mode == "server":
                url += "/team/v1/"
            with subprocess.Popen([*args, url], env=dict(os.environ, CTXWIRE_TOKEN=""),
                                  stdin=subprocess.DEVNULL, stderr=subprocess.PIPE) as proc:
                try:
                    assert select.select([proc.stderr], [], [], 5)[0]
                    if url.startswith("http:"):
                        assert b"HTTP is plaintext" in proc.stderr.readline()
                    assert b"listening on" in proc.stderr.readline()
                finally:
                    proc.terminate()
        for url in ("http://private@host", "http://host/?private", "http://host/#private"):
            result = subprocess.run([*args, url], capture_output=True, timeout=5)
            assert result.returncode and b"invalid -target" in result.stderr
            assert b"private" not in result.stderr

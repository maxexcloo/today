"""A server with a certificate for localhost, which says what reached it. It prints its port once it is ready."""

import http.server
import json
import ssl
import subprocess
import sys

folder = sys.argv[1]


def openssl(*arguments):
    subprocess.run(["openssl", *arguments], capture_output=True, check=True, cwd=folder)


class Handler(http.server.BaseHTTPRequestHandler):
    reached = 0

    def do_GET(self):
        if self.path == "/reached":
            return self.answer(200, {"reached": Handler.reached})
        Handler.reached += 1
        if self.path == "/away":
            return self.answer(302, {}, f"https://localhost:{self.server.server_port}/elsewhere")
        self.answer(200, {"id": self.headers["CF-Access-Client-Id"], "path": self.path})

    def do_POST(self):
        Handler.reached += 1
        form = self.rfile.read(int(self.headers["Content-Length"])).decode()
        names = ("Origin", "Sec-Fetch-Site", "Sec-Fetch-Dest")
        self.answer(200, {"form": form, "headers": {name: self.headers[name] for name in names if self.headers[name]}})

    def answer(self, code, value, location=None):
        body = json.dumps(value).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Content-Type", "application/json; charset=utf-8")
        if location:
            self.send_header("Location", location)
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=Test", "-keyout", "ca.key", "-out", "ca.crt")
openssl("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=127.0.0.1", "-keyout", "server.key", "-out", "server.csr")
with open(f"{folder}/names", "w") as names:
    names.write("subjectAltName=DNS:localhost\n")
openssl("x509", "-req", "-in", "server.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial", "-days", "2", "-extfile", "names", "-out", "server.crt")

context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(f"{folder}/server.crt", f"{folder}/server.key")
server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
server.handle_error = lambda *_: None  # Some tests end the connection on purpose.
server.socket = context.wrap_socket(server.socket, server_side=True, do_handshake_on_connect=False)
print(server.server_port, flush=True)
server.serve_forever()

# A local file server for the UI checks: /small/* is 3 MB and fast, anything else is
# 200 MB and slow, so downloads stay running while screenshots are taken.
import http.server, time

class H(http.server.BaseHTTPRequestHandler):
    def size(self):
        return 3 * 1024 * 1024 if self.path.startswith("/small/") else 200 * 1024 * 1024

    def head(self):
        self.send_response(200)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Content-Length", str(self.size()))
        self.end_headers()

    def do_HEAD(self):
        self.head()

    def do_GET(self):
        self.head()
        n, chunk = self.size(), b"\0" * 65536
        slow = not self.path.startswith("/small/")
        try:
            for _ in range(n // len(chunk)):
                self.wfile.write(chunk)
                if slow:
                    time.sleep(0.03)
        except Exception:
            pass

    def log_message(self, *a):
        pass

http.server.ThreadingHTTPServer(("127.0.0.1", 8765), H).serve_forever()

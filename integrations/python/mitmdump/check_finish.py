import http.client
import json
import os
import shutil
import socket
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

from mitmproxy.io import FlowReader


class Endpoint(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204)
        self.end_headers()


def check_capture():
    addon = Path(__file__).resolve().with_name("record.py")
    with tempfile.TemporaryDirectory() as work, HTTPServer(("127.0.0.1", 0), Endpoint) as server:
        root = Path(work)
        outputs = root / "outputs"
        outputs.mkdir()
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        endpoint = f"http://127.0.0.1:{server.server_port}"
        args = [
            shutil.which("mitmdump"), "--mode", f"reverse:{endpoint}",
            "--listen-host", "127.0.0.1", "--listen-port", str(port),
            "-s", str(addon), "--set", "confdir=mitmproxy-config",
            "--set", f"pg_endpoint={endpoint}/sample", "--set", "pg_capture_seconds=30",
            "--set", "pg_capture_bytes=100000", "--set", "http3=false",
        ]
        with subprocess.Popen(args, cwd=work, env={**os.environ, "PG_CAPTURE_FINISH": "1"}) as tool:
            worker = threading.Thread(target=server.serve_forever)
            worker.start()
            try:
                ready = outputs / "capture.flow"
                deadline = time.monotonic() + 15
                while not ready.exists():
                    if time.monotonic() > deadline or tool.poll() is not None:
                        raise RuntimeError("recorder unavailable")
                    time.sleep(0.05)
                client = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                try:
                    client.request("GET", "/sample")
                    assert client.getresponse().status == 204
                finally:
                    client.close()
                (root / "finish.request").touch(exist_ok=False)
                assert tool.wait(timeout=10) == 0
                summary = json.loads((outputs / "capture-status.json").read_text())
                assert summary == {"count": 1, "size_bytes": ready.stat().st_size, "reason": "stop_after"}
                with ready.open("rb") as body:
                    flows = list(FlowReader(body).stream())
                assert len(flows) == 1 and flows[0].response.status_code == 204
                print(summary)
            finally:
                if tool.poll() is None:
                    tool.kill()
                    tool.wait()
                server.shutdown()
                worker.join()


if __name__ == "__main__":
    check_capture()

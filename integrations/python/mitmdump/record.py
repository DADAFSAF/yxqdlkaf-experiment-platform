"""Bounded, sanitized mitmdump flow recording for a deployment-registered endpoint."""

import asyncio
import io
import json
import os
from pathlib import Path
from urllib.parse import urlsplit

from mitmproxy import connection, ctx, http
from mitmproxy import io as mitm_io


class Capture:
    def __init__(self):
        self.file = None
        self.timer = None
        self.finish_check = None
        self.reason = ""
        self.count = 0
        self.size = 0

    def load(self, loader):
        loader.add_option("pg_endpoint", str, "", "Registered recording endpoint")
        loader.add_option("pg_capture_seconds", int, 0, "Capture duration")
        loader.add_option("pg_capture_bytes", int, 0, "Maximum published flow bytes")

    def running(self):
        self.endpoint = ctx.options.pg_endpoint
        self.route = urlsplit(self.endpoint).path or "/"
        duration = ctx.options.pg_capture_seconds
        self.limit = ctx.options.pg_capture_bytes
        if not self.endpoint or not 1 <= duration <= 300 or not 1 <= self.limit <= 100_000_000:
            self.finish("invalid_configuration")
            return
        self.file = Path("outputs/capture.flow").open("xb")
        self.timer = asyncio.get_running_loop().call_later(duration, self.finish, "duration_limit")

        if os.environ.get("PG_CAPTURE_FINISH") == "1":
            self.check_finish()

    def check_finish(self):
        if self.reason:
            return
        if Path("finish.request").is_file():
            self.finish("stop_after")
            return
        self.finish_check = asyncio.get_running_loop().call_later(0.2, self.check_finish)

    def allowed(self, flow):
        request = flow.request
        return (
            request.method in ("GET", "HEAD")
            and request.path == self.route
            and not request.raw_content
            and not any(key in request.headers for key in (
                "authorization", "proxy-authorization", "cookie", "upgrade",
            ))
        )

    def request(self, flow):
        if self.file is None or self.reason or not self.allowed(flow):
            flow.metadata["proving_ground_rejected"] = True
            flow.response = http.Response.make(403, b"not a registered capture request")

    def response(self, flow):
        if self.file is None or self.reason or flow.metadata.get("proving_ground_rejected"):
            return
        if flow.response.status_code == 101:
            return
        client = connection.Client(peername=("127.0.0.1", 0), sockname=("127.0.0.1", 0))
        server = connection.Server(address=None)
        sanitized = http.HTTPFlow(client, server)
        sanitized.request = http.Request.make(flow.request.method, self.endpoint)
        sanitized.response = http.Response.make(flow.response.status_code)
        frame = io.BytesIO()
        mitm_io.FlowWriter(frame).add(sanitized)
        data = frame.getbuffer()
        if self.size + len(data) > self.limit:
            self.finish("size_limit")
            return
        if self.file.write(data) != len(data):
            self.finish("write_error")
            return
        self.size += len(data)
        self.count += 1

    def finish(self, reason):
        if not self.reason:
            self.reason = reason
            ctx.master.shutdown()

    def done(self):
        if self.finish_check is not None:
            self.finish_check.cancel()
        if self.timer is not None:
            self.timer.cancel()
        if self.file is None:
            return
        try:
            self.file.flush()
            os.fsync(self.file.fileno())
        finally:
            self.file.close()
        if self.reason not in ("duration_limit", "size_limit", "stop_after"):
            return
        temp = Path("outputs/capture-status.partial")
        with temp.open("x", encoding="utf-8") as status:
            json.dump({"reason": self.reason, "count": self.count, "size_bytes": self.size}, status)
            status.flush()
            os.fsync(status.fileno())
        temp.replace("outputs/capture-status.json")


addons = [Capture()]
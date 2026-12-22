"""Serial replay of sanitized HTTP flows against one frozen test endpoint."""

import asyncio
import json
import os
from pathlib import Path
from urllib.parse import urlsplit

from mitmproxy import connection, ctx, http
from mitmproxy import io as mitm_io


class Replay:
    def __init__(self):
        self.active = None
        self.finished = None
        self.task = None

    def load(self, loader):
        loader.add_option("pg_replay_endpoint", str, "", "Frozen test endpoint")
        loader.add_option("pg_replay_max_entries", int, 0, "Replay entry limit")
        loader.add_option("pg_replay_timeout", int, 0, "One HTTP response deadline in seconds")

    def running(self):
        self.task = asyncio.get_running_loop().create_task(self.run())

    def read_sample(self):
        entries = []
        with Path("sample.flow").open("rb") as source:
            for candidate in mitm_io.FlowReader(source).stream():
                if len(entries) >= ctx.options.pg_replay_max_entries:
                    raise ValueError("entry_limit")
                if (
                    not isinstance(candidate, http.HTTPFlow)
                    or candidate.request.method not in ("GET", "HEAD")
                    or candidate.request.raw_content != b""
                    or candidate.request.query
                    or candidate.response is None
                    or not 200 <= candidate.response.status_code <= 599
                ):
                    raise ValueError("unsupported_flow")
                entries.append((candidate.request.method, candidate.response.status_code))
        if not entries:
            raise ValueError("empty_sample")
        return entries

    async def run(self):
        endpoint = ctx.options.pg_replay_endpoint
        target = urlsplit(endpoint)
        if (
            target.scheme not in ("http", "https")
            or not target.hostname
            or target.username is not None
            or target.query
            or target.fragment
            or not 1 <= ctx.options.pg_replay_max_entries <= 1000
            or not 1 <= ctx.options.pg_replay_timeout <= 30
        ):
            self.publish("invalid_configuration", [])
            return
        try:
            entries = self.read_sample()
        except Exception:
            self.publish("invalid_sample", [])
            return
        results = []
        reason = "finished"
        for position, (method, expected) in enumerate(entries, 1):
            client = connection.Client(peername=("127.0.0.1", 0), sockname=("127.0.0.1", 0))
            self.active = http.HTTPFlow(client, connection.Server(address=None))
            self.active.request = http.Request.make(method, endpoint, headers={"Host": target.netloc})
            self.finished = asyncio.get_running_loop().create_future()
            row = {"position": position, "expected_status": expected, "state": "unknown"}
            ctx.master.commands.call("replay.client", [self.active])
            try:
                code = await asyncio.wait_for(self.finished, ctx.options.pg_replay_timeout)
            except TimeoutError:
                code = None
            if code is not None:
                row.update(state="responded", status=code)
            results.append(row)
            if code is None:
                reason = "request_outcome_unknown"
                for offset in range(position, len(entries)):
                    results.append({"position": offset + 1, "expected_status": entries[offset][1], "state": "not_sent"})
                break
        self.publish(reason, results)

    def response(self, flow):
        if flow is self.active and not self.finished.done():
            self.finished.set_result(flow.response.status_code)

    def error(self, flow):
        if flow is self.active and not self.finished.done():
            self.finished.set_result(None)

    def publish(self, reason, rows):
        partial = Path("outputs/replay.partial")
        with partial.open("x", encoding="utf-8") as result:
            json.dump({"reason": reason, "entries": rows}, result)
            result.flush()
            os.fsync(result.fileno())
        partial.replace("outputs/replay.json")
        ctx.master.shutdown()


addons = [Replay()]

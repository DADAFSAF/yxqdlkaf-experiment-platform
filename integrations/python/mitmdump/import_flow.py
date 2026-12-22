"""Validate native flows and emit only the two observations replay requires."""

import resource
import sys

resource.setrlimit(resource.RLIMIT_AS, (512 << 20, 512 << 20))


def convert(source, target):
    from mitmproxy import connection, exceptions, http
    from mitmproxy import io as flow_io

    writer = flow_io.FlowWriter(target)
    count = 0
    try:
        while source.peek(1):
            if count >= 1000 or not source.peek(1)[:1].isdigit():
                raise ValueError
            flow = next(flow_io.FlowReader(source).stream())
            if (
                not isinstance(flow, http.HTTPFlow)
                or flow.request.method not in ("GET", "HEAD")
                or flow.request.raw_content != b""
                or flow.request.query
                or flow.response is None
                or not 200 <= flow.response.status_code <= 599
            ):
                raise ValueError
            client = connection.Client(
                peername=("127.0.0.1", 0), sockname=("127.0.0.1", 0)
            )
            clean = http.HTTPFlow(client, connection.Server(address=None))
            clean.request = http.Request.make(flow.request.method, "http://localhost/")
            clean.response = http.Response.make(flow.response.status_code)
            writer.add(clean)
            count += 1
        if not count:
            raise ValueError
    except (
        exceptions.FlowReadException,
        ValueError,
        TypeError,
        KeyError,
        AttributeError,
        StopIteration,
        OverflowError,
        IndexError,
    ):
        raise SystemExit(2) from None


if __name__ == "__main__":
    convert(sys.stdin.buffer, sys.stdout.buffer)

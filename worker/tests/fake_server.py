# SPDX-License-Identifier: Apache-2.0
"""A fake HTTP provider bound to 127.0.0.1 only. Tests never reach a real network."""

from __future__ import annotations

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Callable


class FakeProvider:
    def __init__(self, respond: Callable[[dict[str, Any]], tuple[int, dict[str, Any]]], delay_s: float = 0.0) -> None:
        self.requests: list[dict[str, Any]] = []
        self.headers: list[dict[str, str]] = []
        provider = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802 - stdlib naming
                length = int(self.headers.get("Content-Length", "0"))
                body = json.loads(self.rfile.read(length).decode("utf-8"))
                provider.requests.append({"path": self.path, "body": body})
                provider.headers.append({k: v for k, v in self.headers.items()})
                if delay_s:
                    time.sleep(delay_s)
                status, payload = respond(body)
                data = json.dumps(payload).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                if "__location__" in payload:  # lets a test answer with a redirect
                    self.send_header("Location", payload["__location__"])
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self) -> None:  # noqa: N802 - record it: a followed redirect may arrive as GET
                provider.requests.append({"path": self.path, "body": None, "method": "GET"})
                provider.headers.append({k: v for k, v in self.headers.items()})
                self.send_response(404)
                self.send_header("Content-Length", "0")
                self.end_headers()

            def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
                return

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._server.daemon_threads = True
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)

    @property
    def base_url(self) -> str:
        host, port = self._server.server_address[:2]
        return f"http://{host}:{port}"

    def __enter__(self) -> "FakeProvider":
        self._thread.start()
        return self

    def __exit__(self, *exc: object) -> None:
        self._server.shutdown()
        self._server.server_close()

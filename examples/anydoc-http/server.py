"""Synchronous OSCAR example accepting a PDF in the HTTP request body."""
import os
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, HTTPServer

import anydoc


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.headers.get_content_type() != "application/pdf":
            self.send_error(HTTPStatus.UNSUPPORTED_MEDIA_TYPE)
            return
        try:
            length = int(self.headers["Content-Length"])
        except (TypeError, ValueError):
            self.send_error(HTTPStatus.LENGTH_REQUIRED)
            return
        if not 0 < length <= 16_000_000:
            self.send_error(HTTPStatus.REQUEST_ENTITY_TOO_LARGE)
            return
        data = self.rfile.read(length)
        if len(data) != length:
            self.send_error(HTTPStatus.BAD_REQUEST)
            return
        try:
            markdown = anydoc.to_markdown_bytes(data, format="pdf").encode("utf-8")
        except anydoc.ConvertError:
            self.send_error(HTTPStatus.UNPROCESSABLE_ENTITY)
            return
        self.send_response(HTTPStatus.OK)
        self.send_header("Content-Type", "text/markdown; charset=utf-8")
        self.send_header("Content-Length", str(len(markdown)))
        self.end_headers()
        self.wfile.write(markdown)


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", int(os.environ.get("PORT", "8080"))), Handler).serve_forever()

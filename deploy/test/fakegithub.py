#!/usr/bin/env python3
"""A stand-in for GitHub releases, for testing install.sh and zmora-ctl without GitHub.

It answers the same addresses for one repository, from ROOT:
  ROOT/<tag>/<file>        the files of each release
  ROOT/releases.json       [{"tag_name": ..., "prerelease": bool, "draft": bool}, ...]
GET /OWNER/NAME/releases/download/TAG/FILE    the file
GET /OWNER/NAME/releases/latest/download/FILE 302 to the newest release that is not a
                                              prerelease or draft (as GitHub does: by
                                              order in releases.json, newest first)
GET /repos/OWNER/NAME/releases                releases.json
Usage: fakegithub.py ROOT ADDR:PORT OWNER/NAME
"""
import http.server
import json
import os
import sys
import urllib.parse

root, addr, repo = sys.argv[1], sys.argv[2], sys.argv[3]
host, port = addr.rsplit(":", 1)


def releases():
    with open(os.path.join(root, "releases.json")) as f:
        return json.load(f)


class H(http.server.BaseHTTPRequestHandler):
    def send(self, code, body=b"", ctype="application/octet-stream", headers=()):
        self.send_response(code)
        for k, v in headers:
            self.send_header(k, v)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        path = urllib.parse.urlparse(self.path).path
        web = "/" + repo + "/releases/"
        if path == "/repos/" + repo + "/releases":
            return self.send(200, json.dumps(releases()).encode(), "application/json")
        if path.startswith(web + "latest/download/"):
            name = path[len(web + "latest/download/"):]
            for r in releases():
                if not r.get("prerelease") and not r.get("draft"):
                    return self.send(302, headers=[("Location", web + "download/" + r["tag_name"] + "/" + name)])
            return self.send(404, b"Not Found")
        if path.startswith(web + "download/"):
            rest = path[len(web + "download/"):].split("/")
            if len(rest) == 2 and all(p and p not in (".", "..") for p in rest):
                f = os.path.join(root, rest[0], rest[1])
                if os.path.isfile(f):
                    with open(f, "rb") as fh:
                        return self.send(200, fh.read())
        return self.send(404, b"Not Found")

    def log_message(self, format, *args):
        sys.stderr.write("fakegithub: " + (format % args) + "\n")


http.server.ThreadingHTTPServer((host, int(port)), H).serve_forever()

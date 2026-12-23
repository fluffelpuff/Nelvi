#!/usr/bin/env python3
"""Strict Nelvi Compose smoke test against running real containers."""
import argparse
import base64
import hashlib
import os
import socket
import json
import subprocess
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


def compose_request(project, service, url):
    command = ["docker", "compose", "-p", project, "exec", "-T", service,
               "wget", "-qO-", url]
    result = subprocess.run(command, capture_output=True, text=True, timeout=12)
    if result.returncode:
        raise RuntimeError(f"{service} -> {url}: exit={result.returncode}, "
                           f"stderr={result.stderr.strip()[-400:]}")
    return json.loads(result.stdout)


def public_request(url, headers=None):
    try:
        with urlopen(Request(url, headers={"Cache-Control": "no-cache", **(headers or {})}), timeout=5) as response:
            return response.status, response.headers, response.read(2048)
    except HTTPError as exc:
        return exc.code, exc.headers, exc.read(2048)


def check_security_headers(headers):
    """Validate the headers users actually receive, not only nginx source text."""
    if headers.get('X-Frame-Options', '').upper() != 'DENY':
        raise RuntimeError('public frontend must deny framing')
    if headers.get('X-Content-Type-Options', '').lower() != 'nosniff':
        raise RuntimeError('public frontend must disable MIME sniffing')
    policy = headers.get('Content-Security-Policy', '')
    if "script-src 'self'" not in policy or 'unsafe-eval' in policy or "script-src 'self' 'unsafe-inline'" in policy:
        raise RuntimeError('main document CSP is missing or permits dynamic script execution')
    if "frame-ancestors 'none'" not in policy:
        raise RuntimeError('main document must block embedding')


def websocket_handshake(port):
    """Check a real RFC 6455 HTTP upgrade through nginx to the Go Core."""
    key = base64.b64encode(os.urandom(16)).decode('ascii')
    origin = os.environ.get('NELVI_PUBLIC_ORIGIN', f'http://localhost:{port}')
    request = (f'GET /ws HTTP/1.1\r\nHost: localhost:{port}\r\n'
               'Upgrade: websocket\r\nConnection: Upgrade\r\n'
               f'Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n'
               f'Origin: {origin}\r\n\r\n')
    with socket.create_connection(('127.0.0.1', port), timeout=5) as connection:
        connection.settimeout(5)
        connection.sendall(request.encode('ascii'))
        data = b''
        while b'\r\n\r\n' not in data and len(data) < 8192:
            chunk = connection.recv(2048)
            if not chunk:
                break
            data += chunk
    headers = data.split(b'\r\n\r\n', 1)[0].decode('latin1').split('\r\n')
    if not headers or ' 101 ' not in headers[0]:
        raise RuntimeError(f'WebSocket upgrade failed: {headers[0] if headers else "empty response"}')
    values = {}
    for line in headers[1:]:
        if ':' in line:
            name, value = line.split(':', 1)
            values[name.strip().lower()] = value.strip()
    expected = base64.b64encode(hashlib.sha1((key +
        '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').encode('ascii')).digest()).decode('ascii')
    if values.get('sec-websocket-accept') != expected:
        raise RuntimeError('WebSocket server returned an invalid upgrade accept digest')


def verify(project, port):
    for name, expected, backend_port in [("nelvi-core", "core", 8080),
                                         ("nelvi-file-service", "file-service", 8081)]:
        target = f"http://{name}:{backend_port}/health/ready"
        payload = compose_request(project, "nelvi-frontend", target)
        if payload.get("role") != expected or payload.get("status") != "ready":
            raise RuntimeError(f"{name} readiness is not healthy: {payload.get('status')!r} "
                               f"role={payload.get('role')!r}")
    base = f"http://127.0.0.1:{port}"
    status, root_headers, content = public_request(base + "/")
    content_type = root_headers.get("Content-Type", "")
    if status != 200 or "html" not in content_type or b"<html" not in content.lower():
        raise RuntimeError(f"gateway HTML check failed: status={status}, type={content_type}")
    check_security_headers(root_headers)
    status, untrusted_headers, _ = public_request(base + "/", {"Origin": "https://untrusted.example"})
    if status != 200 or untrusted_headers.get("Access-Control-Allow-Origin"):
        raise RuntimeError('public gateway allows an untrusted cross-origin request')
    status, blocked_headers, _ = public_request(base + "/_nelvi/internal/status")
    check_security_headers(blocked_headers)
    if status != 404:
        raise RuntimeError(f"internal endpoint exposed by public gateway: status={status}")
    websocket_handshake(port)
    return {"core": "passed", "file-service": "passed", "gateway": "passed",
            "websocket-upgrade": "passed",
            "internal-route-isolation": "passed", "security-headers": "passed",
            "untrusted-origin-denial": "passed"}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--project", required=True)
    parser.add_argument("--port", type=int, default=18080)
    parser.add_argument("--timeout", type=int, default=240)
    parser.add_argument("--report", default="")
    args = parser.parse_args()
    start = time.monotonic()
    last = "not started"
    result = {"type": "actual-compose-http-smoke", "status": "failed", "checks": {}, "error": ""}
    try:
        while time.monotonic() - start <= args.timeout:
            try:
                result["checks"] = verify(args.project, args.port)
                result["status"] = "passed"
                print("PASS Docker Compose live HTTP smoke: Core, File Service, WebSocket upgrade, gateway and internal route isolation")
                break
            except (RuntimeError, ValueError, TimeoutError, URLError, OSError,
                    json.JSONDecodeError, subprocess.TimeoutExpired) as exc:
                last = str(exc)
                time.sleep(3)
        else:
            result["error"] = f"timeout after {args.timeout}s: {last}"
            print("FAIL " + result["error"], file=sys.stderr)
    except Exception as exc:
        result["error"] = str(exc)
        print("FAIL " + result["error"], file=sys.stderr)
    if args.report:
        with open(args.report, "w", encoding="utf-8") as f:
            json.dump(result, f, indent=2, sort_keys=True)
            f.write("\n")
    return 0 if result["status"] == "passed" else 1


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
"""Bounded local Nelvi gateway load probe (HTTP + RFC6455 upgrades).

Only loopback can be targeted; it is not a generic traffic generator. Reports
latency percentiles, error counts and optional Docker container snapshots.
Does not authenticate or create application data, and does not assert any
production capacity from the resulting small, synthetic workload.
"""
import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
import os
from pathlib import Path
import socket
import statistics
import subprocess
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


def percentile(values, p):
    return sorted(values)[min(len(values) - 1, max(0, math.ceil(len(values) * p) - 1))] if values else 0.0


def http_probe(port, timeout):
    start = time.monotonic()
    try:
        with urlopen(Request(f"http://127.0.0.1:{port}/", headers={"Cache-Control": "no-cache"}), timeout=timeout) as response:
            response.read(4096)
            if response.status != 200 or 'html' not in response.headers.get('Content-Type', '').lower():
                raise RuntimeError(f"unexpected HTTP status or content-type: {response.status}")
        return (time.monotonic() - start) * 1000, None
    except (HTTPError, URLError, TimeoutError, OSError, RuntimeError) as exc:
        return (time.monotonic() - start) * 1000, str(exc)


def ws_probe(port, timeout):
    start = time.monotonic()
    key = base64.b64encode(os.urandom(16)).decode('ascii')
    origin = f'http://localhost:{port}'
    request = (f'GET /ws HTTP/1.1\r\nHost: localhost:{port}\r\n'
               'Upgrade: websocket\r\nConnection: Upgrade\r\n'
               f'Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n'
               f'Origin: {origin}\r\n\r\n')
    try:
        with socket.create_connection(('127.0.0.1', port), timeout=timeout) as connection:
            connection.settimeout(timeout)
            connection.sendall(request.encode('ascii'))
            data = b''
            while b'\r\n\r\n' not in data and len(data) < 8192:
                part = connection.recv(2048)
                if not part:
                    break
                data += part
        header = data.split(b'\r\n\r\n', 1)[0].decode('latin1')
        if ' 101 ' not in header.split('\r\n', 1)[0]:
            raise RuntimeError('WebSocket upgrade did not return HTTP 101')
        expected = base64.b64encode(hashlib.sha1((key +
            '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').encode('ascii')).digest()).decode('ascii')
        if f'sec-websocket-accept: {expected}'.lower() not in header.lower():
            raise RuntimeError('invalid RFC6455 Sec-WebSocket-Accept')
        return (time.monotonic() - start) * 1000, None
    except (TimeoutError, OSError, RuntimeError) as exc:
        return (time.monotonic() - start) * 1000, str(exc)


def run_probes(fn, port, count, concurrency, timeout):
    start = time.monotonic()
    with ThreadPoolExecutor(max_workers=concurrency) as executor:
        values = list(executor.map(lambda _: fn(port, timeout), range(count)))
    elapsed = time.monotonic() - start
    successes = [elapsed_ms for elapsed_ms, error in values if error is None]
    errors = [error for _, error in values if error is not None]
    return {
        'requests': count, 'concurrency': concurrency,
        'successes': len(successes), 'errors': len(errors),
        'sample_errors': errors[:5], 'duration_ms': round(elapsed * 1000, 2),
        'requests_per_second': round(count / elapsed, 2) if elapsed else 0,
        'mean_ms': round(statistics.mean(successes), 2) if successes else None,
        'p50_ms': round(percentile(successes, .5), 2) if successes else None,
        'p95_ms': round(percentile(successes, .95), 2) if successes else None,
        'p99_ms': round(percentile(successes, .99), 2) if successes else None,
        'max_ms': round(max(successes), 2) if successes else None,
    }


def docker_snapshot(project):
    """Optional instantaneous diagnostics; never confused with peak/average load."""
    if not project:
        return {'status': 'not-requested'}
    try:
        result = subprocess.run(['docker', 'compose', '-p', project, 'ps', '-q'],
                                capture_output=True, text=True, timeout=12, check=True)
        ids = [line.strip() for line in result.stdout.splitlines() if line.strip()]
        if not ids:
            return {'status': 'unavailable', 'reason': 'no running containers'}
        result = subprocess.run(['docker', 'stats', '--no-stream', '--format', '{{json .}}', *ids],
                                capture_output=True, text=True, timeout=25, check=True)
        return {'status': 'sampled', 'sampling': 'one snapshot after probes, not a peak',
                'containers': [json.loads(line) for line in result.stdout.splitlines() if line.strip()]}
    except (OSError, subprocess.CalledProcessError, subprocess.TimeoutExpired, ValueError) as exc:
        return {'status': 'unavailable', 'reason': str(exc)[:300]}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--port', type=int, default=18080)
    parser.add_argument('--http-requests', type=int, default=160)
    parser.add_argument('--ws-connections', type=int, default=24)
    parser.add_argument('--concurrency', type=int, default=8)
    parser.add_argument('--timeout', type=float, default=5.0)
    parser.add_argument('--project', default='', help='Optional Docker Compose project for resource snapshots')
    parser.add_argument('--report', default='', help='Write JSON report to file')
    args = parser.parse_args(argv)
    if not 1 <= args.port <= 65535 or not 1 <= args.http_requests <= 5000 or not 1 <= args.ws_connections <= 1000 or not 1 <= args.concurrency <= 64 or not .1 <= args.timeout <= 30:
        parser.error('probe limits: 1..5000 HTTP, 1..1000 WS, 1..64 workers, timeout 0.1..30 seconds, valid port')
    started = time.time()
    http = run_probes(http_probe, args.port, args.http_requests, args.concurrency, args.timeout)
    websocket = run_probes(ws_probe, args.port, args.ws_connections, args.concurrency, args.timeout)
    passed = http['errors'] == 0 and websocket['errors'] == 0
    result = {'type': 'nelvi-bounded-loopback-gateway-load', 'targetVersion': '1.0.0',
              'status': 'passed' if passed else 'failed', 'started_at_unix': started,
              'target': f'127.0.0.1:{args.port}', 'http': http, 'websocket_upgrades': websocket,
              'resources': docker_snapshot(args.project),
              'limitations': 'Unauthenticated gateway HTML and WebSocket handshakes only; not an authenticated user workload, sustained load test or capacity rating.'}
    if args.report:
        Path(args.report).write_text(json.dumps(result, indent=2, sort_keys=True) + '\n', encoding='utf-8')
    print(f"Nelvi local load: {result['status']}; HTTP {http['successes']}/{http['requests']} p95={http['p95_ms']}ms; WS {websocket['successes']}/{websocket['requests']} p95={websocket['p95_ms']}ms")
    return 0 if passed else 1


if __name__ == '__main__':
    sys.exit(main())

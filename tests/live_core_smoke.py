#!/usr/bin/env python3
"""Isolated end-to-end smoke test for mihomo-guard on macOS.

The test starts the explicitly supplied Mihomo binary with a temporary config,
loopback-only controller/listeners, synthetic HTTP proxies, and local probe
targets. It never reads or writes the user's serving configuration.
"""

from __future__ import annotations

import argparse
import contextlib
import http.client
import http.server
import json
import os
import re
import select
import signal
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse
from pathlib import Path
from typing import Any


class Stats:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self.requests: dict[str, int] = {}

    def hit(self, name: str) -> None:
        with self._lock:
            self.requests[name] = self.requests.get(name, 0) + 1

    def count(self, name: str) -> int:
        with self._lock:
            return self.requests.get(name, 0)

    def snapshot(self) -> dict[str, int]:
        with self._lock:
            return dict(self.requests)


STATS = Stats()
SMOKE_SWEEP_BYTES = 256 * 1024
DEFAULT_STREAM_BYTES = 4 * 1024 * 1024
DEFAULT_NODE_BYTES = 4 * DEFAULT_STREAM_BYTES


class QuietThreadingHTTPServer(http.server.ThreadingHTTPServer):
    daemon_threads = True
    download_barrier: threading.Barrier | None = None

    def handle_error(self, _request: Any, _client_address: Any) -> None:
        return


class ProbeHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    server: QuietThreadingHTTPServer

    def do_HEAD(self) -> None:
        self._respond(body=False)

    def do_GET(self) -> None:
        self._respond(body=True)

    def _respond(self, body: bool) -> None:
        path = urllib.parse.urlsplit(self.path).path
        STATS.hit("Origin " + path)
        if path == "/204":
            self.send_response(http.HTTPStatus.NO_CONTENT)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if path == "/geo":
            payload = b".google.com\n"
        elif path == "/trace":
            # Fixture text only. All requests and proxy hops stay on loopback.
            payload = b"ip=9.9.9.9\ncolo=LAX\nloc=US\nwarp=off\n"
        elif path == "/trace-after":
            payload = b"ip=1.1.1.1\ncolo=ORD\nloc=US\nwarp=off\n"
        elif path == "/download":
            if body:
                STATS.hit(f"Download {self.headers.get('Range', '')}")
                if (barrier := self.server.download_barrier) is not None:
                    barrier.wait()
            # Deliberately ignore Range. The guard must stop at its own cap.
            length = 8 * 1024 * 1024
            self.send_response(http.HTTPStatus.OK)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(length))
            self.send_header("Connection", "close")
            self.end_headers()
            if body:
                chunk = b"x" * 16384
                with contextlib.suppress(BrokenPipeError, ConnectionResetError):
                    for _ in range(length // len(chunk)):
                        self.wfile.write(chunk)
            return
        else:
            payload = b"not found"
            self.send_response(http.HTTPStatus.NOT_FOUND)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            if body:
                self.wfile.write(payload)
            return
        self.send_response(http.HTTPStatus.OK)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Content-Length", str(len(payload)))
        self.send_header("Connection", "close")
        self.end_headers()
        if body:
            with contextlib.suppress(BrokenPipeError, ConnectionResetError):
                self.wfile.write(payload)

    def log_message(self, *_args: Any) -> None:
        return


class ProxyServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(
        self, address: tuple[str, int], name: str, delay: float, probe_delay: float = 0.0
    ):
        self.proxy_name = name
        self.chunk_delay = delay
        self.probe_delay = probe_delay
        self.probe_port = 0
        super().__init__(address, ProxyHandler)

    def handle_error(self, _request: Any, _client_address: Any) -> None:
        return


class ProxyHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_CONNECT(self) -> None:
        STATS.hit(self.server.proxy_name)  # type: ignore[attr-defined]
        try:
            host, port = split_host_port(self.path)
            upstream = socket.create_connection((host, port), timeout=3)
        except (OSError, ValueError):
            self.send_error(http.HTTPStatus.BAD_GATEWAY)
            return
        with upstream:
            if port == self.server.probe_port and self.server.probe_delay:  # type: ignore[attr-defined]
                time.sleep(self.server.probe_delay)  # type: ignore[attr-defined]
            self.send_response(http.HTTPStatus.OK, "Connection Established")
            self.end_headers()
            relay(
                self.connection,
                upstream,
                self.server.chunk_delay,  # type: ignore[attr-defined]
            )

    def do_HEAD(self) -> None:
        self._forward(body=False)

    def do_GET(self) -> None:
        self._forward(body=True)

    def _forward(self, body: bool) -> None:
        STATS.hit(self.server.proxy_name)  # type: ignore[attr-defined]
        parsed = urllib.parse.urlsplit(self.path)
        if parsed.scheme not in ("http", ""):
            self.send_error(http.HTTPStatus.BAD_REQUEST)
            return
        host = parsed.hostname or self.headers.get("Host", "").split(":", 1)[0]
        port = parsed.port or 80
        path = urllib.parse.urlunsplit(("", "", parsed.path or "/", parsed.query, ""))
        if (
            parsed.path == "/204"
            and parsed.port == self.server.probe_port  # type: ignore[attr-defined]
            and self.server.probe_delay  # type: ignore[attr-defined]
        ):
            time.sleep(self.server.probe_delay)  # type: ignore[attr-defined]
        headers = {
            key: value
            for key, value in self.headers.items()
            if key.lower() not in {"connection", "proxy-connection", "proxy-authorization", "host"}
        }
        upstream = http.client.HTTPConnection(host, port, timeout=3)
        try:
            upstream.request(self.command, path, headers=headers)
            response = upstream.getresponse()
            self.send_response(response.status, response.reason)
            for key, value in response.getheaders():
                if key.lower() not in {"connection", "proxy-connection", "transfer-encoding"}:
                    self.send_header(key, value)
            self.send_header("Connection", "close")
            self.end_headers()
            if body:
                while chunk := response.read(4096):
                    self.wfile.write(chunk)
                    self.wfile.flush()
                    if self.server.chunk_delay:  # type: ignore[attr-defined]
                        time.sleep(self.server.chunk_delay)  # type: ignore[attr-defined]
        except (BrokenPipeError, ConnectionResetError, OSError):
            pass
        finally:
            upstream.close()

    def log_message(self, *_args: Any) -> None:
        return


def split_host_port(value: str) -> tuple[str, int]:
    if value.startswith("["):
        host, _, port = value[1:].partition("]:")
    else:
        host, _, port = value.rpartition(":")
    if not host or not port:
        raise ValueError(value)
    return host, int(port)


def relay(client: socket.socket, upstream: socket.socket, delay: float) -> None:
    def pump(source: socket.socket, destination: socket.socket, chunk_delay: float) -> None:
        try:
            while True:
                data = source.recv(4096)
                if not data:
                    return
                destination.sendall(data)
                if chunk_delay:
                    time.sleep(chunk_delay)
        except (BrokenPipeError, ConnectionResetError, OSError):
            return
        finally:
            with contextlib.suppress(OSError):
                destination.shutdown(socket.SHUT_WR)

    upload = threading.Thread(target=pump, args=(client, upstream, 0.0), daemon=True)
    upload.start()
    pump(upstream, client, delay)


def free_port() -> int:
    with socket.socket() as holder:
        holder.bind(("127.0.0.1", 0))
        return holder.getsockname()[1]


def controller(port: int, secret: str, method: str, path: str, body: Any = None) -> Any:
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=2)
    headers = {"Authorization": f"Bearer {secret}", "Accept": "application/json"}
    payload = None
    if body is not None:
        payload = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    try:
        connection.request(method, path, body=payload, headers=headers)
        response = connection.getresponse()
        data = response.read()
        if response.status < 200 or response.status >= 300:
            raise AssertionError(f"controller {method} {path}: {response.status} {data!r}")
        return json.loads(data) if data else None
    finally:
        connection.close()


def selection(port: int, secret: str, name: str) -> str:
    escaped = urllib.parse.quote(name, safe="")
    return controller(port, secret, "GET", f"/proxies/{escaped}")["now"]


def select_proxy(port: int, secret: str, group: str, node: str) -> None:
    escaped = urllib.parse.quote(group, safe="")
    controller(port, secret, "PUT", f"/proxies/{escaped}", {"name": node})


def request_through_proxy(proxy_port: int, origin_port: int, path: str = "/204") -> None:
    connection = http.client.HTTPConnection("127.0.0.1", proxy_port, timeout=3)
    try:
        connection.request("GET", f"http://127.0.0.1:{origin_port}{path}")
        response = connection.getresponse()
        response.read()
        if response.status != http.HTTPStatus.NO_CONTENT:
            raise AssertionError(
                f"route through listener {proxy_port} returned {response.status}"
            )
    finally:
        connection.close()


def wait_for_core(process: subprocess.Popen[bytes], port: int, secret: str, log: Path) -> None:
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise AssertionError(f"isolated Mihomo exited with {process.returncode}:\n{log.read_text(errors='replace')}")
        try:
            version = controller(port, secret, "GET", "/version")
            # The controller can answer /version before the file provider
            # replaces its COMPATIBLE placeholder with the fixture nodes.
            managed = controller(port, secret, "GET", "/proxies/Managed")
            if version.get("version") and "Node Slow" in managed.get("all", []):
                return
        except (OSError, AssertionError, json.JSONDecodeError):
            pass
        time.sleep(0.05)
    raise AssertionError(f"isolated Mihomo did not start:\n{log.read_text(errors='replace')}")


def guard_environment() -> dict[str, str]:
    environment = os.environ.copy()
    for name in (
        "HTTP_PROXY",
        "HTTPS_PROXY",
        "ALL_PROXY",
        "http_proxy",
        "https_proxy",
        "all_proxy",
    ):
        environment.pop(name, None)
    environment["NO_PROXY"] = "*"
    return environment


def run_guard(guard: Path, *arguments: str) -> str:
    completed = subprocess.run(
        [str(guard), *arguments],
        check=False,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        env=guard_environment(),
        timeout=30,
        text=True,
    )
    if completed.returncode != 0:
        raise AssertionError(
            f"mihomo-guard {' '.join(arguments)} exited {completed.returncode}:\n{completed.stdout}"
        )
    return completed.stdout


def run_guard_failure(guard: Path, *arguments: str) -> str:
    completed = subprocess.run(
        [str(guard), *arguments],
        check=False,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        env=guard_environment(),
        timeout=30,
        text=True,
    )
    if completed.returncode == 0:
        raise AssertionError(
            f"mihomo-guard {' '.join(arguments)} unexpectedly succeeded:\n{completed.stdout}"
        )
    return completed.stdout


def start_daemon(guard: Path, config: Path) -> subprocess.Popen[str]:
    return subprocess.Popen(
        [str(guard), "daemon", "-c", str(config)],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        env=guard_environment(),
        text=True,
    )


def stop_daemon(process: subprocess.Popen[str]) -> str:
    process.send_signal(signal.SIGINT)
    try:
        output, _ = process.communicate(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        output, _ = process.communicate(timeout=2)
        raise AssertionError(f"daemon did not stop after SIGINT:\n{output}")
    if process.returncode != 0:
        raise AssertionError(f"daemon SIGINT exit {process.returncode}:\n{output}")
    return output


def run_recovery_daemon(
    guard: Path,
    config: Path,
    controller_port: int,
    secret: str,
    target_group: str,
    failed_node: str,
    follower_group: str = "",
    stable_groups: dict[str, str] | None = None,
) -> str:
    stable_groups = stable_groups or {}
    process = start_daemon(guard, config)
    deadline = time.monotonic() + 6
    recovered = ""
    while time.monotonic() < deadline:
        if process.poll() is not None:
            output, _ = process.communicate()
            raise AssertionError(f"recovery daemon exited before failover:\n{output}")
        current = selection(controller_port, secret, target_group)
        follower = (
            selection(controller_port, secret, follower_group) if follower_group else current
        )
        observed = {
            group: selection(controller_port, secret, group) for group in stable_groups
        }
        changed = {
            group: (expected, observed[group])
            for group, expected in stable_groups.items()
            if observed[group] != expected
        }
        if changed:
            process.kill()
            output, _ = process.communicate(timeout=2)
            raise AssertionError(
                f"recovery of {target_group!r} changed unrelated selectors {changed}:\n{output}"
            )
        if current != failed_node and follower == current:
            recovered = current
            break
        time.sleep(0.04)
    if not recovered:
        process.kill()
        output, _ = process.communicate(timeout=2)
        raise AssertionError(
            f"daemon did not recover unreachable selector {target_group!r}:\n{output}"
        )
    stop_daemon(process)
    return recovered


def interrupt_active_bench(guard: Path, config: Path) -> str:
    origin_before = STATS.count("Origin /download")
    process = subprocess.Popen(
        [str(guard), "bench", "-c", str(config), "--node", "Node Slow"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        env=guard_environment(),
        text=True,
    )
    deadline = time.monotonic() + 4
    while STATS.count("Origin /download") == origin_before:
        if process.poll() is not None:
            output, _ = process.communicate()
            raise AssertionError(f"bench exited before its download began:\n{output}")
        if time.monotonic() >= deadline:
            process.kill()
            output, _ = process.communicate()
            raise AssertionError(f"bench did not begin a download:\n{output}")
        time.sleep(0.01)
    # The running node must be visible before the transfer finishes or Ctrl+C.
    assert process.stdout is not None
    if not select.select([process.stdout], [], [], 0.5)[0]:
        process.kill()
        process.communicate()
        raise AssertionError("no live progress while bench was downloading")
    progress = os.read(process.stdout.fileno(), 16384).decode()
    if "0/1" not in progress or "测速中 Node Slow" not in progress:
        process.kill()
        process.communicate()
        raise AssertionError(f"running node missing from initial progress:\n{progress}")
    time.sleep(0.08)
    process.send_signal(signal.SIGINT)
    try:
        output, _ = process.communicate(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        output, _ = process.communicate(timeout=2)
        raise AssertionError(f"bench did not stop after SIGINT:\n{output}")
    if process.returncode != 0:
        raise AssertionError(f"cancelled bench exit {process.returncode}:\n{output}")
    return progress + output


def write_core_config(
    path: Path,
    controller_port: int,
    listener_port: int,
    stale_listener_port: int,
    selector_listener_port: int,
    chain_listener_port: int,
    ordinary_listener_port: int,
    direct_listener_port: int,
    secret: str,
    proxies: dict[str, int],
) -> None:
    dead, slow, fast, manual, exit_proxy, hk_dead, hk_slow, tw_fast = (
        proxies["Node Dead"],
        proxies["Node Slow"],
        proxies["Node Fast"],
        proxies["Node Manual"],
        proxies["Exit Proxy"],
        proxies["HK Dead"],
        proxies["HK Slow"],
        proxies["TW Fast"],
    )
    provider_path = path.parent / "serving-provider.yaml"
    provider_path.write_text(
        json.dumps(
            {
                "proxies": [
                    {
                        "name": "Node Dead",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": dead,
                    },
                    {
                        "name": "Node Slow",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": slow,
                    },
                    {
                        "name": "Node Fast",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": fast,
                    },
                    {
                        "name": "Node Manual",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": manual,
                    },
                    {
                        "name": "HK Dead",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": hk_dead,
                    },
                    {
                        "name": "HK Slow",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": hk_slow,
                    },
                    {
                        "name": "TW Fast",
                        "type": "http",
                        "server": "127.0.0.1",
                        "port": tw_fast,
                    },
                ]
            }
        )
    )
    path.write_text(
        f"""external-controller: 127.0.0.1:{controller_port}
secret: {json.dumps(secret)}
allow-lan: false
mode: rule
log-level: silent
ipv6: false
geo-auto-update: false
profile:
  store-selected: false
dns:
  enable: false
proxies:
  - {{name: Chain, type: http, server: 127.0.0.1, port: {exit_proxy}, dialer-proxy: Managed}}
  - {{name: Local Alpha, type: http, server: 127.0.0.1, port: {slow}}}
  - {{name: Local Beta, type: http, server: 127.0.0.1, port: {fast}}}
proxy-providers:
  synthetic:
    type: file
    path: ./serving-provider.yaml
proxy-groups:
  - {{name: Managed, type: select, use: [synthetic], filter: '^Node (Dead|Slow|Fast)$'}}
  - {{name: Mirror, type: select, use: [synthetic], filter: '^Node (Dead|Slow|Fast)$'}}
  - {{name: 'HK/TW', type: select, use: [synthetic], filter: '^(HK Dead|HK Slow|TW Fast)$'}}
  - {{name: Other Region, type: select, use: [synthetic], filter: '^Node Manual$'}}
  - {{name: Local choices, type: select, proxies: [Local Alpha, Local Beta]}}
  - {{name: '🌐 普通选线', type: select, use: [synthetic], filter: '^Node (Slow|Manual)$'}}
  - {{name: '🧭 自动选线', type: url-test, use: [synthetic], filter: '^Node Manual$', url: 'http://127.0.0.1:1/204', interval: 3600, lazy: true}}
  - {{name: mi-guard-bench, type: select, use: [synthetic]}}
  - {{name: stale-live-bench, type: select, use: [synthetic]}}
listeners:
  - {{name: ordinary-flight, type: mixed, listen: 127.0.0.1, port: {ordinary_listener_port}, proxy: '🌐 普通选线'}}
  - {{name: direct-flight, type: mixed, listen: 127.0.0.1, port: {direct_listener_port}, proxy: DIRECT}}
  - name: mi-guard-bench-listener
    type: mixed
    listen: 127.0.0.1
    port: {listener_port}
    proxy: mi-guard-bench
  - name: stale-route-listener
    type: mixed
    listen: 127.0.0.1
    port: {stale_listener_port}
    proxy: stale-live-bench
  - name: selector-route-listener
    type: mixed
    listen: 127.0.0.1
    port: {selector_listener_port}
    proxy: HK/TW
  - name: legacy-chain-route-listener
    type: mixed
    listen: 127.0.0.1
    port: {chain_listener_port}
    proxy: Chain
rules:
  - MATCH,DIRECT
"""
    )


def write_guard_config(
    path: Path,
    core: Path,
    core_config: Path,
    controller_port: int,
    listener_port: int,
    secret: str,
    origin_port: int,
    history: Path,
    *,
    bench_bytes_per_stream: int | None = SMOKE_SWEEP_BYTES,
    bench_streams: int = 1,
    monthly_bytes: int = 134217728,
    heartbeat_interval: str = "30s",
    heartbeat_timeout: str = "1s",
    liveness_port: int | None = None,
    latency_outlier_factor: float = 0,
) -> None:
    origin = f"http://127.0.0.1:{origin_port}"
    liveness = f"http://127.0.0.1:{liveness_port or origin_port}"
    # Omitting the new keys reproduces the YAML written by older installations.
    bench_settings = "streams_per_node: 1" if bench_bytes_per_stream is None else (
        f"bench_streams: {bench_streams}\n  bench_bytes_per_stream: {bench_bytes_per_stream}"
    )
    path.write_text(
        f"""mihomo:
  controller: http://127.0.0.1:{controller_port}
  secret: {json.dumps(secret)}
  config_path: {json.dumps(str(core_config))}
  stable_binary: {json.dumps(str(core))}
  test_group: mi-guard-bench
  test_proxy: http://127.0.0.1:{listener_port}
schedule:
  heartbeat_interval: {heartbeat_interval}
  heartbeat_timeout: {heartbeat_timeout}
  heartbeat_failures: 2
  full_interval: 12h
  active_interval: 0s
  recheck_delay: 1s
  cooldown: 1s
  geo_interval: 5m
speedtest:
  url: {origin}/download
  liveness_url: {liveness}/204
  geo_url: {origin}/geo
  trace_url: {origin}/trace
  timeout: 2s
  {bench_settings}
  sweep_bytes: {SMOKE_SWEEP_BYTES}
  quick_bytes: 16384
  confirm_bytes: 65536
  monthly_bytes: {monthly_bytes}
  billing_day: 1
selection:
  severe_drop_pct: 20
  near_best_pct: 20
  latency_outlier_factor: {latency_outlier_factor}
  slow_confirmations: 2
  sync_direct_on_warp_switch: true
  follow_groups: {{Managed: Mirror}}
  max_sample_age: 36h
history:
  file: {json.dumps(str(history))}
  samples_per_node: 50
notifications:
  enabled: false
  summary: false
  switch: false
  helper: {json.dumps(str(path.parent / 'unused.app'))}
groups:
  - name: Managed
    chain: Chain
    exclude_regex: "^$"
  - name: HK/TW
    mode: selector
    exclude_regex: "^$"
"""
    )


def assert_names(output: str, *names: str) -> None:
    missing = [name for name in names if name not in output]
    if missing:
        raise AssertionError(f"command output missing {missing}:\n{output}")


def check_egress(
    guard: Path, config: Path, port: int, secret: str, initial: dict[str, str]
) -> None:
    args = ["egress", "-c", str(config)]
    traces = STATS.count("Origin /trace")
    downloads = STATS.count("Origin /download")
    targets = {g["name"]: g for g in json.loads(run_guard(guard, *args, "--list"))["groups"]}
    assert targets["Managed"]["chain"] == "Chain"
    assert targets["Managed"]["nodes"] == ["Node Slow"]
    assert "Node Fast" in targets["Mirror"]["nodes"]
    assert STATS.count("Origin /trace") == traces
    run_guard_failure(guard, *args, "-g", "Managed", "--node", "Node Fast")
    assert STATS.count("Origin /trace") == traces

    for group, node, chain, hops in (
        ("Managed", "", "Chain", ["Node Slow", "Exit Proxy"]),
        ("Mirror", "", "", ["Node Slow"]),
        ("Mirror", "Node Fast", "", ["Node Fast"]),
    ):
        previous = {hop: STATS.count(hop) for hop in hops}
        extra = ["--node", node] if node else []
        sample = json.loads(run_guard(guard, *args, "-g", group, *extra))
        assert (sample["group"], sample["chain"], sample["node"]) == (group, chain, node or "Node Slow")
        assert (sample["ip"], sample["country"], sample["colo"], sample["warp"]) == ("9.9.9.9", "US", "LAX", "off")
        assert all(STATS.count(hop) > previous[hop] for hop in hops), "trace did not traverse the expected proxy hops"
        assert all(selection(port, secret, g) == current for g, current in initial.items()), "egress changed a selection"
    assert STATS.count("Origin /trace") == traces + 3
    assert STATS.count("Origin /download") == downloads
    rows = {g["name"]: g for g in json.loads(run_guard(guard, "history", "-c", str(config)))["groups"]}
    assert rows["Mirror"]["egress"]["node"] == "Node Slow", "an alternate candidate replaced the current observation"
    assert rows["Managed"]["egress"]["chain"] == "Chain"

    # Exercise the combined query through real Mihomo trackers. A tiny budget
    # keeps the smoke test offline and must leave the independent trace readable.
    limited = config.with_name("egress-tiny-budget.yaml")
    settings, replacements = re.subn(r"(?m)^  monthly_bytes: \d+$", "  monthly_bytes: 128", config.read_text())
    assert replacements == 1
    limited.write_text(settings)
    for group in ("Mirror", "Managed"):
        result = json.loads(run_guard(guard, "egress", "-c", str(limited), "-g", group, "--google-country"))
        assert (result["ip"], result["country"], result["node"]) == ("9.9.9.9", "US", "Node Slow")
        assert (result["google"]["status"], result["google"]["reason"]) == ("unknown", "budget")
        assert all(selection(port, secret, g) == current for g, current in initial.items())

    atlas = ["exit-map", "-c", str(limited)]
    traces = STATS.count("Origin /trace")
    catalog = json.loads(run_guard(guard, *atlas))
    assert catalog["online"] and catalog["changes"] == []
    assert sum(row["name"] == "Node Slow" and "chain" not in row for row in catalog["nodes"]) == 1
    run_guard_failure(guard, *atlas, "--survey", "-g", "Mirror")
    assert STATS.count("Origin /trace") == traces, "map or unaffordable survey issued a trace"
    replacement = config.with_name("egress-replacement.yaml")
    replacement.write_text(settings.replace("/trace\n", "/trace-after\n"))
    for node in ("Node Fast", "Node Slow", "Node Slow"):
        run_guard(guard, "egress", "-c", str(replacement), "-g", "Mirror", "--node", node)
    changed = json.loads(run_guard(guard, *atlas))
    assert len(changed["changes"]) == 1, changed["changes"]
    event = changed["changes"][0]
    assert event["before"] == "9.9.9.9" and event["after"] == "1.1.1.1"
    assert {m["current"]["node"] for m in event["members"]} == {"Node Slow", "Node Fast"}
    assert json.loads(run_guard(guard, *atlas, "--event", event["id"]))["changes"][0] == event
    assert any(row.get("chain") == "Chain" and row["trace"]["ip"] == "9.9.9.9" for row in changed["nodes"])
    assert STATS.count("Origin /trace-after") == 3 and STATS.count("Origin /download") == downloads
    assert all(selection(port, secret, g) == current for g, current in initial.items())


def check_primary_controls(guard: Path, source: Path, port: int, secret: str) -> dict:
    """Exercise the selector-first path only on the synthetic loopback core."""
    config = source.with_name("primary-check.yaml")
    text = source.read_text().split("groups:\n  - name: Managed")[0]
    text = text.replace("sync_direct_on_warp_switch: true", "sync_direct_on_warp_switch: false")
    text = text.replace("follow_groups: {Managed: Mirror}", "follow_groups: {}")
    text = text.replace("map-action-history.json", "primary-history.json")
    config.write_text(text + """groups:
  - name: Mirror
    mode: selector
    follow_group: Managed
    exclude_regex: '^Node (Dead|Fast)$'
""")
    for group in ("Mirror", "Managed"):
        select_proxy(port, secret, group, "Node Fast")
    initial_bench = selection(port, secret, "mi-guard-bench")
    run_guard(guard, "validate", "-c", str(config))
    control = ("control", "-c", str(config), "-g", "Mirror", "--mode")
    run_guard_failure(guard, *control, "pin", "--for", "1h", "--expected", "Node Slow")
    pinned = json.loads(run_guard(guard, *control, "pin", "--for", "1h", "--expected", "Node Fast"))
    assert pinned["node"] == "Node Fast" and pinned["mode"] == "pin"
    run_guard(guard, *control, "pause")
    snapshot = json.loads(run_guard(guard, "history", "-c", str(config)))
    assert snapshot["groups"][0]["control"]["mode"] == "pause"
    assert snapshot["groups"][0]["followGroup"] == "Managed"
    assert selection(port, secret, "Mirror") == selection(port, secret, "Managed") == "Node Fast"
    run_guard(guard, *control, "resume")
    output = run_guard(guard, "bench", "-c", str(config), "-g", "Mirror", "--apply")
    assert "Node Fast" in output and "Node Slow" in output
    assert selection(port, secret, "Mirror") == selection(port, secret, "Managed") == "Node Slow"
    assert selection(port, secret, "mi-guard-bench") == initial_bench
    snapshot = json.loads(run_guard(guard, "history", "-c", str(config)))
    assert {row["node"] for row in snapshot["samples"]} >= {"Node Fast", "Node Slow"}
    decision = snapshot["decisions"][0]
    assert any(c["node"] == "Node Fast" and c.get("validation") == "probeOnly" for c in decision["candidates"])
    return {"primary": "Mirror", "follower": "Managed", "choice": "Node Slow"}


def check_affinity(guard: Path, source: Path, port: int, secret: str, listener: int, origin: int) -> dict:
    """Distinguish the reference selector, proposed exit and real connection path."""
    anchor = "🌐 普通选线"
    config = source.with_name("affinity.yaml")
    text = source.read_text().split("groups:\n  - name: Managed")[0]
    text = text.replace("follow_groups: {Managed: Mirror}", "follow_groups: {}")
    text = text.replace("map-action-history.json", "affinity-history.json")
    # Both local proxies belong in the band regardless of the test machine's speed.
    text = text.replace("near_best_pct: 20", "near_best_pct: 100")
    config.write_text(text + f"""groups:
  - name: {anchor}
    mode: selector
    ip_affinity: current
  - name: Mirror
    mode: selector
    ip_affinity: {anchor}
""")
    run_guard(guard, "validate", "-c", str(config))
    original = selection(port, secret, "mi-guard-bench")
    select_proxy(port, secret, anchor, "Node Manual")
    select_proxy(port, secret, "Mirror", "Node Dead")
    other = source.with_name("affinity-other.yaml")
    other.write_text(config.read_text().replace("/trace\n", "/trace-after\n"))
    distinct = json.loads(run_guard(guard, "egress", "-c", str(other), "-g", "Mirror", "--node", "Node Fast"))
    assert distinct["ip"] == "1.1.1.1"
    run_guard(guard, "bench", "-c", str(config), "-g", "Mirror", "--apply")
    assert selection(port, secret, "Mirror") == "Node Slow"
    assert selection(port, secret, anchor) == "Node Manual"
    assert selection(port, secret, "mi-guard-bench") == original
    history = json.loads(run_guard(guard, "history", "-c", str(config)))
    assert history["groups"][1]["ipAffinity"] == anchor
    assert "同 IP" in history["decisions"][0]["reason"]
    tunnel = http.client.HTTPConnection("127.0.0.1", listener, timeout=4)
    try:
        tunnel.set_tunnel("127.0.0.1", origin)
        tunnel.request("GET", "/204")
        response = tunnel.getresponse()
        assert response.status == 204
        response.read()
        frame = json.loads(run_guard(guard, "flights", "--connections", "-c", str(config)))
        row = next(r for r in frame["live"] if r["hops"] == [anchor, "Node Manual"])
        assert row["observedExit"]["ip"] == "9.9.9.9"
        assert "entryIP" not in row, "loopback peers must never appear as public entries"
        assert any(c["routeID"] == row["id"] for c in frame["activity"]["connections"])
        summary = json.loads(run_guard(guard, "flights", "-c", str(config)))
        assert "activity" not in summary and all("observedExit" not in r for r in summary["live"])
        assert all("entryIP" not in r for r in summary["live"])
    finally:
        tunnel.close()
    return {"selected": "Node Slow", "reference": "Node Manual", "flight": "matched"}


def check_map_actions(guard: Path, config: Path, port: int, secret: str) -> dict:
    def request(op, group="Chain", *, node=None, token=None, failure=False, source=config):
        args = [str(guard), "map-action", "-c", str(source), "-g", group, "--op", op]
        if node is not None:
            args.extend(["--node", node])
        if token is not None:
            args.extend(["--token", token])
        result = subprocess.run(args, capture_output=True, text=True, env=guard_environment(), timeout=45)
        events = [json.loads(line) for line in result.stdout.splitlines()]
        if not events or any(e.get("schema") != "map-action/v1" for e in events):
            raise AssertionError(f"map-action {op} produced an invalid response: {result.stdout} {result.stderr}")
        if (result.returncode != 0) != failure:
            raise AssertionError(f"map-action {op} exit {result.returncode}: {events[-1]}")
        if op != "plan" and events[-1].get("event") != "result":
            raise AssertionError(f"map-action {op} did not finish: {events}")
        return events

    def current():
        return {name: selection(port, secret, name) for name in ("Managed", "Mirror", "mi-guard-bench")}

    for group in ("Managed", "Mirror"):
        select_proxy(port, secret, group, "Node Slow")
    initial = current()
    before_plan = STATS.count("Origin /download")
    plan = request("plan")[-1]
    if (plan["group"], plan["current"], plan["follower"]["group"]) != ("Managed", "Node Slow", "Mirror"):
        raise AssertionError(f"chain and follower plan did not match live state: {plan}")
    if plan["groupBytes"] != len(plan["nodes"]) * plan["benchStreams"] * plan["bytesPerStream"]:
        raise AssertionError(f"group test cap does not match the displayed profile: {plan}")
    request("plan", group="Manag", failure=True)
    if current() != initial or STATS.count("Origin /download") != before_plan:
        raise AssertionError("preview touched a selector or downloaded data")
    # Real local controller and trace, no external request. A matching Trace
    # must never authorize either selector when the Google budget is missing.
    protected = config.with_name("protected-actions.yaml")
    settings = config.read_text().replace("selection:\n", "selection:\n  google_country: {Managed: US, Mirror: US}\n")
    settings, n = re.subn(r"(?m)^  monthly_bytes: \d+$", "  monthly_bytes: 128", settings)
    assert n == 1
    protected.write_text(re.sub(r"(?m)^  file: .*?$", "  file: protected-ledger.json", settings))
    for group in ("Chain", "Mirror"):
        preview = request("plan", group, source=protected)[-1]
        assert preview["googleCountry"] == "US" and "follower" not in preview
        assert preview["countryReserve"] > preview["remainingBytes"]
        denied = request("select", group, node="Node Fast", token=preview["token"], failure=True, source=protected)[-1]
        assert denied["error"]["code"] == "country-blocked", denied
        assert current() == initial and STATS.count("Origin /download") == before_plan
    blocked = json.loads(run_guard(guard, "history", "-c", str(protected)))
    assert len(blocked["decisions"]) == 2
    for event in blocked["decisions"]:
        assert event["expectedCountry"] == "US"
        assert event["candidates"][0]["google"]["reason"] == "budget"
    assert {row["name"] for row in blocked["groups"] if row.get("expectedCountry") == "US"} == {"Managed", "Mirror"}
    automatic = request("plan", group="🧭 自动选线")[-1]
    if automatic["selectableNodes"] or not automatic["nodes"]:
        raise AssertionError("automatic group should offer testing only")

    quick_events = request("quick", node="Node Fast", token=plan["token"])
    quick = quick_events[-1]["samples"]
    if len(quick) != 1 or quick[0]["node"] != "Node Fast" or not 0 < quick[0]["bytes"] <= plan["quickBytes"]:
        raise AssertionError(f"single-node test returned an unexpected measurement: {quick}")
    if not any(e.get("event") == "progress" for e in quick_events) or current() != initial:
        raise AssertionError("a quick test lost progress or leaked its selector change")

    # A non-managed selector with one healthy member exercises the full manual profile.
    group_plan = request("plan", group="Other Region")[-1]
    group_events = request("bench", group="Other Region", token=group_plan["token"])
    scanned = group_events[-1]["samples"]
    if {s["node"] for s in scanned} != set(group_plan["nodes"]) or current() != initial:
        raise AssertionError(f"group benchmark changed a route or missed a member: {group_events}")
    if not 0 < sum(s["bytes"] for s in scanned) <= group_plan["groupBytes"]:
        raise AssertionError("group benchmark exceeded its approved cap")

    plan = request("plan")[-1]
    select_proxy(port, secret, "Managed", "Node Fast")
    stale = request("select", node="Node Fast", token=plan["token"], failure=True)[-1]
    if stale["status"] != "stale" or current()["Mirror"] != "Node Slow":
        raise AssertionError(f"old preview affected the follower: {stale}")
    select_proxy(port, secret, "Managed", "Node Slow")

    plan = request("plan")[-1]
    before_switch = STATS.count("Origin /download")
    switched = request("select", node="Node Fast", token=plan["token"])[-1]
    if {s["group"]: s["action"] for s in switched["selections"]} != {"Managed": "switched", "Mirror": "switched"}:
        raise AssertionError(f"explicit choice did not report both groups: {switched}")
    if current() != {**initial, "Managed": "Node Fast", "Mirror": "Node Fast"}:
        raise AssertionError("manual action results did not match actual selectors")
    plan = request("plan")[-1]
    held = request("select", node="Node Fast", token=plan["token"])[-1]
    if held["selections"][0]["action"] != "kept" or STATS.count("Origin /download") != before_switch:
        raise AssertionError("keeping the selected node downloaded data or lost its result")
    ledger = json.loads(run_guard(guard, "history", "-c", str(config)))
    manual = [d for d in ledger["decisions"] if d["trigger"] == "manualSelect"]
    if not any(d["source"] == "manual" and d["action"] == "switched" and d["after"] == "Node Fast" for d in manual):
        raise AssertionError("the explicit switch was absent from manual decision history")
    local_plan = request("plan", group="Local choices")[-1]
    if local_plan["nodes"] or set(local_plan["selectableNodes"]) != {"Local Alpha", "Local Beta"}:
        raise AssertionError("manual choices incorrectly depended on speed-test membership")
    local_result = request("select", group="Local choices", node="Local Beta", token=local_plan["token"])[-1]
    if local_result["selections"][0]["action"] != "switched" or selection(port, secret, "Local choices") != "Local Beta":
        raise AssertionError(f"local group selection did not reach the live core: {local_result}")
    return {"quick_bytes": quick[0]["bytes"], "bench_nodes": len(scanned), "stale": stale["status"],
            "primary": switched["selections"][0]["after"], "follower": switched["selections"][1]["after"]}


def check_live_flights(guard: Path, config: Path, origin: int, listeners: dict[str, int]) -> None:
    with contextlib.ExitStack() as stack:
        tunnels = []
        for port in listeners.values():
            tunnel = http.client.HTTPConnection("127.0.0.1", port, timeout=4)
            stack.callback(tunnel.close)
            tunnel.set_tunnel("127.0.0.1", origin)
            tunnel.request("GET", "/204")
            reply = tunnel.getresponse()
            if reply.status != 204:
                raise AssertionError(f"fixture tunnel returned {reply.status}")
            reply.read()
            tunnels.append(tunnel)
        reader = subprocess.Popen(
            [str(guard), "flights", "--connections", "--watch", "-c", str(config)],
            stdout=subprocess.PIPE, env=guard_environment(), text=True,
        )
        try:
            def frame() -> dict[str, Any]:
                assert reader.stdout is not None
                if not select.select([reader.stdout], [], [], 8)[0]:
                    raise AssertionError("no live flight frame")
                return json.loads(reader.stdout.readline())

            first = frame()
            active = first["activity"]
            routes = {row["id"]: row.get("hops", []) for row in first["live"]}
            seen = {hop for item in active["connections"] if item["destination"].endswith(f":{origin}")
                    for hop in routes[item["routeID"]]}
            if not set(listeners).issubset(seen) or active["intervalSeconds"] != 0 or not active["coreMeter"]:
                raise AssertionError(f"missing live routes or first-sample baseline: {seen}, {active}")
            for tunnel in tunnels:
                # The fixture's /204 keeps the tunnel open. Its response headers
                # add measurable bytes before the next controller snapshot.
                tunnel.request("GET", "/204")
                reply = tunnel.getresponse()
                if reply.status != 204:
                    raise AssertionError(f"live sample transfer returned {reply.status}")
                reply.read()
            second = frame()["activity"]
            usage = {link["name"]: link for link in second["links"]}
            for name in listeners:
                if usage[name]["observed"]["down"] <= 0:
                    raise AssertionError(f"no observed traffic for {name}: {usage[name]}")
            for tunnel in tunnels:
                tunnel.close()
            for _ in range(5):
                closed = frame()["activity"]
                remaining = {link["name"]: link for link in closed["links"]}
                if all(remaining[name]["active"] == 0 for name in listeners):
                    break
            else:
                raise AssertionError("closed fixture connections remained live")
            if not all(remaining[n]["observed"]["down"] >= usage[n]["observed"]["down"] for n in listeners):
                raise AssertionError("closing connections lost the session's observed traffic")
        finally:
            reader.terminate()
            reader.communicate(timeout=5)


def assert_downloads(before: dict[str, int], streams: int, per_stream: int) -> None:
    for key in ("Origin /download", f"Download bytes=0-{per_stream - 1}"):
        count = STATS.count(key) - before.get(key, 0)
        if count != streams:
            raise AssertionError(f"{key}: got {count} requests, expected {streams}")


def assert_download_sample(sample: dict[str, Any], kind: str, streams: int, total: int) -> None:
    scope = rf"download/v1/{streams}/{total}/[0-9a-fA-F]{{64}}/front"
    if (
        sample.get("kind") != kind
        or not re.fullmatch(scope, sample.get("scope", ""))
        or "profile" in sample
        or sample.get("bytes") != total
        or sample.get("error")
    ):
        raise AssertionError(f"expected successful {kind} with {streams} streams and {total} bytes: {sample}")


def check_bench_profile(
    guard: Path, config: Path, history: Path, streams: int, per_stream: int,
    display_bytes: str, *flags: str, previous: dict[str, Any] | None = None,
) -> dict[str, Any]:
    previous = previous or {}
    before = STATS.snapshot()
    output = run_guard(guard, "bench", "-c", str(config), "--node", "Node Fast", *flags)
    assert_names(output, "Node Fast", display_bytes)
    assert_downloads(before, streams, per_stream)
    total = streams * per_stream
    state = json.loads(history.read_text())
    samples = state.get("samples", [])
    if (
        state.get("version") != 1
        or state.get("reservations")
        or state.get("used_bytes") != previous.get("used_bytes", 0) + total
        or len(samples) != len(previous.get("samples", [])) + 1
        or samples[-1].get("node") != "Node Fast"
    ):
        raise AssertionError(f"expected one settled {total}-byte Node Fast sample: {state}")
    assert_download_sample(samples[-1], "bench", streams, total)
    return state


def check_over_budget(guard: Path, config: Path, history: Path, provider: Path) -> None:
    # The preceding sweep exhausted this shared ledger. Both manual probe
    # paths must still account real bytes, then respect the original hard cap.
    enabled = config.with_name("allow-over-budget.yaml")
    enabled.write_text(config.read_text().replace("speedtest:\n", "speedtest:\n  allow_over_budget: true\n"))
    start = json.loads(history.read_text())
    state = check_bench_profile(
        guard, enabled, history, 2, 32768, "64.0 KiB", "--streams", "2", "--bytes", "65536", previous=start,
    )
    output = run_guard(guard, "bench", "-c", str(enabled), "--source", str(provider), "--filter", "Manual",
                       "--streams", "1", "--bytes", "32768")
    assert_names(output, "Node Manual")
    snapshot = json.loads(run_guard(guard, "history", "-c", str(enabled)))
    assert snapshot["allowOverBudget"] and snapshot["budgetBytes"] == start["used_bytes"]
    assert snapshot["usedBytes"] == state["used_bytes"] + 32768 and snapshot["pendingBytes"] == 0
    before = STATS.count("Origin /download")
    assert_names(run_guard_failure(guard, "bench", "-c", str(config), "--node", "Node Fast").lower(), "budget")
    assert STATS.count("Origin /download") == before
    assert json.loads(history.read_text())["used_bytes"] == snapshot["usedBytes"]


def check_daemon_sweep(guard: Path, config: Path, history: Path) -> str:
    # The remaining budget admits one full sweep measurement.
    before = STATS.snapshot()
    used = json.loads(history.read_text())["used_bytes"]
    process = start_daemon(guard, config)
    monitor = None
    try:
        deadline = time.monotonic() + 6
        while process.poll() is None and time.monotonic() < deadline:
            samples = json.loads(history.read_text())["samples"]
            if any(s["kind"] == "sweep" and s["bytes"] > 0 for s in samples):
                monitor = json.loads(run_guard(guard, "history", "-c", str(config)))["monitor"]
                if any(j["kind"] == "sweep" and j["state"] == "budget" for j in monitor["jobs"]):
                    break
            time.sleep(0.04)
    finally:
        output = stop_daemon(process)
    state = json.loads(history.read_text())
    sweeps = [s for s in state["samples"] if s["kind"] == "sweep" and s["bytes"] > 0]
    if len(sweeps) != 1 or state["used_bytes"] != used + SMOKE_SWEEP_BYTES or state.get("reservations"):
        raise AssertionError(f"expected one settled daemon sweep: {state}\n{output}")
    assert_downloads(before, 1, SMOKE_SWEEP_BYTES)
    assert_download_sample(sweeps[0], "sweep", 1, SMOKE_SWEEP_BYTES)
    assert monitor and monitor["running"], monitor
    assert any(j["kind"] == "sweep" and j.get("shortfall", 0) > 0 and j.get("next") for j in monitor["jobs"])
    stopped = json.loads(run_guard(guard, "history", "-c", str(config)))["monitor"]
    assert not stopped["running"] and all("next" not in j for j in stopped["jobs"])
    return sweeps[0]["scope"]


def check_latency_outlier_selection(
    guard: Path,
    config: Path,
    controller_port: int,
    secret: str,
    proxy_servers: dict[str, ProxyServer],
    liveness_port: int,
) -> dict[str, Any]:
    managed_before = selection(controller_port, secret, "Managed")
    mirror_before = selection(controller_port, secret, "Mirror")
    slow = proxy_servers["Node Slow"]
    fast = proxy_servers["Node Fast"]
    slow_delay, fast_delay = slow.probe_delay, fast.probe_delay
    slow_probe_port, fast_probe_port = slow.probe_port, fast.probe_port
    try:
        select_proxy(controller_port, secret, "Managed", "Node Fast")
        select_proxy(controller_port, secret, "Mirror", "Node Fast")

        slow.probe_delay = 0.3
        fast.probe_delay = 0.3
        slow.probe_port = liveness_port
        fast.probe_port = liveness_port
        trained = run_guard(
            guard,
            "bench",
            "-c",
            str(config),
            "--group",
            "Managed",
            "--filter",
            "^Node (Slow|Fast)$",
            "--bytes",
            "65536",
        )
        assert_names(trained, "冷启动", "本轮不剔除", "Node Slow", "Node Fast")
        if selection(controller_port, secret, "Managed") != "Node Fast":
            raise AssertionError("non-apply latency training changed Managed")

        # Node Fast still has the higher bandwidth, but its current 204 delay is
        # well above the historical group threshold and must be removed first.
        fast.probe_delay = 0.9
        applied = run_guard(
            guard,
            "bench",
            "-c",
            str(config),
            "--group",
            "Managed",
            "--filter",
            "^Node (Slow|Fast)$",
            "--bytes",
            "65536",
            "--apply",
        )
        assert_names(applied, "剔除 Node Fast", "切换 Managed", "Node Fast → Node Slow")
        if selection(controller_port, secret, "Managed") != "Node Slow":
            raise AssertionError(f"latency gate did not reject the faster candidate:\n{applied}")
        if selection(controller_port, secret, "Mirror") != "Node Slow":
            raise AssertionError("latency-filtered primary was not mirrored")

        snapshot = json.loads(run_guard(guard, "history", "-c", str(config)))
        switched = next(
            decision
            for decision in snapshot["decisions"]
            if decision["group"] == "Managed" and decision["action"] == "switched"
        )
        evidence = {candidate["node"]: candidate for candidate in switched["candidates"]}
        threshold = switched.get("latencyThresholdMS")
        bandwidth_threshold = switched.get("thresholdMbps")
        if (
            switched.get("latencyFactor") != 1.5
            or switched.get("latencySamples") != 2
            or not isinstance(threshold, (int, float))
            or not 400 <= threshold <= 550
            or evidence["Node Fast"].get("validation") != "latencyAboveLimit"
            or evidence["Node Fast"].get("rank", 0) != 0
            or evidence["Node Fast"]["mbps"] <= evidence["Node Slow"]["mbps"]
            or evidence["Node Slow"].get("selected") is not True
            or not isinstance(bandwidth_threshold, (int, float))
            or abs(bandwidth_threshold - evidence["Node Slow"]["mbps"] * 0.8) > 1e-6
        ):
            raise AssertionError(f"latency-filtered decision evidence is incomplete: {switched}")

        # The gate used by this round is captured before recording it. After the
        # mixed round, 900 ms remains above the updated threshold for both nodes.
        slow.probe_delay = 0.9
        kept = run_guard(
            guard,
            "bench",
            "-c",
            str(config),
            "--group",
            "Managed",
            "--filter",
            "^Node (Slow|Fast)$",
            "--bytes",
            "65536",
            "--apply",
        )
        assert_names(
            kept,
            "剔除 Node Slow",
            "剔除 Node Fast",
            "保持 Managed",
            "延迟筛选后没有合格候选",
        )
        if selection(controller_port, secret, "Managed") != "Node Slow":
            raise AssertionError(f"all-outlier round changed the current member:\n{kept}")
        snapshot = json.loads(run_guard(guard, "history", "-c", str(config)))
        all_outliers = next(
            decision
            for decision in snapshot["decisions"]
            if decision["group"] == "Managed"
            and decision["action"] == "kept"
            and decision.get("reason") == "延迟筛选后没有合格候选，保留当前节点"
        )
        if all_outliers.get("thresholdMbps") is not None or {
            candidate.get("validation") for candidate in all_outliers["candidates"]
        } != {"latencyAboveLimit"}:
            raise AssertionError(f"all-outlier decision evidence is incomplete: {all_outliers}")
        return {
            "latency_threshold_ms": threshold,
            "bandwidth_threshold_mbps": bandwidth_threshold,
            "selected": switched["after"],
        }
    finally:
        slow.probe_delay, fast.probe_delay = slow_delay, fast_delay
        slow.probe_port, fast.probe_port = slow_probe_port, fast_probe_port
        select_proxy(controller_port, secret, "Managed", managed_before)
        select_proxy(controller_port, secret, "Mirror", mirror_before)


def exercise(core: Path, guard: Path) -> None:
    with tempfile.TemporaryDirectory(prefix="mi-guard-live-core-") as temp:
        scratch = Path(temp)
        origin = QuietThreadingHTTPServer(("127.0.0.1", 0), ProbeHandler)
        latency_origin = QuietThreadingHTTPServer(("127.0.0.1", 0), ProbeHandler)
        proxy_servers = {
            "Node Slow": ProxyServer(("127.0.0.1", 0), "Node Slow", 0.004),
            "Node Fast": ProxyServer(("127.0.0.1", 0), "Node Fast", 0.0),
            "Node Manual": ProxyServer(("127.0.0.1", 0), "Node Manual", 0.0001),
            "HK Slow": ProxyServer(("127.0.0.1", 0), "HK Slow", 0.004),
            "TW Fast": ProxyServer(("127.0.0.1", 0), "TW Fast", 0.0),
            "Exit Proxy": ProxyServer(("127.0.0.1", 0), "Exit Proxy", 0.0),
        }
        servers: list[socketserver.BaseServer] = [origin, latency_origin, *proxy_servers.values()]
        threads = [threading.Thread(target=server.serve_forever, daemon=True) for server in servers]
        for thread in threads:
            thread.start()
        try:
            controller_port = free_port()
            listener_port = free_port()
            stale_listener_port = free_port()
            selector_listener_port = free_port()
            chain_listener_port = free_port()
            ordinary_listener_port = free_port()
            direct_listener_port = free_port()
            dead_port = free_port()
            hk_dead_port = free_port()
            secret = "isolated-smoke-secret"
            core_config = scratch / "mihomo.yaml"
            guard_config = scratch / "mihomo-guard.yaml"
            history = scratch / "speed-history.json"
            provider = scratch / "manual-provider.yaml"
            write_core_config(
                core_config,
                controller_port,
                listener_port,
                stale_listener_port,
                selector_listener_port,
                chain_listener_port,
                ordinary_listener_port,
                direct_listener_port,
                secret,
                {
                    **{name: server.server_address[1] for name, server in proxy_servers.items()},
                    "Node Dead": dead_port,
                    "HK Dead": hk_dead_port,
                },
            )
            write_guard_config(
                guard_config,
                core,
                core_config,
                controller_port,
                listener_port,
                secret,
                origin.server_address[1],
                history,
            )
            stale_core_config = scratch / "stale-file-view.yaml"
            stale_view = core_config.read_text()
            stale_view = stale_view.replace(
                f"port: {listener_port}\n    proxy: mi-guard-bench",
                f"port: {listener_port}\n    proxy: stale-live-bench",
            )
            stale_view = stale_view.replace(
                f"port: {stale_listener_port}\n    proxy: stale-live-bench",
                f"port: {stale_listener_port}\n    proxy: mi-guard-bench",
            )
            stale_core_config.write_text(stale_view)
            stale_guard_config = scratch / "stale-mihomo-guard.yaml"
            write_guard_config(
                stale_guard_config,
                core,
                stale_core_config,
                controller_port,
                stale_listener_port,
                secret,
                origin.server_address[1],
                scratch / "stale-history.json",
            )
            cancel_guard_config = scratch / "cancel-mihomo-guard.yaml"
            cancel_history = scratch / "cancel-history.json"
            write_guard_config(
                cancel_guard_config,
                core,
                core_config,
                controller_port,
                listener_port,
                secret,
                origin.server_address[1],
                cancel_history,
                bench_bytes_per_stream=4194304,
            )
            quick_guard_config = scratch / "quick-mihomo-guard.yaml"
            quick_history = scratch / "quick-history.json"
            write_guard_config(
                quick_guard_config,
                core,
                core_config,
                controller_port,
                listener_port,
                secret,
                origin.server_address[1],
                quick_history,
                bench_bytes_per_stream=1048576,
            )
            latency_guard_config = scratch / "latency-mihomo-guard.yaml"
            latency_history = scratch / "latency-history.json"
            write_guard_config(
                latency_guard_config,
                core,
                core_config,
                controller_port,
                listener_port,
                secret,
                origin.server_address[1],
                latency_history,
                heartbeat_timeout="2s",
                liveness_port=latency_origin.server_address[1],
                latency_outlier_factor=1.5,
            )
            stream_guard_config = scratch / "stream-mihomo-guard.yaml"
            stream_history = scratch / "stream-history.json"
            write_guard_config(
                stream_guard_config,
                core,
                core_config,
                controller_port,
                listener_port,
                secret,
                origin.server_address[1],
                stream_history,
            )
            default_config = scratch / "legacy-defaults.yaml"
            short_config = scratch / "legacy-defaults-short-budget.yaml"
            default_history = scratch / "default-history.json"
            for path, budget in (
                (default_config, DEFAULT_NODE_BYTES + SMOKE_SWEEP_BYTES),
                (short_config, 2 * DEFAULT_NODE_BYTES - 1),
            ):
                write_guard_config(
                    path, core, core_config, controller_port, listener_port, secret,
                    origin.server_address[1], default_history,
                    bench_bytes_per_stream=None, monthly_bytes=budget,
                )
            provider.write_text(
                json.dumps(
                    {
                        "proxies": [
                            {
                                "name": "Node Manual",
                                "type": "http",
                                "server": "127.0.0.1",
                                "port": proxy_servers["Node Manual"].server_address[1],
                            }
                        ]
                    }
                )
            )

            core_log = scratch / "mihomo.log"
            with core_log.open("wb") as log_file:
                process = subprocess.Popen(
                    [str(core), "-d", str(scratch), "-f", str(core_config)],
                    cwd=scratch,
                    stdout=log_file,
                    stderr=subprocess.STDOUT,
                )
                try:
                    wait_for_core(process, controller_port, secret, core_log)
                    core_version = controller(controller_port, secret, "GET", "/version").get(
                        "version", ""
                    )
                    if not core_version.startswith("v"):
                        raise AssertionError(
                            f"--core is not a stable release build: {core_version!r}"
                        )
                    select_proxy(controller_port, secret, "Managed", "Node Slow")
                    select_proxy(controller_port, secret, "Mirror", "Node Slow")
                    select_proxy(controller_port, secret, "HK/TW", "HK Slow")
                    select_proxy(controller_port, secret, "mi-guard-bench", "Node Manual")
                    initial = {
                        name: selection(controller_port, secret, name)
                        for name in (
                            "Managed",
                            "Mirror",
                            "HK/TW",
                            "Other Region",
                            "mi-guard-bench",
                        )
                    }

                    egress_config = scratch / "egress.yaml"
                    egress_config.write_text(guard_config.read_text().replace(str(history), str(scratch / "egress-history.json")))
                    check_egress(guard, egress_config, controller_port, secret, initial)
                    no_listener = scratch / "no-chain-listener.yaml"
                    no_listener.write_text(core_config.read_text().replace("    proxy: Chain\n", "    proxy: DIRECT\n"))
                    egress_config.write_text(egress_config.read_text().replace(str(core_config), str(no_listener)))
                    args = ["egress", "-c", str(egress_config)]
                    traces = STATS.count("Origin /trace")
                    groups = json.loads(run_guard(guard, *args, "--list"))["groups"]
                    chain = next(row for row in groups if row["name"] == "Managed")
                    assert chain["issue"] == "fixed-listener-required"
                    assert "listeners" in run_guard_failure(guard, *args, "-g", "Managed")
                    assert STATS.count("Origin /trace") == traces

                    status = run_guard(
                        guard, "status", "-c", str(guard_config), "--probe"
                    )
                    assert_names(status, "Managed", "Node Slow", "HK/TW", "heartbeat")
                    checked = run_guard(guard, "check", "-c", str(guard_config))
                    assert_names(checked, "ready:", "Chain", "Managed", "HK/TW")
                    origin_before_stale_check = STATS.count("Origin /download")
                    stale = run_guard_failure(
                        guard, "check", "-c", str(stale_guard_config)
                    )
                    if "route" not in stale.lower():
                        raise AssertionError(
                            f"stale live listener failed without a route-proof error:\n{stale}"
                        )
                    if STATS.count("Origin /download") != origin_before_stale_check:
                        raise AssertionError("stale route check sent an HTTP probe request")
                    stale_bench_origin = STATS.count("Origin /download")
                    stale_bench = run_guard_failure(
                        guard,
                        "bench",
                        "-c",
                        str(stale_guard_config),
                        "--node",
                        "Node Slow",
                    )
                    if "route" not in stale_bench.lower():
                        raise AssertionError(
                            f"stale bench failed without a route-proof error:\n{stale_bench}"
                        )
                    if STATS.count("Origin /download") != stale_bench_origin:
                        raise AssertionError("stale bench sent a download request")
                    stale_state = json.loads((scratch / "stale-history.json").read_text())
                    if stale_state.get("used_bytes") != 0 or stale_state.get("samples"):
                        raise AssertionError(
                            f"route failure was attributed to a candidate: {stale_state}"
                        )

                    dry = run_guard(
                        guard,
                        "bench",
                        "-c",
                        str(guard_config),
                        "--group",
                        "Managed",
                        "--filter",
                        "Node (Dead|Slow|Fast)",
                    )
                    assert_names(dry, "Node Slow", "Node Fast")
                    assert_names(dry, "0/3", "3/3", "MiB/s", "HTTP ms", "FAIL/TRY")
                    dead_row = next((row for row in dry.split("NODE / RESULT")[-1].splitlines() if "Node Dead" in row), "")
                    if not dead_row.rstrip().endswith(("204 probe: HTTP 503", "204 probe: HTTP 504")):
                        raise AssertionError(f"unexpected failed-probe result row: {dead_row}")
                    after_dry = {
                        name: selection(controller_port, secret, name) for name in initial
                    }
                    if after_dry != initial:
                        raise AssertionError(f"dry bench changed selectors: {initial} -> {after_dry}")

                    single = run_guard(
                        guard,
                        "bench",
                        "-c",
                        str(guard_config),
                        "--node",
                        "Node Slow",
                    )
                    assert_names(single, "Node Slow")
                    if selection(controller_port, secret, "mi-guard-bench") != "Node Manual":
                        raise AssertionError("single-node bench did not restore the test selector")

                    manual_before = STATS.count("Node Manual")
                    other = run_guard(
                        guard,
                        "bench",
                        "-c",
                        str(guard_config),
                        "--group",
                        "Other Region",
                        "--filter",
                        "^Node Manual$",
                    )
                    assert_names(other, "Node Manual")
                    if STATS.count("Node Manual") <= manual_before:
                        raise AssertionError("manual non-managed group did not use Node Manual")
                    if selection(controller_port, secret, "Other Region") != initial["Other Region"]:
                        raise AssertionError("manual non-managed group selection changed")

                    downloads = STATS.count("Origin /download")
                    ambiguous = run_guard_failure(guard, "bench", "-c", str(guard_config), "-g", "选线", "--apply")
                    assert_names(ambiguous, "🌐 普通选线", "🧭 自动选线")
                    if STATS.count("Origin /download") != downloads:
                        raise AssertionError("ambiguous group consumed a measurement")
                    select_proxy(controller_port, secret, "🌐 普通选线", "Node Slow")
                    args = ["bench", "-c", str(guard_config), "-g", "普通", "--node", "Node Manual", "--bytes", "65536", "--apply"]
                    assert_names(run_guard(guard, *args), "切换 🌐 普通选线", "Node Slow → Node Manual")
                    if selection(controller_port, secret, "🌐 普通选线") != "Node Manual":
                        raise AssertionError("unmanaged manual group did not switch")
                    assert_names(run_guard(guard, *args), "保持 🌐 普通选线", "Node Manual")
                    automatic = run_guard(guard, "bench", "-c", str(guard_config), "-g", "自动", "--bytes", "65536", "--apply")
                    assert_names(automatic, "跳过 🧭 自动选线", "Node Manual")
                    recent = json.loads(run_guard(guard, "history", "-c", str(guard_config)))["decisions"]
                    switched = next(event for event in recent if event["action"] == "switched" and event["group"] == "🌐 普通选线")
                    selected = json.loads(run_guard(guard, "history", "-c", str(guard_config), "--decision", switched["id"]))
                    if selected["selectedDecision"] != switched or switched["after"] != "Node Manual":
                        raise AssertionError("history did not reopen the exact manual selection")
                    if not json.loads(run_guard(guard, "flights", "-c", str(guard_config)))["online"]:
                        raise AssertionError("regional flight reader did not reach the isolated core")
                    check_live_flights(guard, guard_config, origin.server_address[1], {
                        "DIRECT": direct_listener_port, "🌐 普通选线": ordinary_listener_port, "HK/TW": selector_listener_port,
                    })

                    source = run_guard(
                        guard,
                        "bench",
                        "-c",
                        str(guard_config),
                        "--source",
                        str(provider),
                        "--filter",
                        "Manual",
                    )
                    assert_names(source, "Node Manual")

                    latency_selection = check_latency_outlier_selection(
                        guard,
                        latency_guard_config,
                        controller_port,
                        secret,
                        proxy_servers,
                        latency_origin.server_address[1],
                    )

                    applied = run_guard(
                        guard,
                        "bench",
                        "-c",
                        str(guard_config),
                        "--group",
                        "Chain",
                        "--filter",
                        "Node (Slow|Fast)",
                        "--apply",
                    )
                    assert_names(applied, "Chain", "切换 Managed", "切换 Mirror", "Node Fast")
                    final = {
                        name: selection(controller_port, secret, name) for name in initial
                    }
                    expected = dict(initial)
                    expected["Managed"] = "Node Fast"
                    expected["Mirror"] = "Node Fast"
                    if final != expected:
                        raise AssertionError(
                            f"apply changed unexpected selectors: {initial} -> {final}\n{applied}"
                        )

                    final_status = run_guard(guard, "status", "-c", str(guard_config))
                    assert_names(final_status, "Managed", "Node Fast", "Mirror")

                    selector_before = {
                        name: selection(controller_port, secret, name)
                        for name in (
                            "Managed",
                            "Mirror",
                            "HK/TW",
                            "Other Region",
                            "mi-guard-bench",
                        )
                    }
                    selector_applied = run_guard(
                        guard,
                        "bench",
                        "-c",
                        str(guard_config),
                        "--group",
                        "HK/TW",
                        "--filter",
                        "^(HK Slow|TW Fast)$",
                        "--apply",
                    )
                    assert_names(selector_applied, "HK Slow", "TW Fast", "切换 HK/TW")
                    selector_final = {
                        name: selection(controller_port, secret, name)
                        for name in selector_before
                    }
                    selector_expected = dict(selector_before)
                    selector_expected["HK/TW"] = "TW Fast"
                    if selector_final != selector_expected:
                        raise AssertionError(
                            "standalone apply changed unrelated selectors: "
                            f"{selector_before} -> {selector_final}\n{selector_applied}"
                        )

                    selector_hits = STATS.count("TW Fast")
                    request_through_proxy(
                        selector_listener_port, origin.server_address[1]
                    )
                    if STATS.count("TW Fast") <= selector_hits:
                        raise AssertionError(
                            "standalone production listener did not route through TW Fast"
                        )

                    chain_hits = {
                        name: STATS.count(name) for name in ("Node Fast", "Exit Proxy")
                    }
                    request_through_proxy(chain_listener_port, origin.server_address[1])
                    if any(STATS.count(name) <= count for name, count in chain_hits.items()):
                        raise AssertionError(
                            "legacy chain listener no longer traversed Node Fast and Exit Proxy"
                        )

                    state = json.loads(history.read_text())
                    samples = state.get("samples", [])
                    if state.get("used_bytes", 0) <= 0 or not samples:
                        raise AssertionError(f"history did not record budget/samples: {state}")
                    measured = {sample.get("node") for sample in samples}
                    if not {
                        "Node Slow",
                        "Node Fast",
                        "Node Manual",
                        "HK Slow",
                        "TW Fast",
                    }.issubset(measured):
                        raise AssertionError(f"history missing measured nodes: {measured}")

                    quick_state = check_bench_profile(
                        guard, quick_guard_config, quick_history, 1, 1048576, "1.00 MiB",
                    )

                    stream_state = check_bench_profile(
                        guard, stream_guard_config, stream_history, 2, 32768, "64.0 KiB",
                        "--streams", "2", "--bytes", "65536",
                    )
                    check_bench_profile(
                        guard, stream_guard_config, stream_history, 2, 65536, "128.0 KiB",
                        "--streams", "2", "--bytes-per-stream", "65536", previous=stream_state,
                    )

                    # Hold the first response until all four requests reach the loopback origin.
                    origin.download_barrier = threading.Barrier(4, timeout=5)
                    try:
                        default_state = check_bench_profile(
                            guard, default_config, default_history, 4, DEFAULT_STREAM_BYTES, "16.00 MiB",
                        )
                    finally:
                        origin.download_barrier = None

                    # This ledger has room for all but the last byte of another default bench.
                    before = STATS.snapshot()
                    short_args = ("bench", "-c", str(short_config), "--node", "Node Fast")
                    conflict = run_guard_failure(
                        guard, *short_args, "--bytes", "65536", "--bytes-per-stream", "65536"
                    )
                    assert_names(conflict, "--bytes", "--bytes-per-stream")
                    short = run_guard_failure(guard, *short_args)
                    assert_names(short.lower(), "budget")
                    for key in ("Node Fast", "Origin /204", "Origin /download"):
                        if STATS.count(key) != before.get(key, 0):
                            raise AssertionError(f"rejected bench sent traffic to {key}")
                    rejected = json.loads(default_history.read_text())
                    if (
                        rejected["used_bytes"] != DEFAULT_NODE_BYTES or rejected.get("reservations")
                        or rejected["samples"] != default_state["samples"]
                    ):
                        raise AssertionError(f"rejected bench changed the measurement ledger: {rejected}")

                    sweep_scope = check_daemon_sweep(guard, default_config, default_history)
                    check_over_budget(guard, default_config, default_history, provider)

                    interrupt_active_bench(guard, cancel_guard_config)
                    cancelled = json.loads(cancel_history.read_text())
                    cancelled_bytes = cancelled.get("used_bytes", 0)
                    if not 0 < cancelled_bytes < 4194304:
                        raise AssertionError(
                            f"cancelled download accounting is not actual bytes: {cancelled}"
                        )
                    if cancelled.get("samples") or cancelled.get("reservations"):
                        raise AssertionError(
                            f"cancelled download left attributed or pending state: {cancelled}"
                        )
                    if selection(controller_port, secret, "mi-guard-bench") != "Node Manual":
                        raise AssertionError("cancelled bench did not restore the test selector")

                    recovery_history = scratch / "recovery-history.json"
                    recovery_state = json.loads(history.read_text())
                    # Seed only measurements taken with the real daemon's single-stream profile.
                    recovery_state["samples"] = [
                        dict(sample, kind="sweep") for sample in recovery_state["samples"]
                        if sample["kind"] == "bench" and sample["scope"] == sweep_scope
                    ]
                    seeded = {
                        s["node"] for s in recovery_state["samples"]
                        if s["bytes"] > 0 and not s.get("error")
                    }
                    if not {"Node Slow", "Node Fast", "HK Slow", "TW Fast"}.issubset(seeded):
                        raise AssertionError(f"missing comparable samples for daemon recovery: {seeded}")
                    recovery_history.write_text(json.dumps(recovery_state))
                    recovery_config = scratch / "recovery-mihomo-guard.yaml"
                    write_guard_config(
                        recovery_config,
                        core,
                        core_config,
                        controller_port,
                        listener_port,
                        secret,
                        origin.server_address[1],
                        recovery_history,
                        monthly_bytes=recovery_state["used_bytes"],
                        heartbeat_interval="100ms",
                    )

                    select_proxy(controller_port, secret, "HK/TW", "HK Dead")
                    selector_recovery_downloads = STATS.count("Origin /download")
                    selector_recovered = run_recovery_daemon(
                        guard,
                        recovery_config,
                        controller_port,
                        secret,
                        "HK/TW",
                        "HK Dead",
                        stable_groups={
                            "Managed": "Node Fast",
                            "Mirror": "Node Fast",
                            "Other Region": "Node Manual",
                            "mi-guard-bench": "Node Manual",
                        },
                    )
                    if selector_recovered not in {"HK Slow", "TW Fast"}:
                        raise AssertionError(
                            "standalone selector recovered to unexpected node: "
                            f"{selector_recovered}"
                        )
                    selector_recovered_state = json.loads(recovery_history.read_text())
                    if "HK/TW" not in selector_recovered_state.get("heartbeats", {}):
                        raise AssertionError(
                            "standalone selector recovery did not record an HK/TW heartbeat"
                        )
                    if STATS.count("Origin /download") != selector_recovery_downloads:
                        raise AssertionError(
                            "standalone hard recovery downloaded speed-test data"
                        )

                    select_proxy(controller_port, secret, "Managed", "Node Dead")
                    select_proxy(controller_port, secret, "Mirror", "Node Dead")
                    recovery_downloads = STATS.count("Origin /download")
                    recovered = run_recovery_daemon(
                        guard,
                        recovery_config,
                        controller_port,
                        secret,
                        "Managed",
                        "Node Dead",
                        follower_group="Mirror",
                        stable_groups={
                            "HK/TW": selector_recovered,
                            "Other Region": "Node Manual",
                            "mi-guard-bench": "Node Manual",
                        },
                    )
                    if recovered not in {"Node Slow", "Node Fast"}:
                        raise AssertionError(f"daemon recovered to unexpected nodes: {recovered}")
                    recovered_state = json.loads(recovery_history.read_text())
                    if recovered_state.get("used_bytes") != recovery_state["used_bytes"]:
                        raise AssertionError("hard recovery changed the exhausted byte budget")
                    if STATS.count("Origin /download") != recovery_downloads:
                        raise AssertionError("hard recovery downloaded speed-test data")
                    if selection(controller_port, secret, "mi-guard-bench") != "Node Manual":
                        raise AssertionError("recovery daemon changed the test selector")

                    action_config = scratch / "map-actions.yaml"
                    write_guard_config(
                        action_config, core, core_config, controller_port, listener_port, secret,
                        origin.server_address[1], scratch / "map-action-history.json",
                        bench_streams=4, bench_bytes_per_stream=65536,
                    )
                    action_result = check_map_actions(guard, action_config, controller_port, secret)
                    primary_result = check_primary_controls(guard, action_config, controller_port, secret)
                    affinity_result = check_affinity(
                        guard, action_config, controller_port, secret, ordinary_listener_port, origin.server_address[1]
                    )
                    print(
                        json.dumps(
                            {
                                "result": "PASS",
                                "selector_first": primary_result,
                                "exit_affinity": affinity_result,
                                "core_version": core_version,
                                "initial": initial,
                                "final": final,
                                "selector_final": selector_final,
                                "used_bytes": state["used_bytes"],
                                "cancelled_bytes": cancelled_bytes,
                                "quick_bytes": quick_state["used_bytes"],
                                "stream_bytes": stream_state["used_bytes"],
                                "default_bench_bytes": default_state["used_bytes"],
                                "recovered": recovered,
                                "selector_recovered": selector_recovered,
                                "latency_selection": latency_selection,
                                "map_actions": action_result,
                                "sample_count": len(samples),
                                "proxy_requests": STATS.snapshot(),
                            },
                            ensure_ascii=False,
                            sort_keys=True,
                        )
                    )
                finally:
                    process.send_signal(signal.SIGTERM)
                    try:
                        process.wait(timeout=3)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait(timeout=3)
        finally:
            for server in servers:
                server.shutdown()
                server.server_close()
            for thread in threads:
                thread.join(timeout=2)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--core", required=True, type=Path)
    parser.add_argument("--guard", required=True, type=Path)
    arguments = parser.parse_args()
    core = arguments.core.expanduser().resolve()
    guard = arguments.guard.expanduser().resolve()
    for label, path in (("core", core), ("guard", guard)):
        if not path.is_file() or not os.access(path, os.X_OK):
            parser.error(f"--{label} must be an executable file: {path}")
    exercise(core, guard)
    return 0


if __name__ == "__main__":
    sys.exit(main())

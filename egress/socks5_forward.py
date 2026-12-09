#!/usr/bin/env python3
"""Local no-auth SOCKS5 forwarder.

Why this exists: Chromium cannot do SOCKS5 proxy authentication, and some
upstream HTTP proxies reset Chromium's CONNECT. So the browser talks
SOCKS5 (no auth) to this forwarder on 127.0.0.1:1080, and the forwarder
speaks SOCKS5 with username/password auth to the upstream residential
proxy.

Upstream credentials come from an env file (default: .proxy-env next to
this script, mode 0600 — see config/.env.example). The file is never
committed; .gitignore blocks it. Listens only on loopback. Logs
connection counts only, never credentials.

Env overrides:
  PROXY_ENV_FILE   path to the env file (default: <script dir>/.proxy-env)
  LISTEN_HOST      default 127.0.0.1 — do not bind anything else
  LISTEN_PORT      default 1080
"""
import os
import socket
import socketserver
import struct
import threading
from pathlib import Path

BASE = Path(__file__).resolve().parent


def load_env(path):
    env = {}
    for line in path.read_text().splitlines():
        line = line.strip()
        if line and "=" in line and not line.startswith("#"):
            k, v = line.split("=", 1)
            env[k.strip()] = v.strip()
    return env


ENV_FILE = Path(os.environ.get("PROXY_ENV_FILE", BASE / ".proxy-env"))
ENV = load_env(ENV_FILE)
UP_HOST = ENV["PROXY_HOST"]
UP_PORT = int(ENV["PROXY_PORT"])
UP_USER = ENV["PROXY_USER"].encode()
UP_PASS = ENV["PROXY_PASS"].encode()
LISTEN_HOST = os.environ.get("LISTEN_HOST", "127.0.0.1")
LISTEN_PORT = int(os.environ.get("LISTEN_PORT", "1080"))


def recv_exact(sock, n):
    data = b""
    while len(data) < n:
        chunk = sock.recv(n - len(data))
        if not chunk:
            raise ConnectionError("EOF")
        data += chunk
    return data


def relay(a, b):
    try:
        while True:
            data = a.recv(65536)
            if not data:
                break
            b.sendall(data)
    except OSError:
        pass
    finally:
        try:
            b.shutdown(socket.SHUT_WR)
        except OSError:
            pass


def upstream_connect(atyp, addr_bytes, port):
    """Open a SOCKS5 connection to the upstream proxy with user/pass auth,
    then issue CONNECT to the target. Returns the upstream socket."""
    s = socket.create_connection((UP_HOST, UP_PORT), timeout=30)
    s.sendall(b"\x05\x01\x02")  # version 5, 1 method: username/password
    ver, method = recv_exact(s, 2)
    if ver != 5 or method != 2:
        raise RuntimeError(f"upstream auth method rejected: {ver} {method}")
    s.sendall(
        b"\x01" + bytes([len(UP_USER)]) + UP_USER + bytes([len(UP_PASS)]) + UP_PASS
    )
    ver, status = recv_exact(s, 2)
    if ver != 1 or status != 0:
        raise RuntimeError(f"upstream auth failed: status {status}")
    s.sendall(b"\x05\x01\x00" + bytes([atyp]) + addr_bytes + struct.pack(">H", port))
    ver, rep, _rsv, ratyp = recv_exact(s, 4)
    if ver != 5 or rep != 0:
        raise RuntimeError(f"upstream CONNECT failed: rep {rep}")
    if ratyp == 1:
        recv_exact(s, 4)
    elif ratyp == 3:
        ln = recv_exact(s, 1)[0]
        recv_exact(s, ln)
    elif ratyp == 4:
        recv_exact(s, 16)
    recv_exact(s, 2)
    return s


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        client = self.request
        client.settimeout(60)
        try:
            ver, nmethods = recv_exact(client, 2)
            recv_exact(client, nmethods)
            client.sendall(b"\x05\x00")  # no auth
            ver, cmd, _rsv, atyp = recv_exact(client, 4)
            if ver != 5 or cmd != 1:
                client.sendall(b"\x05\x07\x00\x01\x00\x00\x00\x00\x00\x00")
                return
            if atyp == 1:
                addr_bytes = recv_exact(client, 4)
            elif atyp == 3:
                ln = recv_exact(client, 1)[0]
                addr_bytes = bytes([ln]) + recv_exact(client, ln)
            elif atyp == 4:
                addr_bytes = recv_exact(client, 16)
            else:
                client.sendall(b"\x05\x08\x00\x01\x00\x00\x00\x00\x00\x00")
                return
            port = struct.unpack(">H", recv_exact(client, 2))[0]
            upstream = upstream_connect(atyp, addr_bytes, port)
            client.sendall(b"\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00")
            t1 = threading.Thread(target=relay, args=(client, upstream), daemon=True)
            t2 = threading.Thread(target=relay, args=(upstream, client), daemon=True)
            t1.start()
            t2.start()
            t1.join()
            t2.join()
            upstream.close()
        except (OSError, ConnectionError, RuntimeError):
            pass
        finally:
            try:
                client.close()
            except OSError:
                pass


class Server(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True


if __name__ == "__main__":
    srv = Server((LISTEN_HOST, LISTEN_PORT), Handler)
    # Log the upstream host only as a label; never log credentials.
    print(f"listening on {LISTEN_HOST}:{LISTEN_PORT} -> {UP_HOST}:{UP_PORT}")
    srv.serve_forever()

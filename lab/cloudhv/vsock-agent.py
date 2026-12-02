#!/usr/bin/env python3
"""Minimal AF_VSOCK guest control agent for Cloud Hypervisor verification."""
import json
import os
import socket
import subprocess
import sys
import threading
import errno
import time

VSOCK_PORT = 5252


def start_tcp_listener(port: int) -> None:
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", port))
    srv.listen(8)

    def _serve() -> None:
        while True:
            try:
                conn, _ = srv.accept()
                conn.sendall(b"SIBLING_OK\n")
                conn.close()
            except OSError:
                break

    t = threading.Thread(target=_serve, daemon=True)
    t.start()


def probe_one(t: dict, timeout: float) -> dict:
    """Classifies one probe: open, refused, unreachable, timeout or error. Only timeout is a silent drop."""
    kind, host, port = t["kind"], t["host"], int(t.get("port", 0))
    start = time.monotonic()
    try:
        if kind == "icmp":
            p = subprocess.run(["ping", "-n", "-c", "1", "-W", str(int(timeout)), host],
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=timeout + 3)
            if p.returncode == 0:
                cls = "open"
            elif "nreachable" in p.stdout or "prohibited" in p.stdout:
                cls = "unreachable"
            elif p.returncode == 1:
                cls = "timeout"
            else:
                cls = "error: " + p.stdout.strip()[-120:]
        elif kind == "tcp":
            s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            s.settimeout(timeout)
            try:
                s.connect((host, port))
                cls = "open"
            finally:
                s.close()
        elif kind == "udp-dns":
            s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            s.settimeout(timeout)
            try:
                s.connect((host, port))
                s.send(b"\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x01a\x00\x00\x01\x00\x01")
                s.recv(512)
                cls = "open"
            finally:
                s.close()
        else:
            cls = "error: unknown kind " + kind
    except socket.timeout:
        cls = "timeout"
    except ConnectionRefusedError:
        cls = "refused"
    except OSError as exc:
        if exc.errno in (errno.EHOSTUNREACH, errno.ENETUNREACH, errno.EACCES, errno.EPERM):
            cls = "unreachable"
        else:
            cls = "error: " + str(exc)
    except subprocess.TimeoutExpired:
        cls = "timeout"
    return dict(t, result=cls, ms=int((time.monotonic() - start) * 1000))


def handle_conn(conn: socket.socket) -> None:
    try:
        f = conn.makefile("rwb", buffering=0)
        line = f.readline()
        if not line:
            return
        req = json.loads(line.decode("utf-8"))
        op = req.get("op")
        if op == "ping":
            resp = {"ok": True, "pong": True, "pid": os.getpid()}
        elif op == "exec":
            cmd = req["cmd"]
            timeout = int(req.get("timeout", 20))
            try:
                p = subprocess.run(
                    ["/bin/sh", "-c", cmd],
                    stdout=subprocess.PIPE,
                    stderr=subprocess.PIPE,
                    text=True,
                    timeout=timeout,
                )
                resp = {
                    "ok": True,
                    "rc": p.returncode,
                    "stdout": p.stdout,
                    "stderr": p.stderr,
                }
            except subprocess.TimeoutExpired as exc:
                resp = {
                    "ok": False,
                    "rc": 124,
                    "stdout": (exc.stdout or b"").decode("utf-8", "replace") if isinstance(exc.stdout, bytes) else (exc.stdout or ""),
                    "stderr": "timeout",
                }
        elif op == "join":
            # The key arrives in this request only, goes to op on stdin, and is cut from anything returned.
            key = req.pop("key", "")
            p = subprocess.run(
                ["/usr/local/bin/op-as-dev", "/usr/local/bin/op", "node", "join", "--key-stdin",
                 "--name", str(req["name"]), "--json"],
                input=key + "\n",
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                timeout=int(req.get("timeout", 120)),
            )
            scrub = (lambda t, k=key: t.replace(k, "<key>")) if key else (lambda t: t)
            key = ""
            resp = {"ok": True, "rc": p.returncode, "stdout": scrub(p.stdout), "stderr": scrub(p.stderr)}
        elif op == "probe":
            timeout = float(req.get("timeout", 2))
            results = [None] * len(req["targets"])

            def _run(i: int, t: dict) -> None:
                results[i] = probe_one(t, timeout)

            threads = [threading.Thread(target=_run, args=(i, t)) for i, t in enumerate(req["targets"])]
            for th in threads:
                th.start()
            for th in threads:
                th.join()
            resp = {"ok": True, "results": results}
        elif op == "listen":
            port = int(req.get("port", 9999))
            start_tcp_listener(port)
            resp = {"ok": True, "port": port}
        elif op == "poweroff":
            f.write((json.dumps({"ok": True}) + "\n").encode("utf-8"))
            conn.close()
            os.sync()
            # Trigger ACPI/sysrq poweroff cleanly from PID 1
            try:
                with open("/proc/sysrq-trigger", "w") as s:
                    s.write("o")
            except OSError:
                pass
            os._exit(0)
        else:
            resp = {"ok": False, "error": f"unknown op: {op}"}
        f.write((json.dumps(resp) + "\n").encode("utf-8"))
    except Exception as exc:
        try:
            conn.sendall((json.dumps({"ok": False, "error": str(exc)}) + "\n").encode("utf-8"))
        except OSError:
            pass
    finally:
        try:
            conn.close()
        except OSError:
            pass


def main() -> None:
    srv = socket.socket(socket.AF_VSOCK, socket.SOCK_STREAM)
    srv.bind((socket.VMADDR_CID_ANY, VSOCK_PORT))
    srv.listen(16)
    print(f"VM_READY vsock_port={VSOCK_PORT}", flush=True)
    while True:
        conn, _ = srv.accept()
        threading.Thread(target=handle_conn, args=(conn,), daemon=True).start()


if __name__ == "__main__":
    main()

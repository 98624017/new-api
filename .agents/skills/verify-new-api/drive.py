#!/usr/bin/env python3
"""Run inside the private network and temporary filesystem created by verify."""

import json
import secrets
import signal
import subprocess
import sys
import time
from http.client import HTTPConnection
from http.cookies import SimpleCookie
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from threading import Thread

HOST = "127.0.0.1"
PORT = 3000
MODEL = "gpt-4o-mini"
NAME = "verify-token"
QUOTA = 500000
USER = "verifyroot"
PROMPT = [{"role": "user", "content": "Reply with verify-ok."}]
USAGE = {"prompt_tokens": 80, "completion_tokens": 20, "total_tokens": 100}
PROOF = Path("proof")

# Record only the fields used by these journeys. No headers, credentials or raw logs.
FIELDS = set("""
success code data status root_init database_type setup version id username role group
quota used_quota request_count total items name expired_time remain_quota unlimited_quota
total_granted total_used total_available expires_at object type mode channel models base_url
model messages choices message content usage prompt_tokens completion_tokens total_tokens
request_id token_name model_name stream error SelfUseModeEnabled DemoSiteEnabled
""".split())


def evidence(value):
    if isinstance(value, dict):
        return {k: evidence(v) for k, v in value.items()
                if k in FIELDS and (k != "message" or isinstance(v, dict))}
    if isinstance(value, list):
        return [evidence(v) for v in value]
    return value


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


class Gateway:
    def __init__(self, process, version):
        self.process = process
        self.version = version
        self.feature = "launch"
        self.credentials = {"username": USER, "password": secrets.token_urlsafe(20)}
        self.cookie = ""
        self.user_id = None

    def record(self, **event):
        with (PROOF / "events.jsonl").open("a") as log:
            print(json.dumps({"feature": self.feature, **event}), file=log)

    def request(self, method, path, body=None, *, token=None, public=False, status=200):
        require(self.process.poll() is None, "New API exited before " + path)
        headers = {"Content-Type": "application/json"}
        if token:
            headers["Authorization"] = "Bearer sk-" + token
        elif not public:
            headers.update({"Cookie": self.cookie, "New-Api-User": str(self.user_id)})
        client = HTTPConnection(HOST, PORT, timeout=10)
        try:
            client.request(method, path, json.dumps(body) if body is not None else None, headers)
            response = client.getresponse()
            raw = response.read()
        finally:
            client.close()
        self.request_id = response.getheader("X-Oneapi-Request-Id")
        entry = {"method": method, "path": path, "request": evidence(body),
                 "auth": "bearer" if token else "public" if public else "session",
                 "status": response.status, "request_id": self.request_id}
        try:
            result = json.loads(raw)
        except json.JSONDecodeError as exc:
            self.record(**entry)
            raise RuntimeError(f"{method} {path} returned non-JSON HTTP {response.status}") from exc
        self.record(**entry, response=evidence(result))
        require(response.getheader("X-New-Api-Version") == self.version, "Wrong gateway build")
        require(response.status == status, f"{method} {path} returned {response.status}, expected {status}")
        if status != 200:
            if path.startswith("/v1/"):
                require(result.get("error"), "Expected a relay authentication error")
            else:
                require(result.get("success") is False, "Expected an authentication failure")
            return
        if path in ("/api/user/login", "/api/user/logout"):
            cookie = SimpleCookie(response.getheader("Set-Cookie") or "")
            require("session" in cookie, f"{path} did not update the session")
            self.cookie = cookie["session"].OutputString(attrs=[])
        if path.startswith("/v1/"):
            return result
        flag = "code" if path == "/api/usage/token/" else "success"
        require(result.get(flag) is True, f"{method} {path} failed ({flag} was not true)")
        return result.get("data")

    def launch(self):
        deadline = time.monotonic() + 30
        while True:
            try:
                setup = self.request("GET", "/api/setup", public=True)
                break
            except ConnectionRefusedError:
                require(time.monotonic() < deadline, "Timed out waiting for /api/setup")
                time.sleep(0.1)
        require(setup["status"] is False and setup["root_init"] is False
                and setup["database_type"] == "sqlite", "Expected a fresh SQLite database")
        self.request("POST", "/api/setup", {
            **self.credentials, "confirmPassword": self.credentials["password"],
            "SelfUseModeEnabled": False, "DemoSiteEnabled": False,
        }, public=True)
        self.login()
        self.run("doctor")

    def login(self):
        user = self.request("POST", "/api/user/login", self.credentials, public=True)
        require(user["username"] == USER and user["role"] == 100, "Expected the setup administrator")
        require(self.user_id in (None, user["id"]), "Login returned a different account")
        self.user_id = user["id"]

    def doctor(self):
        require(Path(f"/proc/{self.process.pid}/exe").samefile("new-api"), "Unexpected executable")
        info = self.request("GET", "/api/status", public=True)
        require(info["version"] == self.version and info["setup"] is True, "Wrong build or setup incomplete")
        require(self.request("GET", "/api/setup", public=True)["status"] is True, "Setup still open")
        user = self.request("GET", "/api/user/self")
        require(user["id"] == self.user_id and user["username"] == USER
                and user["role"] == 100 and user["status"] == 1, "Administrator session invalid")

    def session(self):
        self.request("GET", "/api/user/logout")
        self.request("GET", "/api/user/self", status=401)
        self.login()
        self.doctor()

    def issue_token(self):
        path = "/api/token/"
        require(self.request("GET", path)["total"] == 0, "Token list must start empty")
        self.request("POST", path, {"name": NAME, "remain_quota": QUOTA,
                                   "unlimited_quota": False, "expired_time": -1})
        rows = self.request("GET", path + "search?keyword=" + NAME)
        require(rows["total"] == 1, "Expected one matching token")
        row = rows["items"][0]
        token_id = row["id"]
        detail = self.request("GET", path + str(token_id))
        require(detail["name"] == NAME and detail["remain_quota"] == QUOTA
                and detail["expired_time"] == -1 and not detail["unlimited_quota"], "Wrong token settings")
        key = self.request("POST", f"{path}{token_id}/key")["key"]
        require(key and "*" not in key and row["key"] == detail["key"] != key
                and "*" in row["key"], "Expected masked list/detail and a usable full key")
        self.record(token_id=token_id, masked=True)
        return token_id, key

    def tokens(self):
        token_id, key = self.issue_token()
        usage = self.request("GET", "/api/usage/token/", token=key)
        require(usage["name"] == NAME and usage["total_granted"] == usage["total_available"] == QUOTA
                and usage["total_used"] == usage["expires_at"] == 0, "Wrong initial token usage")
        self.request("DELETE", f"/api/token/{token_id}")
        require(self.request("GET", "/api/token/")["total"] == 0, "Token was not removed")
        self.request("GET", "/v1/models", token=key, status=401)

    def add_channel(self, base_url, key):
        channel = {"name": "verify-channel", "type": 1, "group": "default",
                   "models": MODEL, "key": key, "base_url": base_url}
        self.request("POST", "/api/channel/", {"mode": "single", "channel": channel})
        rows = self.request("GET", "/api/channel/")["items"]
        require(len(rows) == 1 and rows[0]["name"] == channel["name"]
                and rows[0]["models"] == MODEL and rows[0]["base_url"] == base_url,
                "Stored channel differs from submitted channel")
        return rows[0]["id"]

    def channels(self):
        token_id, key = self.issue_token()
        require(self.request("GET", "/v1/models", token=key)["data"] == [], "Expected empty catalog")
        channel_id = self.add_channel(f"http://{HOST}", secrets.token_hex(16))
        models = self.request("GET", "/v1/models", token=key)["data"]
        require([m["id"] for m in models] == [MODEL], "Channel model not visible to token")
        self.request("DELETE", f"/api/channel/{channel_id}")
        require(self.request("GET", "/api/channel/")["total"] == 0, "Channel was not removed")
        require(self.request("GET", "/v1/models", token=key)["data"] == [], "Deleted model still listed")
        self.request("DELETE", f"/api/token/{token_id}")

    def chat(self):
        token_id, key = self.issue_token()
        before = self.request("GET", "/api/user/self")
        with HTTPServer((HOST, 0), Provider) as upstream:
            upstream.key = secrets.token_hex(16)
            upstream.hits = 0
            channel_id = self.add_channel(f"http://{HOST}:{upstream.server_port}", upstream.key)
            thread = Thread(target=upstream.serve_forever, daemon=True)
            thread.start()
            try:
                result = self.request("POST", "/v1/chat/completions",
                                      {"model": MODEL, "messages": PROMPT, "stream": False}, token=key)
                request_id = self.request_id
            finally:
                upstream.shutdown()
                thread.join()
            self.record(provider_hits=upstream.hits)
            require(upstream.hits == 1, "Expected one matching request at the local provider")
        require(result["choices"][0]["message"]["content"] == "verify-ok"
                and result["usage"] == USAGE, "Unexpected completion or usage")
        require(request_id, "Missing chat request ID")
        logs = self.request("GET", "/api/log/self?type=2&request_id=" + request_id)
        require(logs["total"] == 1, "Expected one consumption log for the chat request")
        log = logs["items"][0]
        require(log["request_id"] == request_id and log["token_name"] == NAME
                and log["model_name"] == MODEL and log["quota"] > 0
                and log["prompt_tokens"] == USAGE["prompt_tokens"]
                and log["completion_tokens"] == USAGE["completion_tokens"], "Incorrect consumption record")
        after = self.request("GET", "/api/user/self")
        usage = self.request("GET", "/api/usage/token/", token=key)
        require(before["quota"] - after["quota"] == log["quota"] == usage["total_used"]
                == QUOTA - usage["total_available"], "Wallet, consumption log and token disagree")
        self.request("DELETE", f"/api/channel/{channel_id}")
        self.request("DELETE", f"/api/token/{token_id}")

    def run(self, feature):
        actions = {"doctor": self.doctor, "session": self.session, "tokens": self.tokens,
                   "channels": self.channels, "chat": self.chat}
        if feature not in actions:
            self.feature = "command"
            raise ValueError("Expected doctor, session, tokens, channels or chat. Use cleanup at the prompt.")
        self.feature = feature
        actions[feature]()
        self.record(result="PASS")
        print("PASS", feature, flush=True)


class Provider(BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if (self.path != "/v1/chat/completions" or body.get("model") != MODEL
                or body.get("messages") != PROMPT or body.get("stream")
                or self.headers.get("Authorization") != "Bearer " + self.server.key):
            self.send_error(400, "Unexpected upstream request")
            return
        self.server.hits += 1
        reply = {"id": "chatcmpl-verify", "object": "chat.completion", "model": MODEL,
                 "created": int(time.time()), "usage": USAGE,
                 "choices": [{"index": 0, "finish_reason": "stop",
                              "message": {"role": "assistant", "content": "verify-ok"}}]}
        data = json.dumps(reply).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


def main():
    require(Path.cwd() == Path("/tmp") and PROOF.is_dir() and Path("new-api").is_file(),
            "Use the verify launcher")
    version = "verify-" + (PROOF / "build.sha256").read_text().strip()[:16]
    env = {"HOME": "/tmp", "PORT": str(PORT), "SQLITE_PATH": "gateway.db",
           "SESSION_SECRET": secrets.token_hex(32), "VERSION": version}
    with open("server.log", "wb") as log:
        process = subprocess.Popen(["./new-api"], env=env, stdout=log, stderr=subprocess.STDOUT)
        gateway = Gateway(process, version)
        try:
            gateway.launch()
            print(f"READY {version} http://{HOST}:{PORT} (private)", flush=True)
            if sys.argv[1:]:
                for feature in sys.argv[1:]:
                    gateway.run(feature)
            else:
                while True:
                    try:
                        feature = input("verify> ").strip()
                    except EOFError:
                        break
                    if feature == "cleanup":
                        break
                    if feature:
                        gateway.run(feature)
        except BaseException as exc:
            gateway.record(result="FAIL", reason=str(exc))
            raise
        finally:
            process.terminate()
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            gateway.feature = "cleanup"
            gateway.record(stopped=True, exit_code=process.returncode)
        require(process.returncode == 0, f"Gateway shutdown returned {process.returncode}")


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    main()

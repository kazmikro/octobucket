#!/usr/bin/env python3
"""Stage 5 smoke checks inside the installed Flatpak (cases 5.1-5.3).

Talks JSON-RPC to the sandboxed octod exactly like the GUI does, then starts
the GUI offscreen. Needs the S3 test environment (`make rustfs-up`).

The keyring check stores a test secret in the real Secret Service (KWallet /
GNOME Keyring) through the sandbox and removes it again.
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time

APP = sys.argv[1] if len(sys.argv) > 1 else "io.github.kazmikro.octobucket"
ENDPOINT = os.environ.get("OCTO_TEST_S3_ENDPOINT", "http://127.0.0.1:19000")
KEY = os.environ.get("OCTO_TEST_S3_KEY", "octoroot")
SECRET = os.environ.get("OCTO_TEST_S3_SECRET", "octoroot-secret-0001")

failures = []


def check(cond, what):
    print(("  ok   " if cond else "  FAIL ") + what)
    if not cond:
        failures.append(what)
    return cond


class Octod:
    def __init__(self, env):
        args = ["flatpak", "run", "--command=/app/libexec/octobucket/octod"]
        args += [f"--env={k}={v}" for k, v in env.items()]
        args += [APP, "-debug-api"]
        self.p = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.next = 0

    def call(self, method, params=None, timeout=60):
        self.next += 1
        req = {"jsonrpc": "2.0", "id": self.next, "method": method}
        if params is not None:
            req["params"] = params
        self.p.stdin.write(json.dumps(req) + "\n")
        self.p.stdin.flush()
        deadline = time.time() + timeout
        while time.time() < deadline:
            line = self.p.stdout.readline()
            if not line:
                raise RuntimeError("octod exited: " + self.p.stderr.read()[-2000:])
            msg = json.loads(line)
            if msg.get("id") == self.next:
                if "error" in msg:
                    raise RuntimeError(f"{method}: {msg['error']}")
                return msg["result"]
        raise TimeoutError(method)

    def close(self):
        self.p.stdin.close()
        try:
            self.p.wait(10)
        except subprocess.TimeoutExpired:
            self.p.kill()
        return self.p.stderr.read()


def stand_input(name):
    return {"name": name, "provider": "rustfs",
            "settings": {"endpoint": ENDPOINT, "region": "us-east-1", "accessKeyId": KEY, "pathStyle": True},
            "secrets": {"secretAccessKey": SECRET}}


def main():
    home = os.path.expanduser("~")
    work = tempfile.mkdtemp(prefix="octobucket-smoke-", dir=os.path.join(home, ".cache"))
    cfg = os.path.join(work, "config")
    os.makedirs(cfg)
    try:
        print("5.1 bundled backend, rclone, network, filesystem")
        d = Octod({"OCTOD_CONFIG_DIR": cfg, "OCTOD_KEYRING": "memory"})
        hello = d.call("hello", {"client": "smoke", "protocolVersion": 1})
        check(hello["name"] == "octod", f"octod answers hello (version {hello['version']})")
        rc = d.call("rclone.info")
        check(rc["path"] == "/app/bin/rclone", f"bundled rclone {rc['version']} at {rc['path']}")
        conn = d.call("connection.create", stand_input("smoke"))["id"]
        t = d.call("connection.test", {"id": conn})
        check(t["bucketCount"] >= 3, f"S3 from the sandbox: {t['bucketCount']} buckets, {t['latencyMs']} ms")
        page = d.call("object.list", {"connectionId": conn, "bucket": "seed-plain", "prefix": "nested/a/"})
        check(len(page["objects"]) == 1 and page["prefixes"] == ["nested/a/b/"], "object listing")
        dest = os.path.join(work, "download")
        job = d.call("job.create", {"name": "smoke", "mode": "copy",
                                    "source": {"type": "connection", "connectionId": conn, "bucket": "seed-plain", "prefix": "nested"},
                                    "dest": {"type": "local", "path": dest}})
        d.call("job.run", {"id": job["id"]})
        state = ""
        for _ in range(300):
            state = d.call("job.get", {"id": job["id"]})["run"]["state"]
            if state in ("done", "failed", "canceled"):
                break
            time.sleep(0.1)
        check(state == "done" and os.path.exists(os.path.join(dest, "a", "b", "c", "d", "deep.txt")),
              "rclone copy bucket → home folder through the sandbox")
        log = d.close()
        check(SECRET not in log, "secret not in backend logs")

        print("5.3 Secret Service from the sandbox (stores and removes a test entry)")
        env = {"OCTOD_CONFIG_DIR": cfg}
        d = Octod(env)
        d.call("hello", {"client": "smoke", "protocolVersion": 1})
        kid = d.call("connection.create", stand_input("smoke-keyring"))["id"]
        d.close()
        with open(os.path.join(cfg, "connections.json")) as f:
            check(SECRET not in f.read(), "secret not in connections.json")
        d = Octod(env)  # new process: the secret must come from the keyring
        d.call("hello", {"client": "smoke", "protocolVersion": 1})
        try:
            t = d.call("connection.test", {"id": kid})
            check(t["bucketCount"] >= 3, "secret read back from the keyring after a restart")
        except RuntimeError as e:
            check(False, f"keyring round trip: {e}")
        d.call("connection.delete", {"id": kid})
        try:
            d.call("connection.test", {"id": kid})
            check(False, "connection removed")
        except RuntimeError as e:
            check("notFound" in str(e), "connection and keyring entry removed")
        d.close()

        print("5.1 GUI starts offscreen inside the sandbox")
        gui = subprocess.Popen(["flatpak", "run", "--env=QT_QPA_PLATFORM=offscreen", "--env=QT_FORCE_STDERR_LOGGING=1",
                                "--env=QT_LOGGING_RULES=octobucket.backend.info=true", f"--env=OCTOD_CONFIG_DIR={cfg}", APP],
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        time.sleep(6)
        subprocess.run(["flatpak", "kill", APP], check=False)
        out = gui.communicate(timeout=20)[0]
        check("backend ready" in out, "GUI started its backend")
        qml = [l for l in out.splitlines() if ".qml:" in l and "/org/kde/kirigami/" not in l]
        check(not qml, "no QML warnings" + ("" if not qml else ": " + qml[0]))
    finally:
        shutil.rmtree(work, ignore_errors=True)

    print()
    if failures:
        print(f"{len(failures)} check(s) failed")
        sys.exit(1)
    print("all Flatpak smoke checks passed")


if __name__ == "__main__":
    main()

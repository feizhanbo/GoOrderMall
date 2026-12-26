"""Windows binary smoke test. Uses a hidden, isolated console per child.

Requires Python 3 only for this test; it is not an application dependency.
Build bin/api.exe and bin/worker.exe with scripts/go.ps1 build -o bin/ ./cmd/...
"""
import ctypes
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
KERNEL = ctypes.WinDLL("kernel32", use_last_error=True)
KERNEL.SetConsoleCtrlHandler.argtypes = [ctypes.c_void_p, ctypes.c_bool]
children = []


def start(role, env, logdir):
    log = open(logdir / (role + "-" + str(len(children)) + ".log"), "w+b")
    startup = subprocess.STARTUPINFO()
    startup.dwFlags = subprocess.STARTF_USESHOWWINDOW
    startup.wShowWindow = 0
    # Some automation hosts ignore Ctrl+C; that flag is inherited by children.
    # Clear it before spawning Go, then ignore it only in this console helper.
    helper = (
        "import ctypes,subprocess,sys; "
        "k=ctypes.windll.kernel32; k.SetConsoleCtrlHandler(None,False); "
        "p=subprocess.Popen(sys.argv[1:]); "
        "k.SetConsoleCtrlHandler(None,True); sys.exit(p.wait())"
    )
    try:
        process = subprocess.Popen(
            [sys.executable, "-c", helper, str(ROOT / "bin" / (role + ".exe")), "-config", "configs/example.yaml"],
            cwd=ROOT, env=env, stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT,
            startupinfo=startup, creationflags=subprocess.CREATE_NEW_CONSOLE,
        )
    except BaseException:
        log.close()
        raise
    children.append((process, log))
    return process, log


def output(log):
    log.seek(0)
    return log.read().decode("utf-8")


def wait_for(check, process):
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        assert process.poll() is None, "process exited before readiness"
        if check():
            return
        time.sleep(0.05)
    raise AssertionError("startup timed out")


def ctrl_c(process):
    # Attach only to this test child's console. No events reach the caller's console.
    KERNEL.FreeConsole()
    if not KERNEL.AttachConsole(process.pid):
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        if not KERNEL.SetConsoleCtrlHandler(None, True):
            raise ctypes.WinError(ctypes.get_last_error())
        if not KERNEL.GenerateConsoleCtrlEvent(0, 0):  # CTRL_C_EVENT
            raise ctypes.WinError(ctypes.get_last_error())
        assert process.wait(timeout=12) == 0, "Ctrl+C did not produce a clean exit"
    finally:
        KERNEL.FreeConsole()


def health(url):
    try:
        with urllib.request.urlopen(url, timeout=1) as response:
            return response.status == 200 and json.load(response)["status"] == "ready"
    except (OSError, ValueError):
        return False


def main():
    env = {k: v for k, v in os.environ.items() if not k.startswith("ORDERSYS_")}
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    env["ORDERSYS_HTTP_ADDR"] = f"127.0.0.1:{port}"
    env["ORDERSYS_SHUTDOWN_TIMEOUT"] = "2s"
    base = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="ordersys-smoke-") as directory:
        try:
            api, api_log = start("api", env, Path(directory))
            worker, worker_log = start("worker", env, Path(directory))
            wait_for(lambda: health(base + "/ready"), api)
            wait_for(lambda: "no business tasks registered" in output(worker_log), worker)
            with urllib.request.urlopen(base + "/health") as response:
                assert response.status == 200 and json.load(response) == {"status": "ok"}
            duplicate, duplicate_log = start("api", env, Path(directory))
            assert duplicate.wait(timeout=10) != 0
            assert "listen API" in output(duplicate_log)
            invalid_env = dict(env, ORDERSYS_LOG_LEVEL="")
            invalid, invalid_log = start("worker", invalid_env, Path(directory))
            assert invalid.wait(timeout=10) != 0
            assert "configuration failed" in output(invalid_log)
            ctrl_c(api)
            ctrl_c(worker)
            assert "API stopped" in output(api_log)
            assert "Worker stopped" in output(worker_log)
            restarted, restarted_log = start("api", env, Path(directory))
            wait_for(lambda: health(base + "/ready"), restarted)
            ctrl_c(restarted)
            for _, log in children:
                for line in output(log).splitlines():
                    record = json.loads(line)
                    assert record["service"] in ("api", "worker")
            print(json.dumps({"result": "PASS", "checks": [
                "independent API/Worker startup", "YAML with environment override",
                "health/readiness", "occupied port failure", "empty config failure",
                "actual CTRL_C_EVENT exits 0", "port reuse and restart", "JSON-only logs"
            ]}))
        finally:
            for process, log in children:
                if process.poll() is None:
                    # Failure cleanup only; this never counts as graceful-stop evidence.
                    subprocess.run(
                        ["taskkill", "/PID", str(process.pid), "/T", "/F"],
                        check=True, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE,
                    )
                    process.wait(timeout=5)
                log.close()


if __name__ == "__main__":
    main()

"""Check that the private login window quits when its owning process disappears."""

import os
import signal
import subprocess
import sys
import time


def running(pid):
    result = subprocess.run(
        ["ps", "-p", str(pid), "-o", "stat="], capture_output=True, text=True
    )
    return result.returncode == 0 and not result.stdout.lstrip().startswith("Z")


def check(binary):
    parent = subprocess.Popen(
        [sys.executable, __file__, "--owner", binary], stdout=subprocess.PIPE, text=True
    )
    pid = None
    try:
        pid = int(parent.stdout.readline())
        time.sleep(2)
        assert running(pid), "login helper exited before its owner"
        parent.kill()
        parent.wait()
        for _ in range(50):
            if not running(pid):
                print("RuTracker login helper exited after its owner.")
                return
            time.sleep(0.1)
        raise AssertionError("login window outlived its owner")
    finally:
        if parent.poll() is None:
            parent.kill()
            parent.wait()
        if pid and running(pid):
            os.kill(pid, signal.SIGTERM)


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--owner":
        login = subprocess.Popen(
            [sys.argv[2], "rutracker"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL
        )
        print(login.pid, flush=True)
        signal.pause()
    else:
        check(sys.argv[1])

"""Embedded POSIX supervisor. SSH stdin is private to this process."""
import os
import pwd
import select
import signal
import subprocess
import sys
import time


def stop(child):
    # The unreaped leader pins the group ID until the signal has been sent.
    try:
        os.killpg(child.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    deadline = time.monotonic() + 0.8
    while time.monotonic() < deadline:
        child.poll()
        try:
            os.killpg(child.pid, 0)
        except ProcessLookupError:
            return True
        time.sleep(0.015)
    return False


shell = pwd.getpwuid(os.getuid()).pw_shell or "/bin/sh"
proc = subprocess.Popen([shell, "-c", sys.argv[1]], start_new_session=True,
                        stdin=subprocess.DEVNULL, stderr=subprocess.STDOUT)
while True:
    if select.select([0], [], [], 0.03)[0]:
        # EOF on disconnect also requests cleanup. Only a fresh challenge can
        # establish that the client received evidence for this cancellation.
        challenge = sys.stdin.buffer.readline(34)
        if stop(proc) and len(challenge) == 33 and challenge.endswith(b"\n"):
            os.write(2, challenge)
            sys.exit(0)
        sys.exit(1)
    status = proc.poll()
    if status is not None:
        sys.exit(status if status >= 0 else 128 - status)

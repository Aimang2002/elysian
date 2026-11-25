"""Test fixture: a looping Python "service" (for the python-venv runtime).

Like service.sh it is only for tests and the dev instance; it prints the
interpreter it runs under so a test can see the venv was used.
"""

import os
import sys
import time

interval = float(os.environ.get("FIXTURE_INTERVAL", "1"))
print(f"started pid={os.getpid()} python={sys.executable}", flush=True)
n = 0
while True:
    n += 1
    print(f"tick {n}", flush=True)
    time.sleep(interval)

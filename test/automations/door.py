"""The door between portal-api and katalog-manager: what an automation calls goes through it and is written down,
a line of JSON each, to /tap/exchanges.jsonl (the door of ../common/standin.py, in a process of its own)."""

import os
import threading

import standin  # beside this file in the container

PORT = 9106
CALLER, TARGET = "portal-api", "katalog-manager:8080"


if __name__ == "__main__":
    os.umask(0)
    standin.serve(PORT, standin.door(CALLER, TARGET))
    print("door: up", flush=True)
    threading.Event().wait()

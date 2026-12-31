"""The door between portal-api and katalog-manager: what an automation calls goes through it and is written down,
a line of JSON each, to /tap/exchanges.jsonl (the door of ../common/standin.py, in a process of its own).

Each portal-api has a port of its own, so that a line says which one called. On :9099 the test holds one request:

    POST /arm {"phase": "before" | "after", "contains": "<text of the body>"}
    GET  /held                      {"held": the request that is held, with its caller and headers, or null}
    POST /release {"drop": bool}    let it go on, or drop it where it is

"before" holds a request before the catalog has it, "after" holds its answer before the caller has it.

    POST /declare {"command": "<name>", "data": [...]}    from then on the catalog's descriptor declares that command's
                                                          data so
    POST /declare {"facts": [...]}                        from then on it declares those facts
    POST /declare {}                                      from then on it is as the catalog has it
"""

import gzip
import json
import os
import threading

import standin  # beside this file in the container

PORTS = {9106: "portal-api", 9107: "portal-api-2"}
CONTROL = 9099
DESCRIPTOR = "/.well-known/zaentrum-capability-v2.json"
TARGET = "katalog-manager:8080"

lock, released = threading.Lock(), threading.Event()
state = {"armed": None, "held": None, "drop": False, "declare": None}


def declared(value, said):
    """The descriptor with the command said names declaring said's data; how often it was found."""
    if isinstance(value, list):
        return sum(declared(v, said) for v in value)
    if not isinstance(value, dict):
        return 0
    if value.get("name") == said["command"] and "data" in value:
        value["data"] = said["data"]
        return 1
    return sum(declared(v, said) for v in value.values())


def rewrite(request, heads, raw):
    said = state["declare"]
    if not said or request.path != DESCRIPTOR:
        return heads, raw
    packed = raw[:2] == b"\x1f\x8b"
    descriptor = json.loads(gzip.decompress(raw) if packed else raw)
    if "facts" in said:
        descriptor["facts"] = said["facts"]
        print(f"door: {len(said['facts'])} fact(s) declared", flush=True)
    else:
        found = declared(descriptor, said)
        print(f"door: {said['command']} declared otherwise at {found} place(s)", flush=True)
    return [(k, v) for k, v in heads if k.lower() != "content-encoding"], json.dumps(descriptor).encode()


def gate(phase, caller, request, sent):
    body = sent.decode("utf-8", "replace")
    with lock:
        armed = state["armed"]
        if not armed or armed["phase"] != phase or armed["contains"] not in body:
            return True
        released.clear()
        state.update(armed=None, drop=False, held={
            "caller": caller, "phase": phase, "method": request.command, "path": request.path, "body": body,
            "headers": dict(request.headers.items())})
    released.wait(300)
    with lock:
        state["held"] = None
        return not state["drop"]


class Control(standin.Quiet):
    def do_GET(self):
        with lock:
            self.answer(200, {"held": state["held"]})

    def do_POST(self):
        said = json.loads(self.body() or b"{}")
        with lock:
            if self.path == "/arm":
                state["armed"] = said
            elif self.path == "/declare":
                state["declare"] = said or None
            else:
                state["drop"] = bool(said.get("drop"))
                state["armed"] = None
                released.set()
        self.answer(200, {})


if __name__ == "__main__":
    os.umask(0)
    for port, caller in PORTS.items():
        standin.serve(port, standin.door(caller, TARGET, gate, rewrite))
    standin.serve(CONTROL, Control)
    print("door: up", flush=True)
    threading.Event().wait()

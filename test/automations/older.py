"""One of the two at the last release and the other under test (README.md): what each says it can't do, and that
nothing hangs.

older-catalog: the last release's katalog-manager, which declares no command for automations.
older-portal: the last release's portal-api, which keeps and approves automations and has nothing that runs them.
"""

import datetime
import json
import time

from stand import Stopped, say

SOON = 30  # within so many seconds every request is answered
NEEDS = ("catalog failed", "catalog retry all")


class Asked:
    """portal-api's routes, each answer timed."""

    def __init__(self, t):
        self.t, self.slowest = t, (0.0, "")

    def __call__(self, method, path, body=None):
        began = time.time()
        status, _, got = self.t.s.http(method, "portal-api", "/api/portal" + path, body, timeout=SOON)
        took = time.time() - began
        self.slowest = max(self.slowest, (took, f"{method} {path}"))
        say(f"  {method} /api/portal{path}: {status} in {took:.1f} s: {json.dumps(got, default=str)[:600]}")
        return status, got

    def held(self):
        self.t.holds(f"every request was answered within {SOON} s", self.slowest[0] < SOON,
                     f"{self.slowest[1]}: {self.slowest[0]:.0f} s")


def up(t):
    t.s.start()
    t.s.up("katalog-manager")
    t.s.ready("katalog-manager")
    t.s.up("door")
    t.s.ready("door")  # portal-api asks for the catalog's descriptor as it starts
    t.s.up("portal-api")
    t.s.ready("portal-api")
    t.s.wait("portal-api has the catalog's descriptor", lambda: any(
        e["path"].startswith("/.well-known/") and e["status"] == 200 for e in t.s.exchanges()), 90, 3)


def offered(t, ask):
    """The palette once it has asked the services: the names of the commands a step may take, and the answer."""
    def look():
        status, got = ask("GET", "/automation-steps")
        return got if status == 200 else None

    palette = t.s.wait("the palette answers", look, 90, 5)
    names = {c["name"] for s in palette["services"] for c in s["commands"] if not c.get("closed")}
    return names, palette


def queried(t):
    """What portal-api has sent to the catalog's GraphQL."""
    return [e for e in t.s.exchanges() if e["method"] == "POST"]


def catalog(t, code):
    up(t)
    ask = Asked(t)
    names, palette = offered(t, ask)
    t.holds("the palette offers neither catalog failed nor catalog retry all", not set(NEEDS) & names, sorted(names))

    status, made = ask("POST", "/automations", {"title": "nightly retry", "key": "nightly-retry"})
    if status != 201:
        raise Stopped(f"no automation was made: {status} {made}")
    name = made["name"]
    status, doc = ask("GET", f"/automations/{name}")
    status, draft = ask("PUT", f"/automations/{name}/draft", {"revision": doc["revision"], "code": code})
    said = json.dumps([draft.get("fault"), draft.get("problems")]) if status == 200 else ""
    t.holds("the draft is kept, and says of both calls that they can't be made",
            status == 200 and all(step in said for step in ("failed-steps", "again")), (status, draft))
    status, asked = ask("GET", f"/automations/{name}/changes")
    body = {"revision": asked.get("revision", draft.get("revision")), "note": "by hand",
            "hash": asked.get("hash", ""), "declared": asked.get("declared", "")} if status == 200 else \
        {"revision": draft.get("revision"), "note": "by hand", "hash": "", "declared": ""}
    status, published = ask("POST", f"/automations/{name}/publish", body)
    t.holds("publishing it is refused, and the answer says why", 400 <= status < 500 and bool(published.get("error")),
            (status, published))
    status, page = ask("GET", f"/automations/{name}")
    t.holds("the automation is not on", status == 200 and page.get("state") != "on", page.get("state"))
    status, started = ask("POST", f"/automations/{name}/start")
    t.holds("nothing is started by hand, and the answer says why", status == 409 and bool(started.get("error")),
            (status, started))
    status, runs = ask("GET", f"/automations/{name}/runs")
    t.holds("there is no run", status == 200 and runs.get("total") == 0, (status, runs))
    t.holds("the catalog was sent nothing", not queried(t), [e["body"][:200] for e in queried(t)])
    ask.held()
    t.notes.append(f"With the last release's katalog-manager: the palette offers {len(names)} commands and says "
                   f"`{json.dumps([palette.get('leftOut'), [s.get('service') for s in palette['services']]], default=str)[:300]}`; "
                   f"publishing answers `{json.dumps(published)[:300]}`; the draft says `{said[:600]}`.")


def portal(t, code):
    up(t)
    ask = Asked(t)
    status, made = ask("POST", "/automations", {"title": "nightly retry", "key": "nightly-retry"})
    if status != 201:
        raise Stopped(f"no automation was made: {status} {made}")
    name = made["name"]

    # due in two minutes, so that there is something that would start by itself
    now = datetime.datetime.now(datetime.timezone.utc)
    due = (now + datetime.timedelta(minutes=2 if now.second < 30 else 3)).replace(second=0, microsecond=0)
    status, doc = ask("GET", f"/automations/{name}")
    status, draft = ask("PUT", f"/automations/{name}/draft", {
        "revision": doc["revision"], "code": code.replace("cron: 0 3 * * *", f"cron: {due.minute} {due.hour} * * *")})
    t.holds("the draft of the flow is kept", status == 200, (status, draft))
    status, asked = ask("GET", f"/automations/{name}/changes")
    published = None
    if status == 200:
        status, published = ask("POST", f"/automations/{name}/publish", {
            "revision": asked["revision"], "note": "by the schedule", "hash": asked["hash"], "declared": asked["declared"]})
    t.holds("publishing is answered: done, or refused with the reason", status == 200 or (
        400 <= status < 500 and isinstance(published, dict) and published.get("error")), (status, published))
    status, page = ask("GET", f"/automations/{name}")
    state = page.get("state") if status == 200 else status
    say(f"  published: the automation's state is {state}")

    status, started = ask("POST", f"/automations/{name}/start")
    t.holds("there is no start by hand: the route is not there", status in (404, 405), (status, started))
    status, runs = ask("GET", f"/automations/{name}/runs")
    t.holds("there are no runs: the route is not there", status in (404, 405), (status, runs))
    time.sleep(max(0, (due - datetime.datetime.now(datetime.timezone.utc)).total_seconds()) + 75)
    t.holds("its time passes, and the catalog is sent nothing", not queried(t), [e["body"][:200] for e in queried(t)])
    status, page = ask("GET", f"/automations/{name}")
    status_list, listed = ask("GET", "/automations")
    ask.held()
    t.notes.append(
        f"With the last release's portal-api: after publishing, the automation's page says state `{state}`, and after "
        f"its time `{page.get('state') if status == 200 else status}`; the list says automations enabled "
        f"`{listed.get('enabled') if status_list == 200 else status_list}`. A start by hand answers "
        f"{started!r:.120}.")

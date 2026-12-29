"""One of the two at the last release and the other under test (README.md): what each says it can't do, and that
nothing hangs.

older-catalog: the last release's katalog-manager, which lacks commands the catalog under test has.
older-portal: the last release's portal-api, which keeps and approves automations and has nothing that runs them.
"""

import datetime
import json
import time

from stand import Stopped, say

SOON = 30  # within so many seconds every request is answered
# a command of the catalog's that the last release has not, and a flow that calls it
LACKS = "catalog storages move"
MOVE = f"""flow: 1
title: move a title

starts:
  - id: by-hand
    kind: hand
    next: move

steps:
  - id: move
    kind: action
    command: {LACKS}
    with:
      id: "00000000-0000-0000-0000-000000000000"
      storage: media
    next: done

  - id: done
    kind: end
    outcome: done
"""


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


def catalog(t, name, failed):
    """With the services up and the nightly retry published (name): what the older catalog can do, and what it can't."""
    ask = Asked(t)
    names, _ = offered(t, ask)
    t.holds(f"the palette does not offer {LACKS}, which the last release's catalog has not", LACKS not in names,
            sorted(names))

    # what it has, it does: a run of the flow
    run = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.a_night(run, failed, "by hand", (0, 0))
    t.failed_again(failed)

    sent = len(queried(t))
    status, made = ask("POST", "/automations", {"title": "move a title", "key": "move-title"})
    if status != 201:
        raise Stopped(f"no automation was made: {status} {made}")
    other = made["name"]
    status, draft = ask("PUT", f"/automations/{other}/draft", {"revision": made["revision"], "code": MOVE})
    problems = draft.get("problems") if status == 200 else None
    t.holds("a flow that calls a command it has not: the draft is kept, and says so at that step",
            status == 200 and any(p.get("path", "").startswith("steps/move") for p in problems or []), (status, draft))
    status, asked = ask("GET", f"/automations/{other}/changes")
    asked = asked if status == 200 else {}
    status, published = ask("POST", f"/automations/{other}/publish", {
        "revision": asked.get("revision", draft.get("revision")), "note": "by hand", "hash": asked.get("hash", ""),
        "declared": asked.get("declared", "")})
    t.holds("publishing it is refused, and the answer says why", 400 <= status < 500 and bool(published.get("error")),
            (status, published))
    status, started = ask("POST", f"/automations/{other}/start")
    t.holds("nothing is started by hand, and the answer says why", status == 409 and bool(started.get("error")),
            (status, started))
    status, runs = ask("GET", f"/automations/{other}/runs")
    t.holds("there is no run", status == 200 and runs.get("total") == 0, (status, runs))
    t.holds("the catalog was sent nothing for it", len(queried(t)) == sent, [e["body"][:200] for e in queried(t)[sent:]])
    ask.held()
    t.notes.append(f"With the last release's katalog-manager: the nightly retry runs to its end. It has no `{LACKS}`: "
                   f"the draft of a flow calling it says `{json.dumps(problems)[:300]}`, publishing answers "
                   f"`{json.dumps(published)[:200]}`.")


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

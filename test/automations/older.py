"""One of the two at the last release and the other under test (README.md): what the release does and what it can't,
and that nothing hangs. The release is versions.json's "released".

older-catalog: the last release's katalog-manager, which lacks a command the catalog under test has.
older-portal: the last release's portal-api. Whether it runs automations it says itself, and the scenario expects the
one or the other of it: with nothing that runs them, nothing runs and nothing is lost; else the flow runs.
"""

import datetime
import json
import time

from stand import HERE, Stopped, say

SOON = 30  # within so many seconds every request is answered
# the fact the flow of fact.yaml starts by and waits for, which the last release's catalog neither declares nor sends
FACT = "catalog.step.ended"
DECLARED = {"name": FACT, "label": "step ended", "data": ["title", "file"]}
NOT_SENT = {("starts/failed/fact", "not-offered"), ("steps/ran/fact", "not-offered")}
OWN = ("catalog failed", "catalog retry all")  # the commands of nightly retry, which the last release's catalog has too
# a command of the catalog's that the last release has not, and a flow that calls it; nightly holds the catalog under
# test to offer it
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
NOT_OFFERED = [("move", "steps/move/command", "not-offered")]  # what is wrong with that flow: this, and nothing else
# what an automation's page says of it that stays as it is while nothing runs it
KEPT = ("version", "state", "draft", "approvedBy", "approvedOn", "hash", "definition", "lastRun")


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


def said(got):
    """An answer as an object: empty where it is something else."""
    return got if isinstance(got, dict) else {}


def found(problems):
    """What is wrong with a flow: (step, path, code) of each problem."""
    return [(p.get("step"), p.get("path"), p.get("code")) for p in problems or []]


def offered(t, ask):
    """The palette once it has asked the services: the names of the commands a step may take, and the answer."""
    def look():
        status, got = ask("GET", "/automation-steps")
        return got if status == 200 else None

    palette = t.s.wait("the palette answers", look, 90, 5)
    names = {c["name"] for s in palette["services"] for c in s["commands"]}
    return names, palette


def queried(t):
    """What portal-api has sent to the catalog's GraphQL."""
    return [e for e in t.s.exchanges() if e["method"] == "POST"]


def catalog(t, name, failed):
    """With the services up and the nightly retry published (name): what the older catalog can do, and what it can't."""
    ask = Asked(t)
    names, _ = offered(t, ask)
    t.holds(f"the palette offers the last release's own commands: {' and '.join(OWN)}", set(OWN) <= names, sorted(names))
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
    problems = found(said(draft).get("problems"))
    t.holds("a flow that calls a command it has not: the draft is kept, and says that of that step and nothing else",
            (status, problems) == (200, NOT_OFFERED), (status, draft))
    status, asked = ask("GET", f"/automations/{other}/changes")
    t.holds("what publishing it would approve is answered", status == 200, (status, asked))
    asked = said(asked) if status == 200 else {}
    status, published = ask("POST", f"/automations/{other}/publish", {
        "revision": asked.get("revision"), "note": "by hand", "hash": asked.get("hash", ""),
        "declared": asked.get("declared", "")})
    why = said(published)
    t.holds("publishing it is refused for that command, and for nothing else",
            (status, why.get("error"), found(said(why.get("values")).get("problems"))) == (422, "problems", NOT_OFFERED),
            (status, published))
    status, started = ask("POST", f"/automations/{other}/start")
    t.holds("nothing is started by hand: it was never approved", (status, said(started).get("error")) == (409, "not-approved"),
            (status, started))
    status, runs = ask("GET", f"/automations/{other}/runs")
    t.holds("there is no run", status == 200 and said(runs).get("total") == 0, (status, runs))
    t.holds("the catalog was sent nothing for it", len(queried(t)) == sent, [e["body"][:200] for e in queried(t)[sent:]])
    ask.held()
    t.notes.append(f"With the last release's katalog-manager: the nightly retry runs to its end. It has no `{LACKS}`: "
                   f"the draft of a flow calling it says `{json.dumps(problems)[:300]}`, publishing answers "
                   f"`{json.dumps(published)[:200]}`.")


def facts(t):
    """A flow by a fact with the last release's catalog, which declares no facts and sends none. Then as after going back
    to it from a catalog that declared them: the flow stands approved, and nothing sends its fact. That catalog is the
    last release's with the fact put into its descriptor at the door."""
    ask = Asked(t)
    code = (HERE / "fact.yaml").read_text()

    def offered_facts():
        status, got = ask("GET", "/automation-steps")
        return got["facts"] if status == 200 else None

    def publish(name):
        status, asked = ask("GET", f"/automations/{name}/changes")
        asked = said(asked) if status == 200 else {}
        return ask("POST", f"/automations/{name}/publish", {
            "revision": asked.get("revision"), "note": "by a fact", "hash": asked.get("hash", ""),
            "declared": asked.get("declared", "")})

    def refused(got):
        """Whether publishing was refused with not-offered at the start and at the wait."""
        status, why = got
        problems = found(said(said(why).get("values")).get("problems"))
        return (status, said(why).get("error")) == (422, "problems") and NOT_SENT <= {(p, c) for _, p, c in problems}

    offered_now = offered_facts()
    t.holds("the palette offers no fact of the last release's catalog", offered_now == [], offered_now)
    status, made = ask("POST", "/automations", {"title": "retry what failed", "key": "retry-failed"})
    if status != 201:
        raise Stopped(f"no automation was made: {status} {made}")
    name = made["name"]
    status, draft = ask("PUT", f"/automations/{name}/draft", {"revision": made["revision"], "code": code})
    problems = {(p, c) for _, p, c in found(said(draft).get("problems"))}
    t.holds("a flow by a fact it has not: the draft is kept, and says not-offered at its start and its wait",
            status == 200 and NOT_SENT <= problems, (status, draft))
    got = publish(name)
    t.holds("publishing it is refused with not-offered", refused(got), got)

    # a catalog that declared the fact, for the approval
    t.s.http("POST", "door", "/declare", {"facts": [DECLARED]}, token=None)
    try:
        t.s.wait("the palette offers the fact that is put into the descriptor", offered_facts, 120, 5)
        status, published = publish(name)
        t.holds("with a catalog that declares the fact the flow is published: the automation is on",
                (status, said(published).get("state")) == (200, "on"), (status, published))
    finally:
        t.s.http("POST", "door", "/declare", {}, token=None)  # and the last release's again

    def listed():
        status, got = ask("GET", "/automations")
        return got if status == 200 and FACT in got["factsAway"] else None

    t.s.wait("the fact is away", listed, 90, 3)
    t.s.wait("the palette offers no fact again", lambda: offered_facts() == [], 120, 5)
    away = listed()
    t.holds("the flow stands, and its fact is shown as away", away is not None and away["factsAway"] == [FACT]
            and [a["state"] for a in away["automations"] if a["name"] == name] == ["on"], away)
    status, page = ask("GET", f"/automations/{name}")
    t.holds("its page is answered, and says on", (status, said(page).get("state")) == (200, "on"), (status, page))
    status, draft = ask("PUT", f"/automations/{name}/draft",
                        {"revision": said(page).get("revision"),
                         "code": code.replace("title: retry what failed", "title: retry what has failed")})
    got = publish(name)
    t.holds("publishing another version is refused with not-offered", status == 200 and refused(got), (status, draft, got))

    # a step fails once more, and nothing says so
    before = t.failed_of(t.steps())
    for item, step in before:
        t.s.ask("mutation($id: ID!, $step: String!) { retryStep(itemId: $id, step: $step) { retried } }", id=item,
                step=step)
    t.failed_again(before)
    status, runs = ask("GET", f"/automations/{name}/runs")
    t.holds("a step ends, and nothing is started", status == 200 and said(runs).get("total") == 0, (status, runs))
    ask.held()
    t.notes.append("A flow by a fact with the last release's katalog-manager: publishing answers not-offered; approved "
                   "while the fact was declared, its start is away, and no step that ends starts a run.")


def portal(t, code, failed):
    """With the services up and the broken title standing failed (failed): the last release's portal-api with the flow."""
    t.s.wait("portal-api has the catalog's descriptor", lambda: any(
        e["path"].startswith("/.well-known/") and e["status"] == 200 for e in t.s.exchanges()), 90, 3)
    ask = Asked(t)
    status, made = ask("POST", "/automations", {"title": "nightly retry", "key": "nightly-retry"})
    if status != 201:
        raise Stopped(f"no automation was made: {status} {made}")
    name = made["name"]

    # whether it runs automations it says itself: a portal-api that does has the runs of each, one without has no route
    status, runs = ask("GET", f"/automations/{name}/runs")
    if status not in (200, 404):
        raise Stopped(f"whether the last release runs automations cannot be told: {status} {runs}")
    say(f"  the last release {'runs automations' if status == 200 else 'has nothing that runs automations'}")
    if status == 200:
        it_runs(t, name, code, failed)
    else:
        nothing_runs(t, ask, name, code, failed)
    ask.held()


def it_runs(t, name, code, failed):
    """The last release runs automations: the flow runs against the catalog under test."""
    t.palette(*OWN)
    t.save_and_publish(name, t.far_off(code), "by hand")
    run = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.a_night(run, failed, "by hand", (0, 0))
    t.failed_again(failed)
    t.notes.append("With the last release's portal-api, which runs automations: the flow runs against the catalog under "
                   "test.")


def nothing_runs(t, ask, name, code, failed):
    """The last release keeps and approves automations and runs none: its time passes, nothing runs, nothing is lost."""
    # due in two minutes, so that there is something that would start by itself
    now = datetime.datetime.now(datetime.timezone.utc)
    due = (now + datetime.timedelta(minutes=2 if now.second < 30 else 3)).replace(second=0, microsecond=0)
    status, doc = ask("GET", f"/automations/{name}")
    status, draft = ask("PUT", f"/automations/{name}/draft", {"revision": doc["revision"], "code": t.at_time(code, due)})
    t.holds("the draft of the flow is kept, without a fault or a problem",
            status == 200 and said(draft).get("fault") is None and not said(draft).get("problems"), (status, draft))
    status, asked = ask("GET", f"/automations/{name}/changes")
    t.holds("what publishing would approve is answered", status == 200, (status, asked))
    asked = said(asked) if status == 200 else {}
    status, published = ask("POST", f"/automations/{name}/publish", {
        "revision": asked.get("revision"), "note": "by the schedule", "hash": asked.get("hash", ""),
        "declared": asked.get("declared", "")})
    t.holds("the flow is published and approved: the automation is on",
            (status, said(published).get("state")) == (200, "on"), (status, published))
    status, page = ask("GET", f"/automations/{name}")
    page = said(page)
    t.holds("its page says so, of the first version", (status, page.get("state"), page.get("version")) == (200, "on", 1),
            (status, page))

    status, started = ask("POST", f"/automations/{name}/start")
    t.holds("there is no start by hand: the route is not there", status in (404, 405), (status, started))
    time.sleep(max(0, (due - datetime.datetime.now(datetime.timezone.utc)).total_seconds()) + 75)
    t.holds("its time passes, and the catalog is sent nothing", not queried(t), [e["body"][:200] for e in queried(t)])
    now_failed = t.failed_of(t.steps())
    t.holds("the failed steps stand as they did: none was tried again",
            {k: s["attempts"] for k, s in now_failed.items()} == {k: s["attempts"] for k, s in failed.items()},
            t.shown(now_failed))
    status, after = ask("GET", f"/automations/{name}")
    after = said(after)
    t.holds("nothing is lost: the automation is as it was published",
            status == 200 and [after.get(k) for k in KEPT] == [page.get(k) for k in KEPT],
            {k: (page.get(k), after.get(k)) for k in KEPT if page.get(k) != after.get(k)} or status)
    status_list, listed = ask("GET", "/automations")
    listed = said(listed)
    t.holds("it is in the list, on", status_list == 200 and [
        a["state"] for a in listed.get("automations", []) if a["name"] == name] == ["on"], (status_list, listed))
    t.notes.append(
        f"With the last release's portal-api, which runs nothing: after publishing, the automation's page says state "
        f"`{page.get('state')}`, and after its time `{after.get('state')}`; the list says automations enabled "
        f"`{listed.get('enabled')}`. A start by hand answers {started!r:.120}.")

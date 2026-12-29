"""A run held in the middle: paused, withdrawn, switched off and on, a command declared otherwise since the approval,
and the pass of a call sent again (README.md).

The middle of a run: the catalog has answered what failed, and the answer is held at the door (door.py) before
portal-api has it, so that retry all is still to come.
"""

import json
import time
import urllib.error
import urllib.request

from stand import Stopped, say

RETRY, FIND = "retryFailed", "processingOverview"
LONGER = 75  # longer than a hold that nobody tells again lasts, and several of the runner's looks
PASS_LIFE = 65  # longer than a pass lasts


def fresh(t):
    """The failed steps as the next run finds them."""
    failed = t.failed_of(t.steps())
    if not failed or any(s["status"] == "in_progress" for s in failed.values()):
        failed = t.stand_failed()
    return failed


def hold(t, name, phase, operation):
    """A run started by hand and held at the door: its id and the request that is held."""
    t.s.http("POST", "door", "/arm", {"phase": phase, "contains": operation}, token=None)
    run = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    held = t.s.wait(f"a request of run {run} is at the door",
                    lambda: t.s.http("GET", "door", "/held", token=None)[2]["held"], 120, 0.5)
    return run, held


def release(t, drop=False):
    t.s.http("POST", "door", "/release", {"drop": drop}, token=None)


def retried(t, since):
    """The requests of retry all since then: who, the status and the key."""
    return [(e["from"], e["status"], t.key_of(e)) for e in t.calls(RETRY)[since:]]


def refused(t, what, method, path, status, error):
    got, _, body = t.s.http(method, "portal-api", "/api/portal" + path)
    t.holds(what, (got, isinstance(body, dict) and body.get("error")) == (status, error), (got, body))


def done_once(t, what, run, failed, since):
    doc = t.ended(run)
    t.holds(f"{what}: the run ends done", doc["state"] == "done", doc)
    t.holds(f"{what}: retry all went to the catalog once, with the run's key",
            [(s, k) for _, s, k in retried(t, since)] == [(200, t.key_for(run))], retried(t, since))
    t.failed_again(failed, settle=5)


def paused(t, name, code):
    failed, since = fresh(t), len(t.calls(RETRY))
    run, _ = hold(t, name, "after", FIND)
    t.portal("POST", f"/automations/{name}/pause")
    release(t)
    time.sleep(LONGER)
    doc = t.portal("GET", f"/automation-runs/{run}")
    say(f"  paused, the run: {doc['state']} {doc.get('reason')}")
    t.holds("paused in the middle of a run: the run waits, and retry all is not called",
            doc["state"] not in ("done", "failed", "stopped") and not retried(t, since), (doc["state"], retried(t, since)))
    refused(t, "paused: nothing is started by hand", "POST", f"/automations/{name}/start", 409, "paused")
    t.portal("POST", f"/automations/{name}/resume")
    done_once(t, "resumed", run, failed, since)


def withdrawn(t, name, code):
    failed, since = fresh(t), len(t.calls(RETRY))
    run, _ = hold(t, name, "after", FIND)
    t.portal("POST", f"/automations/{name}/withdraw")
    release(t)
    doc = t.ended(run)
    t.holds("the approval withdrawn in the middle of a run: the run is stopped, as withdrawn",
            (doc["state"], doc.get("reason")) == ("stopped", "withdrawn"), doc)
    refused(t, "withdrawn: nothing is started by hand", "POST", f"/automations/{name}/start", 409, "not-approved")
    time.sleep(10)
    t.holds("withdrawn: retry all was never called", not retried(t, since), retried(t, since))
    t.save_and_publish(name, t.far_off(code, hours=13), "approved again")  # another time, so another version


def switched_off(t, name, code):
    fresh(t)
    since = len(t.calls(RETRY))
    run, _ = hold(t, name, "after", FIND)
    t.s.switched_off = True
    t.s.again("portal-api")
    release(t, drop=True)
    t.s.ready("portal-api")
    doc = t.ended(run, 120)
    t.holds("automations switched off in the middle of a run: the run is stopped, as switched off",
            (doc["state"], doc.get("reason")) == ("stopped", "switched-off"), doc)
    refused(t, "switched off: nothing is started by hand", "POST", f"/automations/{name}/start", 409, "automations-off")
    t.s.switched_off = False
    t.s.again("portal-api")
    t.s.ready("portal-api")
    time.sleep(LONGER)
    doc = t.portal("GET", f"/automation-runs/{run}")
    t.holds("switched on again: the stopped run stays stopped, and retry all was never called",
            doc["state"] == "stopped" and not retried(t, since), (doc["state"], retried(t, since)))
    t.palette("catalog failed", "catalog retry all")
    failed, since = fresh(t), len(t.calls(RETRY))
    run = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    done_once(t, "switched on again, a new run", run, failed, since)


def send(t, service, method, path, headers, body=None):
    """A request as it is given, byte for byte: the status and the answer."""
    request = urllib.request.Request(f"http://127.0.0.1:{t.s.PORTS[service]}{path}", data=body, headers=headers,
                                     method=method)
    try:
        with urllib.request.urlopen(request, timeout=60) as answer:
            return answer.status, answer.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")


def sent_again(t, name, code):
    """The pass of retry all, taken from the request at the door, sent again by somebody who has nothing else."""
    failed, since = fresh(t), len(t.calls(RETRY))
    run, held = hold(t, name, "before", RETRY)
    headers = {k: v for k, v in held["headers"].items()
               if k.lower() in ("authorization", "idempotency-key", "content-type")}
    body = held["body"].encode()
    release(t)
    t.holds("the run whose call was held ends done", t.ended(run)["state"] == "done")
    first = [json.loads(e["answer"]).get("data") for e in t.calls(RETRY)[since:]]
    if len(first) != 1:
        raise Stopped(f"retry all went to the catalog {len(first)} times")
    runs = t.portal("GET", f"/automations/{name}/runs")["total"]
    titles = t.s.sql("SELECT count(*) FROM com_nalet_katalog_items")
    without_key = {k: v for k, v in headers.items() if k.lower() != "idempotency-key"}
    pass_alone = {k: v for k, v in headers.items() if k.lower() == "authorization"}
    bare = {k: v for k, v in headers.items() if k.lower() != "authorization"}

    status, said = send(t, "katalog-manager", "POST", held["path"], headers, body)
    t.holds("the same request sent again is answered with the first answer",
            status == 200 and json.loads(said).get("data") == first[0], (status, said[:300], first))
    for what, path, with_, data, statuses in (
            ("the pass without the call's key", held["path"], without_key, body, (403,)),
            ("the pass with another key", held["path"], without_key | {"Idempotency-Key": f"{run}/again:1/2"}, body,
             (403,)),
            ("the pass with another request", held["path"], headers,
             json.dumps({"query": "mutation { retryFailed(step: \"transcode\") { retried } }"}).encode(), (403,)),
            ("the pass at another route", "/api/ingest", headers,
             json.dumps({"path": "/var/lib/katalog/media/x.mkv", "type": "movie", "title": "Automation Film 99",
                         "year": 2099}).encode(), (403,)),
            ("retry all without a sign-in and without a pass", held["path"], bare, body, (401, 403))):
        status, said = send(t, "katalog-manager", "POST", path, with_, data)
        t.holds(f"{what} is refused by katalog-manager", status in statuses, (status, said[:300]))
    for method, path in (("GET", "/automations"), ("POST", f"/automations/{name}/start"),
                         ("POST", f"/automations/{name}/pause"), ("POST", "/automations/resume-restored")):
        for what, with_ in (("with the pass", pass_alone), ("without a sign-in", {})):
            status, said = send(t, "portal-api", method, "/api/portal" + path, with_)
            t.holds(f"{method} /api/portal{path} {what} is refused by portal-api", status in (401, 403),
                    (status, said[:300]))
    time.sleep(PASS_LIFE)
    status, said = send(t, "katalog-manager", "POST", held["path"], headers, body)
    t.holds("the same request is refused once the pass has run out", status == 401, (status, said[:300]))
    t.failed_again(failed, settle=5)
    t.holds("none of it started a run or made a title",
            t.portal("GET", f"/automations/{name}/runs")["total"] == runs
            and t.s.sql("SELECT count(*) FROM com_nalet_katalog_items") == titles)


def declared_otherwise(t, name, code):
    """retry all declared with one kind of data more than was approved, as an update of the catalog might."""
    fresh(t)
    since = len(t.calls(RETRY))
    run, _ = hold(t, name, "after", FIND)
    t.portal("POST", f"/automations/{name}/pause")
    release(t)
    t.s.http("POST", "door", "/declare", {"command": "retry all", "data": ["title", "log", "person"]}, token=None)
    try:
        time.sleep(40)  # longer than portal-api keeps a descriptor
        t.portal("POST", f"/automations/{name}/resume")
        doc = t.ended(run, 180)
        say(f"  declared otherwise, the run: {doc['state']} {doc.get('reason')}")
        t.holds("a command declared otherwise since the approval, in the middle of a run: the run fails there",
                (doc["state"], doc.get("reason")) == ("failed", "command-changed"), doc)
        t.holds("declared otherwise: retry all was not called", not retried(t, since), retried(t, since))
        status, _, body = t.s.http("POST", "portal-api", f"/api/portal/automations/{name}/start")
        t.holds("declared otherwise: nothing is started by hand until it is approved",
                status == 409 and isinstance(body, dict) and body.get("error") == "not-approved", (status, body))
        t.holds("declared otherwise: retry all was not called by that either", not retried(t, since), retried(t, since))
        raised = alert(t, name, "active")
        t.holds("the run that failed raises the alert that the automation stopped",
                raised is not None and "command changed" in json.dumps(raised), raised or t.alerts_stopped())
    finally:
        t.s.http("POST", "door", "/declare", {}, token=None)
    time.sleep(40)  # the catalog declares it as before again, and portal-api has asked for it again
    failed, since = fresh(t), len(t.calls(RETRY))
    run = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    done_once(t, "declared as approved again", run, failed, since)
    t.holds("the alert ends once a run has ended done", alert(t, name, "ended") is not None, t.alerts_stopped())


def alert(t, name, state):
    """The alert that the automation stopped, once it is in that state; None where it is not within the time of two
    checks of the alerts."""
    def look():
        return next((a for a in t.alerts_stopped() if a["about"] == name and a["state"] == state), None)

    try:
        return t.s.wait(f"the alert of {name} is {state}", look, 150, 5)
    except Stopped:
        return None


def run(t, name, code, failed):
    for what, part in (("paused in the middle of a run", paused),
                       ("the approval withdrawn in the middle of a run", withdrawn),
                       ("switched off and on in the middle of a run", switched_off),
                       ("a pass sent again", sent_again),
                       ("a command declared otherwise since the approval", declared_otherwise)):
        t.part(what, part, t, name, code)
        release(t, drop=True)  # nothing stays held for the next part

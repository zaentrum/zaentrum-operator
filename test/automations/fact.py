"""A flow that a fact starts, that asks the admins, calls, and waits for the fact of what it called (fact.yaml,
README.md).

The facts are the catalog's own: a step of a title that ends. What the test says of them it reads from the bus and from
what portal-api wrote of them, and what it says of the runs from portal-api's routes. A title handed over with a broken
file is one failed step, and so one fact that the flow starts by.

A title that no run has tried again is a quiet one: where a worker says once more that its step failed, the fact names
no run. That is how a fact is made where the analyzer is stopped, or the bus is.
"""

import datetime
import json
import threading
import time

from killed import LOCK, Gate
from stand import HERE, Stopped, say

FACT = "catalog.step.ended"
TOPIC = "stube." + FACT
AUTOMATION = "own.retry-failed"
RETRY = "retryStep"
PORTALS = ("portal-api", "portal-api-2")
LOOKS = 12  # s: two looks of the runner, which looks every five
ANSWER_WITHIN, DONE_WITHIN = 40, 45  # s, where the test waits for a limit to pass
TITLE, RETITLED = "title: retry what failed", "title: retry what has failed"  # what makes another version of the flow


# ---- the catalog


def new_title(t):
    """One more title handed over with a broken file: its id."""
    before = set(t.titles)
    t.hand_over_broken(1, first=len(t.titles) + 1)
    return (set(t.titles) - before).pop()


def failed_step(t, item):
    """Waits until the title stands with a failed step: what the catalog says of it."""
    def look():
        got = t.s.ask("query($id: ID!) { item(id: $id) { processingSteps { step status attempts } } }", id=item)["item"]
        steps = got["processingSteps"]
        if any(s["status"] == "in_progress" for s in steps):
            return None
        return [s for s in steps if s["status"] == "failed"]

    return t.s.wait(f"a step of {t.titles[item]} stands failed", look, 240, 3)[0]


def fails_again(t, item, step):
    """A worker's report that the title's failed step ran once more and failed: the catalog's own end of a step."""
    for body in ({"status": "in_progress"}, {"status": "failed", "error": "the file can't be read"}):
        status, _, got = t.s.http("PUT", "katalog-manager", f"/api/analyze/items/{item}/steps/{step}", body)
        if status != 200:
            raise Stopped(f"the report of step {step} of {t.titles[item]}: {status} {got}")


def on_the_bus(t):
    """{eventId: fact} of the failed steps the catalog has said on the bus."""
    p = t.s.compose("exec", "-T", "kafka", "/opt/kafka/bin/kafka-console-consumer.sh", "--bootstrap-server", "kafka:9092",
                    "--topic", TOPIC, "--from-beginning", "--timeout-ms", "5000", check=False)
    said = [json.loads(line) for line in p.stdout.splitlines() if line.startswith("{")]
    return {f["eventId"]: f for f in said if f.get("outcome") == "failed"}


# ---- what portal-api wrote of the facts


def read_by_portal(t, item, after=0, timeout=150):
    """Waits until portal-api has written a failed fact about the title after that number: (number, eventId, runId) of
    the first of them."""
    query = ("SELECT number, event, run_id FROM automation_facts "
             f"WHERE name = '{FACT}' AND subject = 'item:{item}' AND body::json ->> 'outcome' = 'failed' "
             f"AND number > {after} ORDER BY number")
    rows = t.s.wait(f"portal-api has read the fact about {t.titles[item]}", lambda: t.s.sql(query, "portal"), timeout, 2)
    number, event, run = rows[0]
    return int(number), event, run


def rows_of(t, event):
    """How many facts portal-api keeps of that eventId."""
    return int(t.s.sql(f"SELECT count(*) FROM automation_facts WHERE event = '{event}'", "portal")[0][0])


def dealt(t, number):
    """Waits until the automation's place in the facts is at that number or past it: it has looked at the fact."""
    query = f"SELECT number FROM automation_fact_places WHERE name = '{AUTOMATION}' AND number >= {number}"
    t.s.wait(f"the automation has looked at fact {number}", lambda: t.s.sql(query, "portal"), 120, 1)


# ---- the runs and their questions


def runs(t, api="portal-api"):
    return t.portal("GET", f"/automations/{AUTOMATION}/runs?limit=200", api=api)["runs"]


def about(t, item, api="portal-api"):
    """The runs about the title, the newest first."""
    return [r for r in runs(t, api) if (r.get("about") or {}).get("itemId") == item]


def page(t, run, api="portal-api"):
    return t.portal("GET", f"/automation-runs/{run}", api=api)


def asks(t, item, had=0, api="portal-api", timeout=150):
    """Waits until there is one run about the title more than it had, and it asks: the run's page."""
    def look():
        found = about(t, item, api)
        if len(found) <= had:
            return None
        doc = page(t, found[0]["id"], api)
        return doc if doc.get("questions") else None

    try:
        return t.s.wait(f"a run about {t.titles[item]} asks", look, timeout, 3)
    except Stopped as e:
        raise Stopped(f"{e}: runs about it {about(t, item, api)}, of {len(runs(t, api))}")


def step(doc, name):
    """The row of the step in the run's page, or an empty one."""
    return next((s for s in doc["steps"] if s["step"] == name), {})


def text_of(row, part="answer"):
    return json.loads((row.get(part) or {}).get("text") or "null")


def answer(t, run, path, yes, who="admin", api="portal-api"):
    status, _, got = t.s.http("POST", api, f"/api/portal/automation-runs/{run}/answer", {"step": path, "yes": yes}, who)
    return status, got


def close(t, *docs):
    """Each run that still asks is answered no, so that it holds no place among those that are at once."""
    for doc in docs:
        status, got = answer(t, doc["id"], doc["questions"][0]["path"], False)
        if status != 200:
            t.holds(f"the run {doc['id']} is answered no, to be done with it", False, (status, got))
    for doc in docs:
        t.ended(doc["id"], 180)


def settings(t, **parameters):
    t.portal("PATCH", f"/automations/{AUTOMATION}/settings",
             {"parameters": {name.replace("_", "-"): value for name, value in parameters.items()}})


def notices(t, who="admin"):
    return t.portal("GET", "/automation-notices", token=who)


def told(t, run):
    """What the run told: the titles of its tell steps. A notice's own title is the automation's."""
    return [n["step"] for n in notices(t)["notices"] if n.get("run") == run]


# ---- the parts


def offers(t):
    """The palette offers the fact of katalog-manager's descriptor, with its label and its fields."""
    last = [None]

    def look():
        last[0] = p = t.portal("GET", "/automation-steps")
        named = {c["name"] for s in p["services"] for c in s["commands"]}
        return p if any(f["name"] == FACT for f in p["facts"]) and "catalog retry" in named else None

    p = t.s.wait("the palette offers the fact and the command retry", look, 120, 3)
    fact = next(f for f in p["facts"] if f["name"] == FACT)
    fields = {f["path"]: f for f in fact["fields"]}
    t.holds(f"the palette offers {FACT} from katalog-manager's descriptor, with its label",
            (fact["label"], fact["service"]) == ("step ended", "catalog"), {k: fact[k] for k in ("label", "service")})
    t.holds("and with its fields, from the fact's schema",
            {"itemId", "extraId", "step", "outcome", "reason", "attempt", "runId"} <= set(fields)
            and "failed" in (fields["outcome"].get("values") or []), fields)
    t.holds("no fact of a descriptor is left unread", p["factsUnread"] == [], p["factsUnread"])


def nobody_offers(t, code):
    """A flow that starts by a fact nobody offers is not published."""
    made = t.portal("POST", "/automations", {"title": "nobody sends", "key": "nobody-sends"}, want=201)
    other = code.replace(f"fact: {FACT}", "fact: catalog.step.nobody", 1)
    draft = t.portal("PUT", f"/automations/{made['name']}/draft", {"revision": made["revision"], "code": other})
    problems = [(p["path"], p["code"]) for p in draft["problems"] or []]
    wanted = ("starts/failed/fact", "not-offered")
    t.holds("a start by a fact that nobody offers: the draft says not-offered there", wanted in problems, draft)
    asked = t.portal("GET", f"/automations/{made['name']}/changes")
    status, _, got = t.s.http("POST", "portal-api", f"/api/portal/automations/{made['name']}/publish",
                              {"revision": asked["revision"], "note": "by hand", "hash": asked["hash"],
                               "declared": asked["declared"]})
    refused = isinstance(got, dict) and (status, got.get("error")) == (422, "problems")
    said = [(p["path"], p["code"]) for p in ((got.get("values") or {}).get("problems") or [])] if refused else []
    t.holds("publishing it is refused with not-offered", refused and wanted in said, (status, got))


def before_the_approval(t, code):
    """A title fails, and only then the flow is made and published: the fact is read, and starts nothing."""
    old = new_title(t)
    failed_step(t, old)
    made = t.portal("POST", "/automations", {"title": "retry what failed", "key": "retry-failed"}, want=201)
    if made["name"] != AUTOMATION:
        raise Stopped(f"the automation is named {made['name']}, not {AUTOMATION}")
    t.save_and_publish(AUTOMATION, code, "started by a fact")
    number, _, _ = read_by_portal(t, old)
    dealt(t, number)
    t.holds("a fact from before the approval is read, and starts nothing", not runs(t), runs(t))
    return old


def three_questions(t):
    """Three titles handed over broken: each failed step starts one run, and each run asks."""
    three = [new_title(t) for _ in range(3)]
    docs = [asks(t, item) for item in three]
    for item in three:
        dealt(t, read_by_portal(t, item)[0])
    said = on_the_bus(t)
    found = runs(t)
    t.holds("three titles failed: three runs, each started by a fact, one about each title",
            len(found) == 3 and {r["startKind"] for r in found} == {"fact"}
            and sorted((r.get("about") or {}).get("itemId", "") for r in found) == sorted(three), found)
    t.holds("each run's fact is the failed step of its title, as the bus has it",
            all(d["fact"]["name"] == FACT and said.get(d["fact"]["eventId"], {}).get("itemId") == item
                for d, item in zip(docs, three)),
            {"facts": [d.get("fact") for d in docs], "bus": list(said.values())})
    bell = notices(t)
    asked = {q["run"]: q for q in bell["questions"]}
    t.holds("each run's question stands in questions[], with the title's id and the step in its shows",
            bell["questionsTotal"] == 3 and len(asked) == 3 and all(
                (q := asked.get(d["id"]))
                and (q["automation"], q["title"], q["step"]) == (AUTOMATION, "retry what failed", "try again")
                and {s["name"]: s["value"] for s in q["shows"]}
                == {"title": item, "step": said.get(d["fact"]["eventId"], {}).get("step")} for d, item in zip(docs, three)),
            bell)
    t.holds("both admins have the same questions", notices(t, "admin-two")["questions"] == bell["questions"])
    return three, docs


def yes_by_the_first(t, item, doc):
    """The first admin says yes: the step is tried again, the run waits for its end, and tells."""
    run, path = doc["id"], doc["questions"][0]["path"]
    attempts, since = failed_step(t, item)["attempts"], len(t.calls(RETRY))
    status, got = answer(t, run, path, True)
    t.holds("yes by the first admin is taken", status == 200, (status, got))
    again = answer(t, run, path, True)
    t.holds("the same answer of the same admin once more is taken as the first time", again[0] == 200, again)
    status, got = answer(t, run, path, False, "admin-two")
    t.holds("the second admin is told who was first, and what was said",
            status == 409 and isinstance(got, dict)
            and (got.get("error"), (got.get("values") or {}).get("by"), (got.get("values") or {}).get("answer"))
            == ("answered", "admin", "yes"), (status, got))
    doc = t.ended(run, 240)
    t.holds("on yes the run is done, over asked, again, ran and told",
            doc["state"] == "done" and t.went(doc) == ["asked", "again", "ran", "told"],
            {"state": doc["state"], "reason": doc.get("reason"), "went": t.went(doc)})
    by = (text_of(step(doc, "asked")) or {}).get("by")
    t.holds("the question's step says yes, by the first admin", (step(doc, "asked").get("exit"), by) == ("yes", "admin"),
            step(doc, "asked"))
    tries = t.calls(RETRY)[since:]
    t.holds("retry was called once, with the run's key",
            [(e["status"], t.key_of(e)) for e in tries] == [(200, f"{run}/again:1/1")],
            [(e["status"], t.key_of(e), e["answer"][:300]) for e in tries])
    ran = text_of(step(doc, "ran")) or {}
    t.holds("the wait was met by the end of that title's step, which names the run",
            (ran.get("itemId"), ran.get("outcome"), ran.get("runId")) == (item, "failed", run), ran)
    after = failed_step(t, item)["attempts"]
    t.holds("the catalog ran the step again, once", after == attempts + 1, (attempts, after))
    t.holds("the admins were told what came of it", told(t, run) == ["tried again"], told(t, run))


def no_by_the_second(t, item, doc):
    """The second admin says no: the run tells so and ends, and nothing is tried."""
    since = len(t.calls(RETRY))
    status, got = answer(t, doc["id"], doc["questions"][0]["path"], False, "admin-two")
    t.holds("no by the second admin is taken", status == 200, (status, got))
    doc = t.ended(doc["id"], 180)
    by = (text_of(step(doc, "asked")) or {}).get("by")
    t.holds("on no the run tells and is done, over asked and left, and the step says who said no",
            (doc["state"], t.went(doc), step(doc, "asked").get("exit"), by) == ("done", ["asked", "left"], "no", "admin-two"),
            {"state": doc["state"], "went": t.went(doc), "asked": step(doc, "asked")})
    t.holds("on no retry is not called", len(t.calls(RETRY)) == since, len(t.calls(RETRY)) - since)
    t.holds("the admins were told that it is left as it is", told(t, doc["id"]) == ["left as it is"], told(t, doc["id"]))


def twice_at_once(t, item, doc):
    """Both admins answer at the same moment, one yes and one no: one wins, the other hears who was first."""
    run, path, since = doc["id"], doc["questions"][0]["path"], len(t.calls(RETRY))
    said, barrier = {}, threading.Barrier(2)
    for who in ("admin", "admin-two"):
        t.s.token(who)  # minted now, so that both send at once

    def press(who, yes):
        barrier.wait()
        said[who] = answer(t, run, path, yes, who)

    both = [threading.Thread(target=press, args=one) for one in (("admin", True), ("admin-two", False))]
    for one in both:
        one.start()
    for one in both:
        one.join(150)
    won = [who for who, (status, _) in said.items() if status == 200]
    lost = [who for who, (status, _) in said.items() if status != 200]
    if not t.holds("two answers at the same moment: one is taken, the other refused", (len(won), len(lost)) == (1, 1), said):
        t.ended(run, 180)
        return
    winner, value = won[0], "yes" if won[0] == "admin" else "no"
    status, got = said[lost[0]]
    values = got.get("values") or {} if isinstance(got, dict) else {}
    t.holds("the other hears who was first, and what was said",
            (status, got.get("error"), values.get("by"), values.get("answer")) == (409, "answered", winner, value),
            (winner, status, got))
    doc = t.ended(run, 240)
    by = (text_of(step(doc, "asked")) or {}).get("by")
    t.holds(f"the answer that was first counts: {value} by {winner}, and the run goes that way",
            (doc["state"], step(doc, "asked").get("exit"), by) == ("done", value, winner)
            and len(t.calls(RETRY)) - since == (1 if value == "yes" else 0),
            {"state": doc["state"], "asked": step(doc, "asked"), "retried": len(t.calls(RETRY)) - since})


def nobody_answers(t):
    """A question that nobody answers until its limit: late has an exit of its own."""
    settings(t, answer_within=f"{ANSWER_WITHIN}s")
    item, since = new_title(t), len(t.calls(RETRY))
    doc = asks(t, item)
    settings(t, answer_within="30m")
    q = doc["questions"][0]
    open_for = (datetime.datetime.fromisoformat(q["until"].replace("Z", "+00:00"))
                - datetime.datetime.fromisoformat(q["since"].replace("Z", "+00:00"))).total_seconds()
    t.holds("the question is open until the step's limit", abs(open_for - ANSWER_WITHIN) < 2, q)
    done = t.ended(doc["id"], 150)
    t.holds("nobody answered: the run takes late, tells so and is done",
            (done["state"], t.went(done), step(done, "asked").get("exit")) == ("done", ["asked", "unanswered"], "late"),
            {"state": done["state"], "reason": done.get("reason"), "went": t.went(done), "asked": step(done, "asked")})
    t.holds("the question is gone from the bell", not [x for x in notices(t)["questions"] if x["run"] == doc["id"]],
            notices(t)["questions"])
    status, got = answer(t, doc["id"], q["path"], True)
    t.holds("an answer after the limit is refused, and nothing is called",
            (status, got.get("error") if isinstance(got, dict) else got) == (409, "run-ended") and len(t.calls(RETRY)) == since,
            (status, got, len(t.calls(RETRY)) - since))
    return item


def no_circle(t, other):
    """The retried step ends after its run is over: its fact names the run, and starts none of this automation. While the
    run waits, the end of another title's step is not its own. other is a quiet title."""
    settings(t, done_within=f"{DONE_WITHIN}s")
    item = new_title(t)
    doc = asks(t, item)
    settings(t, done_within="10m")
    run, since = doc["id"], len(t.calls(RETRY))
    first = read_by_portal(t, item)[0]
    other_step, others = failed_step(t, other)["step"], len(about(t, other))
    t.s.compose("stop", "analyzer")  # the step that is tried again waits for it
    try:
        status, got = answer(t, run, doc["questions"][0]["path"], True)
        t.holds("yes, with the analyzer stopped", status == 200, (status, got))
        waiting = t.s.wait("the run waits for the step's end",
                           lambda: (d := page(t, run)) and step(d, "ran") and d, 60, 1)
        t.holds("the step is tried again, and the run waits for its end",
                len(t.calls(RETRY)) - since == 1 and waiting["state"] == "waiting" and not step(waiting, "ran").get("exit"),
                {"state": waiting["state"], "ran": step(waiting, "ran"), "retried": len(t.calls(RETRY)) - since})
        fails_again(t, other, other_step)
        second = asks(t, other, had=others)
        time.sleep(LOOKS)
        still = page(t, run)
        t.holds("the end of another title's step starts its own run, and does not meet this run's wait",
                still["state"] == "waiting" and not step(still, "ran").get("exit"),
                {"state": still["state"], "ran": step(still, "ran")})
        close(t, second)
        done = t.ended(run, 150)
        t.holds("no end within the wait's limit: the run takes late, tells so and is done",
                (done["state"], t.went(done), step(done, "ran").get("exit"))
                == ("done", ["asked", "again", "ran", "silent"], "late"),
                {"state": done["state"], "went": t.went(done), "ran": step(done, "ran")})
    finally:
        t.s.up("analyzer")
        t.s.ready("analyzer")
    number, event, named = read_by_portal(t, item, after=first)
    t.holds("the end of the step that was tried again names the run", named == run, (named, run, on_the_bus(t).get(event)))
    dealt(t, number)
    time.sleep(LOOKS)
    t.holds("and starts none of this automation, though no run about the title goes on", len(about(t, item)) == 1,
            about(t, item))


def paused(t):
    t.portal("POST", f"/automations/{AUTOMATION}/pause")
    item = new_title(t)
    number = read_by_portal(t, item)[0]
    time.sleep(LOOKS)
    t.holds("paused: a fact starts nothing", not about(t, item), about(t, item))
    t.portal("POST", f"/automations/{AUTOMATION}/resume")
    dealt(t, number)
    t.holds("resumed: the fact that came while it was paused starts nothing still", not about(t, item), about(t, item))
    close(t, asks(t, new_title(t)))
    t.holds("resumed: what comes after starts a run, and that fact none", not about(t, item), about(t, item))


def withdrawn(t, code):
    t.portal("POST", f"/automations/{AUTOMATION}/withdraw")
    item = new_title(t)
    failed_step(t, item)
    time.sleep(LOOKS)
    t.holds("withdrawn: a fact starts nothing", not about(t, item), about(t, item))
    t.save_and_publish(AUTOMATION, code.replace(TITLE, RETITLED), "approved again")
    dealt(t, read_by_portal(t, item)[0])
    t.holds("approved again: the fact from the time without an approval starts nothing", not about(t, item),
            about(t, item))
    close(t, asks(t, new_title(t)))


def switched_off(t):
    def switch(off):
        t.s.switched_off = off
        t.s.again("portal-api")
        t.s.ready("portal-api")

    switch(True)
    item = new_title(t)
    failed_step(t, item)
    time.sleep(LOOKS)
    switch(False)
    t.palette("catalog retry")
    dealt(t, read_by_portal(t, item)[0])
    t.holds("switched off and on again: the fact from the time it was off starts nothing", not about(t, item),
            about(t, item))
    close(t, asks(t, new_title(t)))


class FactGate(Gate):
    """The gate of the writes of killed.py, which holds the write of the fact of a failed step too: at the number 0,
    which no entry of a run's log has."""

    def __init__(self, stack):
        super().__init__(stack)
        for statement in (
                "CREATE FUNCTION test_fact_wait() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN "
                "IF NEW.body::json ->> 'outcome' = 'failed' THEN "
                "IF EXISTS (SELECT 1 FROM test_gate g WHERE g.at = 0 AND g.kept = TG_ARGV[0]::boolean) THEN "
                f"IF nextval('test_gate_once') = 1 THEN PERFORM pg_advisory_xact_lock({LOCK}); END IF; "
                "END IF; END IF; RETURN NULL; END $$",
                "CREATE TRIGGER test_fact_lost AFTER INSERT ON automation_facts FOR EACH ROW "
                "EXECUTE FUNCTION test_fact_wait('false')",
                "CREATE CONSTRAINT TRIGGER test_fact_kept AFTER INSERT ON automation_facts DEFERRABLE INITIALLY DEFERRED "
                "FOR EACH ROW EXECUTE FUNCTION test_fact_wait('true')"):
            self.s.sql(statement, "portal")


def ended_at(t, gate, at, kept, what):
    """A title fails, and the portal-api that is at the write (at: 0 a fact's, 1 a run's beginning) is ended there."""
    gate.arm(at, kept)
    item = new_title(t)
    who, transaction, backend = t.s.wait(f"{what}: a portal-api is at the write", gate.held, 180, 0.5)
    t.s.compose("kill", "-s", "SIGKILL", who)
    gate.open(backend)
    came = t.s.sql(f"SELECT txid_status({transaction})", "portal")
    t.holds(f"{what}: {who} was ended there, and the write was {'kept' if kept else 'lost'}",
            came == [["committed" if kept else "aborted"]], came)
    return item, who


def back(t, who):
    t.s.up(who)
    t.s.ready(who)


def one_run_each(t, items, what, api="portal-api"):
    """One run about each title, by the one fact the bus has of it, which portal-api keeps once."""
    said = on_the_bus(t)
    for item in items:
        events = [e for e, f in said.items() if f.get("itemId") == item]
        found = about(t, item, api)
        t.holds(f"{what}: {t.titles[item]} has one fact and one run by it, and the fact is kept once",
                len(events) == 1 and [r["fact"]["eventId"] for r in found] == events and rows_of(t, events[0]) == 1,
                {"on the bus": events, "runs": found, "rows": [rows_of(t, e) for e in events]})


def ended_by_force(t):
    """portal-api ended by force while facts arrive: with a second one beside it, and with none."""
    t.s.up("portal-api-2")
    t.s.ready("portal-api-2")
    gate = FactGate(t.s)
    began = []
    try:
        for at, what in ((0, "ended as it writes a fact, a second one beside it"),
                         (1, "ended as it begins a run, a second one beside it")):
            item, who = ended_at(t, gate, at, False, what)
            other = next(p for p in PORTALS if p != who)
            try:
                asks(t, item, api=other)
                time.sleep(LOOKS)
                one_run_each(t, [item], what, other)
            finally:
                back(t, who)
            began.append(item)

        what = "ended with a fact written and not told to the bus, none beside it"
        t.s.compose("stop", "portal-api-2")
        item, who = ended_at(t, gate, 0, True, what)
        meanwhile = [new_title(t), new_title(t)]  # while no portal-api is there
        for one in meanwhile:
            failed_step(t, one)
        try:
            back(t, "portal-api")
            for one in (item, *meanwhile):
                asks(t, one)
            time.sleep(LOOKS)
            one_run_each(t, [item, *meanwhile], what)
        finally:
            began += [item, *meanwhile]
    finally:
        gate.close()
    close(t, *(doc for item in began for found in about(t, item)[:1] if (doc := page(t, found["id"])).get("questions")))
    return began


def bus_stopped(t, quiet):
    """The broker stopped for a minute while steps end, and started again: the same. quiet are titles whose steps no run
    has tried again, and none of which a run is about that goes on."""
    steps = {item: failed_step(t, item)["step"] for item in quiet}
    had = {item: len(about(t, item)) for item in quiet}
    before = set(on_the_bus(t))
    t.s.compose("stop", "kafka")
    try:
        stopped = time.time()
        for item in quiet:
            fails_again(t, item, steps[item])
        time.sleep(max(0, stopped + 60 - time.time()))
        t.holds("the broker stopped: nothing is started meanwhile",
                {item: len(about(t, item)) for item in quiet} == had, {t.titles[i]: about(t, i) for i in quiet})
    finally:
        t.s.up("kafka")
    docs = [asks(t, item, had=had[item], timeout=240) for item in quiet]
    time.sleep(LOOKS)
    new = {e: f for e, f in on_the_bus(t).items() if e not in before}
    t.holds("the broker is back: each fact that waited starts one run, once",
            all(len(about(t, item)) == had[item] + 1 for item in quiet)
            and sorted(d["fact"]["eventId"] for d in docs) == sorted(new)
            and all(rows_of(t, e) == 1 for e in new),
            {"new on the bus": new, "runs": {t.titles[i]: about(t, i) for i in quiet}})
    close(t, *docs)


def every_run(t):
    """What holds of all the runs there are."""
    said, found = on_the_bus(t), runs(t)
    events = [r.get("fact", {}).get("eventId") for r in found]
    t.holds(f"all {len(found)} runs: each by a failed step the bus has, about its title, and no fact started two",
            len(set(events)) == len(events)
            and all(said.get(e, {}).get("itemId") == (r.get("about") or {}).get("itemId") for e, r in zip(events, found)),
            {"runs": found, "facts": {e: said.get(e) for e in events}})


def run(t):
    code = (HERE / "fact.yaml").read_text()
    say("== the palette and the check")
    offers(t)
    t.part("a flow whose fact nobody offers", nobody_offers, t, code)
    old = before_the_approval(t, code)
    asked = t.part("three titles fail", three_questions, t)
    if asked:
        three, docs = asked
        for what, do, i in (("yes by the first admin", yes_by_the_first, 0), ("no by the second admin", no_by_the_second, 1),
                            ("answered twice at once", twice_at_once, 2)):
            t.part(what, do, t, three[i], docs[i])
    late = t.part("a question nobody answers", nobody_answers, t)
    t.part("no circle", no_circle, t, late or old)
    t.part("paused", paused, t)
    t.part("approval withdrawn", withdrawn, t, code)
    t.part("switched off", switched_off, t)
    began = t.part("portal-api ended by force", ended_by_force, t)
    # The titles whose steps no run has tried again, and whose runs are all answered.
    quiet = [old, *(began or [])[:2]]
    t.part("the broker stopped for a minute", bus_stopped, t, quiet)
    t.part("every run there is", every_run, t)

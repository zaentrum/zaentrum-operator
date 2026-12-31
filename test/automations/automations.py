"""An automation from its making to its end, on the platform's services together (README.md).

    python3 automations.py <scenario> --work <folder> [--set <service>=<version> ...]

What the test does with automations it does by portal-api's own routes; the scenario page does it by the pages, in
a browser (page/). What it says of the catalog it reads from katalog-manager itself, and from what went through the
door between the two.
"""

import datetime
import json
import os
import pathlib
import time

import fact
import held
import killed
import older
import restored
from stand import BUILT_FROM, HERE, MEDIA, SERVICES, WEB, Stand, Stopped, say
from containers import Checks, arguments, images_of, report, versions_named  # ../common, on the path by stand
from containers import run as command

ADMINS = ("admin", "admin-two")
RUN_ENDS = ("done", "failed", "stopped")
SCHEDULE = "cron: 0 3 * * *"  # the schedule of nightly.yaml


class Test(Checks):
    def __init__(self, stack):
        super().__init__(stack)
        self.titles = {}  # id: name
        self.restores = 0  # how often a scenario puts the databases back

    # ---- the catalog

    def broken_film(self, n):
        """A film made with ffmpeg, every byte of it then turned over: a file that is there, of a film's size, and that
        nothing can read."""
        made = self.s.work / "films" / f"film-{n}.mkv"
        code, _, err = self.s.ffmpeg(
            "-y", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=6", "-f", "lavfi", "-i", f"sine=f={300 + 50 * n}:d=6",
            "-c:v", "mpeg4", "-c:a", "aac", f"/films/{made.name}")
        if code:
            raise Stopped(f"no film {made.name}: {err}")
        return bytes(255 - b for b in made.read_bytes())

    def hand_over_broken(self, count=3, first=1):
        for n in range(first, first + count):
            name, year = f"Automation Film {n:02d}", 2000 + n
            (self.s.media / "media" / f"{name} ({year}).mkv").write_bytes(self.broken_film(n))
            status, _, got = self.s.http("POST", "katalog-manager", "/api/ingest", {
                "path": f"{MEDIA}/media/{name} ({year}).mkv", "type": "movie", "title": name, "year": year}, "addon")
            if status not in (200, 201) or not isinstance(got, dict) or not got.get("itemId"):
                raise Stopped(f"POST /api/ingest of {name}: {status} {got}")
            self.titles[got["itemId"]] = name
            say(f"  {name} is {got['itemId']}")

    def steps(self):
        """{(title's id, step): what the catalog says of it}, of every title handed over."""
        out = {}
        for item in self.titles:
            got = self.s.ask("query($id: ID!) { item(id: $id) { processingSteps { step status attempts failures lastError } } }",
                             id=item)["item"]
            out |= {(item, s["step"]): s for s in got["processingSteps"]}
        return out

    def failed_of(self, steps):
        return {key: s for key, s in steps.items() if s["status"] == "failed"}

    def shown(self, steps):
        return [f"{self.titles[i][-2:]} {name} {s['status']} attempts={s['attempts']}" for (i, name), s in sorted(steps.items())]

    def stand_failed(self, timeout=420):
        """Waits until every title has a failed step and none is worked on, twice ten seconds apart; the failed steps."""
        last = [None, {}]

        def look():
            steps = self.steps()
            failed = self.failed_of(steps)
            last[1] = steps
            settled = {i for i, _ in failed} == set(self.titles) and not any(s["status"] == "in_progress" for s in steps.values())
            now = {key: (s["status"], s["attempts"]) for key, s in steps.items()}
            same, last[0] = settled and now == last[0], now if settled else None
            return failed if same else None

        try:
            return self.s.wait("every title stands failed", look, timeout, 10)
        except Stopped as e:
            raise Stopped(f"{e}: {self.shown(last[1])}")

    def failed_again(self, before, timeout=420, settle=15):
        """Waits until every step of before is failed again, one run later."""
        last = [{}]

        def look():
            last[0] = self.steps()
            return all(last[0][k]["status"] == "failed" and last[0][k]["attempts"] > v["attempts"] for k, v in before.items())

        try:
            self.s.wait("the steps tried again have failed again", look, timeout, 5)
        except Stopped as e:
            self.holds("every failed step was run again by the catalog", False, f"{e}: {self.shown(last[0])}")
            return
        time.sleep(settle)  # a second run of a step would have begun by now
        steps = self.steps()
        ran = {f"{self.titles[k[0]]} {k[1]}": steps[k]["attempts"] - v["attempts"] for k, v in before.items()}
        self.holds(f"the catalog ran each of the {len(before)} failed steps again, once", set(ran.values()) == {1}, ran)

    # ---- the flow's schedule

    def at_time(self, code, due, weekly=False):
        """The flow's code with its schedule at the time of due, which is UTC, the platform's zone without a setting."""
        if SCHEDULE not in code:
            raise Stopped(f"the flow has no `{SCHEDULE}` to put another time for")
        day = due.isoweekday() % 7 if weekly else "*"
        return code.replace(SCHEDULE, f"cron: {due.minute} {due.hour} * * {day}")

    def far_off(self, code, hours=12, weekly=False):
        """The flow's code with its schedule so far from now that no run of the test lives to see it: a schedule of a
        fixed time would start a run of its own in a test that is alive at that time."""
        return self.at_time(code, datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=hours), weekly)

    # ---- portal-api

    def portal(self, method, path, body=None, want=200, token="admin", api="portal-api"):
        status, _, got = self.s.http(method, api, "/api/portal" + path, body, token)
        if status != want:
            raise Stopped(f"{method} /api/portal{path}: {status}, not {want}: {got!r:.1500}")
        return got

    def palette(self, *commands, timeout=120):
        """Waits until the palette offers the commands."""
        last = [None]

        def look():
            last[0] = self.portal("GET", "/automation-steps")
            names = {c["name"] for s in last[0]["services"] for c in s["commands"]}
            return set(commands) <= names

        try:
            self.s.wait("the palette offers the catalog's commands", look, timeout, 3)
        except Stopped as e:
            raise Stopped(f"{e}: {json.dumps(last[0])[:2000]}")
        self.holds(f"the palette offers {' and '.join(commands)}", True)

    def save_and_publish(self, name, code, note):
        """The code saved as the draft and published: the automation as it is then."""
        now = self.portal("GET", f"/automations/{name}")
        draft = self.portal("PUT", f"/automations/{name}/draft", {"revision": now["revision"], "code": code})
        self.holds(f"{note}: the code is read, without a fault or a problem", draft["fault"] is None and not draft["problems"],
                   {"fault": draft["fault"], "problems": draft["problems"]})
        asked = self.portal("GET", f"/automations/{name}/changes")
        doc = self.portal("POST", f"/automations/{name}/publish",
                          {"revision": asked["revision"], "note": note, "hash": asked["hash"], "declared": asked["declared"]})
        self.holds(f"{note}: published and approved, the automation is on", doc["state"] == "on",
                   {k: doc.get(k) for k in ("state", "version", "pausedBy", "commandsChanged")})
        return doc

    def ended(self, run, timeout=420, api="portal-api"):
        last = [None]

        def look():
            last[0] = self.portal("GET", f"/automation-runs/{run}", api=api)
            return last[0] if last[0]["state"] in RUN_ENDS else None

        try:
            return self.s.wait(f"run {run} ends", look, timeout, 3)
        except Stopped as e:
            raise Stopped(f"{e}: {json.dumps(last[0])[:3000]}")

    # ---- what went through the door

    def calls(self, operation):
        """The requests of portal-api's to the catalog whose document calls the operation."""
        return [e for e in self.s.exchanges() if e["method"] == "POST" and operation in e["body"]]

    def key_of(self, exchange):
        return next((v for k, v in exchange["headers"].items() if k.lower() == "idempotency-key"), None)

    def key_for(self, run):
        """The key of the first call of retry all in the run's first visit of that step."""
        return f"{run}/again:1/1"

    def went(self, doc):
        """The steps a run went over, the first first: its page lists the last first."""
        return [s["step"] for s in reversed(doc["steps"])]

    def alerts_stopped(self):
        """The alerts that an automation stopped, raised and ended."""
        return [a for a in self.portal("GET", "/alerts")["alerts"] if a["kind"] == "automation-stopped"]

    # ---- one run of nightly retry

    def a_night(self, run, failed, what, calls_before):
        """What holds of a run of the flow that found the failed steps."""
        doc = self.ended(run)
        say(f"  {what}: {json.dumps({k: doc.get(k) for k in ('state', 'reason', 'startKind', 'began', 'ended')})}")
        exits = {s["step"]: s.get("exit") for s in doc["steps"]}
        self.holds(f"{what}: the run is done, over failed-steps, some, again and told",
                   doc["state"] == "done" and self.went(doc) == ["failed-steps", "some", "again", "told"],
                   {"state": doc["state"], "reason": doc.get("reason"), "went": self.went(doc)})
        say(f"  exits: {exits}")
        finds = self.calls("processingOverview")[calls_before[0]:]
        tries = self.calls("retryFailed")[calls_before[1]:]
        self.holds(f"{what}: the catalog was asked what failed once, without a key",
                   len(finds) == 1 and finds[0]["status"] == 200 and self.key_of(finds[0]) is None,
                   [(e["status"], self.key_of(e), e["answer"][:300]) for e in finds])
        if not self.holds(f"{what}: retry all was called once", len(tries) == 1,
                          [(e["status"], self.key_of(e), e["answer"][:300]) for e in tries]):
            return
        answer = json.loads(tries[0]["answer"])
        got = (answer.get("data") or {}).get("retryFailed") or {}
        self.holds(f"{what}: it was called with the run's key", self.key_of(tries[0]) == self.key_for(run),
                   self.key_of(tries[0]))
        self.holds(f"{what}: the catalog tried the {len(failed)} failed steps again, of {len(self.titles)} titles",
                   tries[0]["status"] == 200 and got.get("retried") == len(failed) and got.get("items") == len(self.titles)
                   and not got.get("notSent"), tries[0]["answer"][:600])

    def told(self, runs):
        """The notice of each run is there once, for each admin, and each sees it for themselves."""
        lists = {a: self.portal("GET", "/automation-notices", token=a) for a in ADMINS}
        ids = {a: [(n["id"], n["run"]) for n in lists[a]["notices"]] for a in ADMINS}
        first = lists[ADMINS[0]]
        say(f"  notices: {json.dumps(first)[:1500]}")
        self.holds(f"{len(runs)} run(s) told: one notice each, the same list for both admins",
                   ids[ADMINS[0]] == ids[ADMINS[1]] and sorted(r for _, r in ids[ADMINS[0]]) == sorted(runs)
                   and all(n["title"] == "nightly retry" and n["count"] == 1 for n in first["notices"]),
                   {a: lists[a] for a in ADMINS})

    # ---- what holds at the end

    def ends(self):
        for name in (*SERVICES, "portal-api-2", "door", "standin", "kafka", "postgres", *((WEB, "front") if self.s.page else ())):
            self.s.keep_logs(name)
        self.s.bus()
        self.s.rows()
        self.s.rows("portal", "portal.sql")
        log = "".join((self.s.out / f"log-{name}.txt").read_text() for name in self.s.PORTALS)
        faults = [line for line in log.splitlines() if "panic" in line or "stopped on a fault" in line or "for a fault" in line]
        self.holds("portal-api's log names no fault of its own", not faults, "\n".join(faults[:10]))
        # what migration 029 writes down stays true over every restart, so that only a restore is told as one
        restores = [line for line in log.splitlines() if "the database was restored" in line]
        self.holds(f"portal-api took the database for restored {self.restores} time(s)", len(restores) == self.restores,
                   "\n".join(restores[:10]))


# ---- the scenarios


def services(t):
    """The services up, with no title yet."""
    t.s.start()
    t.s.up("katalog-manager")
    t.s.ready("katalog-manager")
    t.s.up("analyzer", "door")
    t.s.ready("analyzer")
    t.s.ready("door")  # portal-api asks for the catalog's descriptor as it starts
    t.s.up("portal-api")
    t.s.ready("portal-api")


def set_up(t, titles):
    """The services up and the broken titles standing failed."""
    services(t)
    t.hand_over_broken(titles)
    failed = t.stand_failed()
    say(f"  failed: {t.shown(failed)}")
    t.holds("every title whose file is broken stands failed", {i for i, _ in failed} == set(t.titles), t.shown(failed))
    return failed


def begin(t, titles=3):
    """The services up, the broken titles standing failed, and the flow's commands on the palette."""
    failed = set_up(t, titles)
    t.palette(*older.OWN)
    return failed


def made(t):
    """vectors/nightly.yaml as an automation of its own: made, saved as code and published, its schedule far off.
    Its name and its code as the vector has it."""
    code = (HERE / "nightly.yaml").read_text()
    name = t.portal("POST", "/automations", {"title": "nightly retry", "key": "nightly-retry"}, want=201)["name"]
    say(f"  {name}")
    t.save_and_publish(name, t.far_off(code), "by hand")
    return name, code


def nightly(t):
    """vectors/nightly.yaml made, saved as code and published, started by hand, then by its schedule."""
    failed = begin(t)
    # older-catalog holds the last release's catalog to lack this command: the catalog under test has to have it
    t.part(f"the catalog under test offers {older.LACKS}", t.palette, older.LACKS)
    name, code = made(t)

    run = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.a_night(run, failed, "by hand", (0, 0))
    t.failed_again(failed)
    t.told([run])
    t.part("each admin sees the notice for themselves", seen_alone, t)

    t.part("the same by its schedule", by_schedule, t, name, code, run)
    t.part("notices read at once, the platform's settings, and no alert", after_the_nights, t)


def after_the_nights(t):
    t.portal("POST", "/automation-notices/read-all", token="admin-two")
    seen = t.portal("GET", "/automation-notices", token="admin-two")
    t.holds("all read at once: that admin has none unseen", seen["unseen"] == 0 and all(n["seen"] for n in seen["notices"]),
            seen)
    status, _, got = t.s.http("PATCH", "portal-api", "/api/portal/automations/settings", {})
    t.holds("the platform's settings are the operator's to keep: without one they are refused, and the answer says so",
            (status, isinstance(got, dict) and got.get("error")) == (409, "not-run-by-operator"), (status, got))
    t.holds("runs that end done raise no alert that the automation stopped", not t.alerts_stopped(), t.alerts_stopped())


def seen_alone(t):
    notice = t.portal("GET", "/automation-notices", token="admin")["notices"][0]["id"]
    t.portal("POST", f"/automation-notices/{notice}/read", token="admin")
    of = {a: t.portal("GET", "/automation-notices", token=a) for a in ADMINS}
    t.holds("read by one admin, it is seen by that one and not by the other",
            [(of[a]["unseen"], of[a]["notices"][0]["seen"]) for a in ADMINS] == [(0, True), (1, False)], of)


def by_schedule(t, name, code, first):
    failed = t.stand_failed()
    before = (len(t.calls("processingOverview")), len(t.calls("retryFailed")))
    # two minutes ahead, in the platform's zone, which is UTC without a setting
    now = datetime.datetime.now(datetime.timezone.utc)
    due = (now + datetime.timedelta(minutes=2 if now.second < 30 else 3)).replace(second=0, microsecond=0)
    t.save_and_publish(name, t.at_time(code, due), "by the schedule")
    say(f"  the schedule is at {due:%H:%M:%S} UTC")

    def scheduled():
        return [r for r in t.portal("GET", f"/automations/{name}/runs")["runs"] if r["startKind"] == "schedule"]

    t.holds("nothing starts before its time", not scheduled() or datetime.datetime.now(datetime.timezone.utc) >= due, scheduled())
    runs = t.s.wait("the schedule starts a run", scheduled, (due - now).total_seconds() + 90, 3)
    began = datetime.datetime.fromisoformat(runs[0]["began"].replace("Z", "+00:00"))
    t.holds("the schedule starts its run within its minute", 0 <= (began - due).total_seconds() < 60,
            {"due": due.isoformat(), "began": runs[0]["began"]})
    t.a_night(runs[0]["id"], failed, "by the schedule", before)
    t.failed_again(failed)
    time.sleep(max(0, (due - datetime.datetime.now(datetime.timezone.utc)).total_seconds() + 75))
    t.holds("its time starts one run, and no other", len(scheduled()) == 1, scheduled())
    t.told([first, runs[0]["id"]])


def killed_before(t):
    """portal-api ended at every write of a run before it is kept, and with a request the catalog never gets."""
    failed = begin(t, titles=1)
    killed.run(t, made(t)[0], failed, kept=False)


def killed_after(t):
    """portal-api ended at every write of a run as it is kept, and with a request the catalog has."""
    failed = begin(t, titles=1)
    killed.run(t, made(t)[0], failed, kept=True)


def databases_put_back(t):
    """The platform's own backup, two runs, its own restore."""
    failed = begin(t, titles=1)
    name, code = made(t)
    restored.run(t, name, code, failed)


def held_up(t):
    """A run paused, withdrawn, switched off and on in its middle, a command changed, a pass sent again."""
    failed = begin(t, titles=1)
    name, code = made(t)
    held.run(t, name, code, failed)


def by_a_fact(t):
    """A flow that a fact starts, that asks the admins and waits for a fact. It hands its titles over itself, as it has
    to say which came before the flow was approved."""
    services(t)
    fact.run(t)


def older_catalog(t):
    """The last release's katalog-manager with the portal under test."""
    failed = begin(t, titles=1)
    older.catalog(t, made(t)[0], failed)
    t.part("a flow by a fact that the last release neither declares nor sends", older.facts, t)


def older_portal(t):
    """The last release's portal-api with the catalog under test."""
    failed = set_up(t, titles=1)
    older.portal(t, (HERE / "nightly.yaml").read_text(), failed)


def page(t):
    """What an admin does on the first evening, by the pages alone: a browser, the portal's web, the services."""
    failed = begin(t)
    t.s.up(WEB)
    t.s.up("front")  # nginx takes its upstreams' names as it starts: they have to be there
    t.s.ready("front")
    if t.part("an automation made, run and watched by its pages", in_a_browser, t, len(failed)):
        t.part("what the services say of it", after_the_browser, t, failed)


def in_a_browser(t, failed):
    """The test of page/, which holds what a person sees. Its pictures are kept, and where it fails its trace and a
    screenshot. Whether it passed."""
    out = t.s.out / "page"
    out.mkdir(exist_ok=True)
    env = os.environ | {"BASE_URL": t.s.ADDRESS, "OUT": str(out), "FAILED": str(failed)}
    for install in (("npm", "ci", "--no-audit", "--no-fund"),
                    ("npx", "playwright", "install", "--with-deps", "--only-shell", "chromium")):
        command(*install, cwd=HERE / "page", env=env, timeout=900)
    done = command("npx", "playwright", "test", cwd=HERE / "page", env=env, timeout=1200, check=False)
    said = done.stdout + done.stderr
    print(said, flush=True)
    (out / "playwright.txt").write_text(said)
    return t.holds("the browser's test passes", done.returncode == 0, said[max(said.find("  1) "), 0):])


def after_the_browser(t, failed):
    runs = t.portal("GET", "/automations/own.nightly-retry/runs")["runs"]
    if not t.holds("one run, started by hand, and none by the schedule", [r["startKind"] for r in runs] == ["hand"], runs):
        return
    t.a_night(runs[0]["id"], failed, "by run now", (0, 0))
    t.failed_again(failed)
    t.told([runs[0]["id"]])
    signed = t.s.compose("logs", "--no-color", "--no-log-prefix", "standin", check=False).stdout
    t.notes.append(f"The browser was given tokens {signed.count('tokens for authorization_code')} time(s) for a code with "
                   f"PKCE and {signed.count('tokens for refresh_token')} time(s) for a refresh token.")
    offered = t.s.out / "page" / "offered.json"
    if offered.exists():
        t.notes.append(f"Values from before that the forms offered: `{offered.read_text()}`")


SCENARIOS = {
    # name: (what it does, which services are of the last release)
    "nightly": (nightly, ()),
    "fact": (by_a_fact, ()),
    "killed-before": (killed_before, ()),
    "killed-after": (killed_after, ()),
    "held": (held_up, ()),
    "restored": (databases_put_back, ()),
    "older-catalog": (older_catalog, ("katalog-manager",)),
    "older-portal": (older_portal, ("portal-api",)),
    "page": (page, ()),
}


def main():
    args = arguments(SCENARIOS)
    scenario, released = SCENARIOS[args.scenario]
    versions = versions_named(json.loads((HERE / "versions.json").read_text()), args.set, released)
    if args.scenario != "page":
        del versions[WEB]  # the one scenario with a browser has the portal's web

    began, work = time.time(), args.work.resolve()
    (work / "out").mkdir(parents=True, exist_ok=True)
    images, shown = images_of(versions, work, Stand.PROJECT, began, BUILT_FROM)

    stack = Stand(work, images)
    test = Test(stack)
    try:
        test.part(args.scenario, scenario, test)
        test.part("what holds of everything", test.ends)
    finally:
        (stack.out / "containers.txt").write_text(stack.compose("ps", "-a", check=False).stdout)
        stack.down()
    report(args.scenario, test, began, shown, stack.out)


if __name__ == "__main__":
    main()

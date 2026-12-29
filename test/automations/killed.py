"""portal-api ended by force (SIGKILL) at the moments of a run, two of them beside each other on one database
(README.md).

A moment is a write of the run's log, or a call to the catalog that is under way. A write is held in the database: a
trigger of the test's waits there for a lock the test holds, before the write is kept or as it is committed. A call is
held at the door (door.py). The portal-api that is at it is ended, the other carries the run to its end, and then the
ended one is started again.
"""

import json
import subprocess
import threading

from stand import Stopped, say

LOCK = 4711  # the lock of the test's that a held write waits for
RETRY, FIND = "retryFailed", "processingOverview"  # what the two calls of the flow are told by in their documents
PORTALS = ("portal-api", "portal-api-2")
# The writes of a run of nightly retry that nothing ends, each one transaction of the run's log: the number of its
# first entry and what it writes. A write more or less than these is for somebody to look at.
WRITES = [(1, "start"), (2, "place"), (3, "step"), (4, "call"), (5, "answer + exit"), (7, "step + exit"), (9, "step"),
          (10, "call"), (11, "answer + exit"), (13, "step + exit"), (15, "end")]

# The gate of the writes. The row is held once, at the entry the test names: by the trigger that runs as the row is
# added, so that ending the writer leaves nothing of the write, or by the one that runs as the write is committed, so
# that the write is kept and the writer never learns of it.
GATE = (
    "CREATE TABLE test_gate (at int NOT NULL, kept boolean NOT NULL)",
    "CREATE SEQUENCE test_gate_once",
    f"""CREATE FUNCTION test_gate_wait() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
      IF EXISTS (SELECT 1 FROM test_gate g WHERE g.at = NEW.number AND g.kept = TG_ARGV[0]::boolean)
         AND nextval('test_gate_once') = 1 THEN
        PERFORM pg_advisory_xact_lock({LOCK});
      END IF;
      RETURN NULL;
    END $$""",
    "CREATE TRIGGER test_gate_lost AFTER INSERT ON automation_run_log FOR EACH ROW EXECUTE FUNCTION test_gate_wait('false')",
    "CREATE CONSTRAINT TRIGGER test_gate_kept AFTER INSERT ON automation_run_log DEFERRABLE INITIALLY DEFERRED "
    "FOR EACH ROW EXECUTE FUNCTION test_gate_wait('true')",
)


class Gate:
    """The gate in the portal's database, and the session that holds its lock."""

    def __init__(self, stack):
        self.s = stack
        for statement in GATE:
            self.s.sql(statement, "portal")
        if self.s.sql("SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'test\\_gate\\_%'", "portal") != [["2"]]:
            raise Stopped("the gate of the writes was not put into the portal's database")
        self.session = subprocess.Popen(
            ["docker", "compose", "-f", str(stack.work / "compose.json"), "exec", "-T", "postgres",
             "psql", "-h", "127.0.0.1", "-U", "zaentrum", "-d", "portal", "-At"],
            stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, text=True)

    def _tell(self, statement):
        self.session.stdin.write(statement + ";\n")
        self.session.stdin.flush()

    def _locks(self, granted):
        return self.s.sql(
            "SELECT a.application_name, a.backend_xid, a.pid FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid "
            f"WHERE l.locktype = 'advisory' AND l.classid = 0 AND l.objid = {LOCK} AND {'' if granted else 'NOT '}l.granted",
            "portal")

    def arm(self, number, kept):
        """Holds the write of the next run that adds the entry of this number."""
        self.s.sql(f"DELETE FROM test_gate; ALTER SEQUENCE test_gate_once RESTART; INSERT INTO test_gate VALUES "
                   f"({number}, {str(kept).lower()})", "portal")
        self._tell(f"SELECT pg_advisory_lock({LOCK})")
        self.s.wait("the test holds its lock", lambda: self._locks(True), 30, 0.5)

    def held(self):
        """(who is at the write, the write's transaction, its backend), or None."""
        rows = self._locks(False)
        return rows[0] if rows else None

    def open(self, backend):
        """Gives the lock back and waits until the held backend is done with: its client is gone."""
        self._tell(f"SELECT pg_advisory_unlock({LOCK})")
        self.s.wait("the ended writer's session is over",
                    lambda: not self.s.sql(f"SELECT 1 FROM pg_stat_activity WHERE pid = {backend}", "portal"), 60, 0.5)
        self.s.sql("DELETE FROM test_gate", "portal")

    def close(self):
        self.session.stdin.close()
        self.session.wait(30)


class Start:
    """A start by hand under way, in a thread of its own: the portal-api that is asked may be ended before it answers."""

    def __init__(self, t, name, via):
        self.answer = None
        t.s.token("admin")

        def ask():
            self.answer = t.s.http("POST", via, f"/api/portal/automations/{name}/start")

        self.thread = threading.Thread(target=ask, daemon=True)
        self.thread.start()


class Killed:
    def __init__(self, t, name, failed):
        self.t, self.name, self.failed = t, name, failed
        self.moments = 0
        self.sent = []  # (moment, how often the retry went to the catalog)

    def newest(self):
        """The number of the newest run."""
        return int(self.t.s.sql("SELECT coalesce(max(number), 0) FROM automation_runs", "portal")[0][0])

    def run_after(self, number):
        return [r[0] for r in self.t.s.sql(f"SELECT id FROM automation_runs WHERE number > {number} ORDER BY number", "portal")]

    def end(self, who):
        self.t.s.compose("kill", "-s", "SIGKILL", who)
        self.moments += 1

    def back(self, who):
        self.t.s.up(who)
        self.t.s.ready(who)

    def one_run(self, what, before, calls, via):
        """The run made since before, carried to its end by the portal-api that is there; each call of it done once."""
        t = self.t
        runs = self.run_after(before)
        if not t.holds(f"{what}: one run was made", len(runs) == 1, runs):
            return
        run = runs[0]
        doc = t.ended(run, 300, api=via)
        t.holds(f"{what}: the run is done, over failed-steps, some, again and told",
                doc["state"] == "done" and t.went(doc) == ["failed-steps", "some", "again", "told"],
                {"state": doc["state"], "reason": doc.get("reason"), "went": t.went(doc)})
        tries = t.calls(RETRY)[calls:]
        self.sent.append((what, len(tries)))
        answers = {json.dumps(json.loads(e["answer"]).get("data"), sort_keys=True) for e in tries if e["status"] == 200}
        t.holds(f"{what}: retry all went to the catalog under the run's one key, and every time had the one answer",
                len(tries) >= 1 and {t.key_of(e) for e in tries} == {t.key_for(run)}
                and all(e["status"] == 200 for e in tries) and len(answers) == 1,
                [(e["from"], e["status"], t.key_of(e), e["answer"][:300]) for e in tries])
        t.failed_again(self.failed, settle=5)
        notices = t.portal("GET", "/automation-notices", api=via)["notices"]
        t.holds(f"{what}: the admins were told once", [n["run"] for n in notices].count(run) == 1,
                [n["run"] for n in notices][:10])

    def ready_again(self):
        """The failed steps as the next run finds them."""
        self.failed = self.t.failed_of(self.t.steps())
        if not self.failed or any(s["status"] == "in_progress" for s in self.failed.values()):
            self.failed = self.t.stand_failed()

    def at_a_write(self, gate, number, kinds, kept):
        t = self.t
        what = f"write of entry {number} ({kinds}) {'kept' if kept else 'lost'}"
        via = PORTALS[number % 2]
        self.ready_again()
        before, calls = self.newest(), len(t.calls(RETRY))
        finds = len(t.calls(FIND))
        gate.arm(number, kept)
        start = Start(t, self.name, via)
        who, transaction, backend = t.s.wait(f"{what}: a portal-api is at the write", gate.held, 180, 0.5)
        self.end(who)
        gate.open(backend)
        start.thread.join(130)
        came = t.s.sql(f"SELECT txid_status({transaction})", "portal")
        t.holds(f"{what}: {who} was ended there, and the write was {'kept' if kept else 'lost'}",
                came == [["committed" if kept else "aborted"]], came)
        other = next(p for p in PORTALS if p != who)
        try:
            if number == 1 and not kept:
                runs = self.run_after(before)
                t.holds(f"{what}: no run was made, and nothing was called",
                        not runs and len(t.calls(RETRY)) == calls and len(t.calls(FIND)) == finds,
                        {"runs": runs, "answer": str(start.answer)[:300]})
            else:
                self.one_run(what, before, calls, other)
        finally:
            self.back(who)

    def at_a_call(self, operation, phase, drop, both=False):
        """The sender ended while its call is under way; with both, the one beside it too, as when the whole platform
        goes down."""
        t = self.t
        step = {RETRY: "retry all", FIND: "failed"}[operation]
        what = f"{step}: " + {("before", True): "the request never reached the catalog",
                              ("before", False): "the request reached the catalog after its sender was ended",
                              ("after", True): "the catalog's answer never reached portal-api"}[phase, drop] \
            + (", both portal-apis ended" if both else "")
        self.ready_again()
        before, calls = self.newest(), len(t.calls(RETRY))
        t.s.http("POST", "door", "/arm", {"phase": phase, "contains": operation}, token=None)
        start = Start(t, self.name, "portal-api")
        held = t.s.wait(f"{what}: a call is at the door",
                        lambda: t.s.http("GET", "door", "/held", token=None)[2]["held"], 180, 0.5)
        who = held["caller"]
        other = next(p for p in PORTALS if p != who)
        ended = [who, other] if both else [who]
        t.s.compose("kill", "-s", "SIGKILL", *ended)
        self.moments += 1
        t.s.http("POST", "door", "/release", {"drop": drop}, token=None)
        start.thread.join(130)
        try:
            if both:
                for one in ended:
                    self.back(one)
            self.one_run(what, before, calls, other)
        finally:
            if not both:
                self.back(who)


def run(t, name, failed, kept):
    """Every write of a run, lost or kept, and the calls as far as they get before or after the catalog has them."""
    t.s.up("portal-api-2")
    t.s.ready("portal-api-2")

    # one run that nothing ends: what it writes is what there is to be ended at
    before = len(t.calls(FIND)), len(t.calls(RETRY))
    first = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.a_night(first, failed, "undisturbed", before)
    t.failed_again(failed, settle=5)
    writes = [(int(number), kinds) for number, kinds in t.s.sql(
        f"SELECT min(number), string_agg(kind, ' + ' ORDER BY number) FROM automation_run_log WHERE run = '{first}' "
        "GROUP BY xmin::text ORDER BY 1", "portal")]
    say(f"  the writes of a run: {writes}")
    t.holds("the writes of a run's log are the ones this test names: none new, none gone", writes == WRITES,
            {"new": [w for w in writes if w not in WRITES], "gone": [w for w in WRITES if w not in writes], "are": writes})

    killed = Killed(t, name, failed)
    gate = Gate(t.s)
    try:
        for number, kinds in writes:
            t.part(f"ended as entry {number} ({kinds}) is written", killed.at_a_write, gate, number, kinds, kept)
    finally:
        gate.close()
    # kept: the calls the catalog gets; lost: those it never gets
    calls = [(FIND, "after", True, False), (FIND, "before", False, False), (RETRY, "after", True, False),
             (RETRY, "before", False, False), (RETRY, "after", True, True)] if kept else \
        [(FIND, "before", True, False), (RETRY, "before", True, False), (FIND, "before", True, True),
         (RETRY, "before", True, True)]
    for operation, phase, drop, both in calls:
        t.part(f"ended with a call under way ({operation}, {phase}, {'dropped' if drop else 'sent late'}"
               f"{', both' if both else ''})", killed.at_a_call, operation, phase, drop, both)

    t.holds(f"portal-api was ended at each of {len(WRITES)} writes and {len(calls)} calls",
            killed.moments == len(WRITES) + len(calls), f"{killed.moments}: {len(writes)} writes and {len(calls)} calls")
    twice = [what for what, count in killed.sent if count > 1]
    t.notes.append(f"portal-api was ended at {killed.moments} moments: {len(writes)} writes of a run's log, each "
                   f"{'kept' if kept else 'lost'}, and {len(calls)} calls under way. Retry all went to the catalog twice, "
                   f"under one key, at {len(twice)} of them" + (": " + "; ".join(twice) if twice else "") + ".")

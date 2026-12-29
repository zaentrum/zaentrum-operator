"""The platform's databases dumped with the platform's own backup, and two runs later put back with its own restore
(README.md).

The two are the scripts of the chart's Jobs (operator/platform/chart/files/postgres-backup.sh and postgres-restore.sh),
run as the Jobs run them: /bin/bash -c with the script's text, in the Postgres image, over the network, with the
Jobs' settings. A Job itself needs a cluster, which this stand is none of.
"""

import re
import time

from containers import CHART_SQL  # ../common
from stand import Stopped, say

RETRY, FIND = "retryFailed", "processingOverview"


def job(t, script, what, **env):
    """The script of one of the chart's Jobs, run as the Job runs it. What it said."""
    given = {"PGHOST": "postgres", "PGUSER": "zaentrum", "PGPASSWORD": t.s.password, "BACKUP_DIR": "/backups",
             "DATABASES": "\n".join(t.s.DATABASES), "HOME": "/tmp"} | env
    settings = [word for name, value in given.items() for word in ("-e", f"{name}={value}")]
    p = t.s.compose("exec", "-T", *settings, "jobs", "/bin/bash", "-c", (CHART_SQL.parent / script).read_text(),
                    check=False, timeout=900)
    said = p.stdout + p.stderr
    (t.s.out / f"log-{script}.txt").write_text(said)
    say("  " + "\n  ".join(said.strip().splitlines()[-8:]))
    if not t.holds(f"{what}: {script} ends well", p.returncode == 0, said[-2000:]):
        raise Stopped(f"{script}: exit {p.returncode}")
    return said


def oids(t):
    return t.s.sql("SELECT (SELECT oid FROM pg_database WHERE datname = current_database()), 'automation_home'::regclass::oid,"
                   " 'automation_runs'::regclass::oid, 'automation_approvals'::regclass::oid", "portal")[0]


def calls(t):
    """How often the catalog has been asked or told anything by the flow."""
    return len(t.calls(RETRY)), len(t.calls(FIND))


def rows(t):
    return {a["name"]: a for a in t.portal("GET", "/automations")["automations"]}


def run(t, name, code, failed):
    t.s.up("jobs")

    # a second automation, so that "every" is more than one
    other = t.portal("POST", "/automations", {"title": "weekly retry", "key": "weekly-retry"}, want=201)["name"]
    t.save_and_publish(other, code.replace("title: nightly retry", "title: weekly retry").replace("cron: 0 3 * * *", "cron: 0 4 * * 0"),
                       "the second")
    names = [name, other]

    before = calls(t)
    first = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.a_night(first, failed, "the run before the dump", (before[1], before[0]))
    t.failed_again(failed, settle=5)

    # a run is under way as the dump is made: its call is in the log, and the request is held at the door
    failed = t.failed_of(t.steps())
    t.s.http("POST", "door", "/arm", {"phase": "before", "contains": RETRY}, token=None)
    under_way = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.s.wait("the second run's call is at the door",
             lambda: t.s.http("GET", "door", "/held", token=None)[2]["held"], 120, 0.5)
    made = oids(t)
    dumped = re.search(r"postgres-backup: wrote (\S+)", job(t, "postgres-backup.sh", "the dump", RETENTION="7"))
    t.s.http("POST", "door", "/release", {"drop": False}, token=None)
    if not dumped:
        raise Stopped("the backup names no dump")

    # two runs later: the one that was under way ends, and one more
    t.holds("the run that was under way as the dump was made ends done", t.ended(under_way)["state"] == "done",
            t.ended(under_way))
    t.failed_again(failed, settle=5)
    failed = t.failed_of(t.steps())
    later = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.holds("one more run after the dump ends done", t.ended(later)["state"] == "done", t.ended(later))
    t.failed_again(failed, settle=5)

    # put back: the databases' clients stopped, as the operator stops them
    t.s.keep_logs("katalog-manager")
    t.s.compose("stop", "katalog-manager", "portal-api")
    job(t, "postgres-restore.sh", "the restore", DUMP=dumped[1], PORTAL_DATABASE="portal")
    t.restores = 1
    seen = calls(t)
    t.s.up("katalog-manager")
    t.s.ready("katalog-manager")
    t.s.up("portal-api")
    t.s.ready("portal-api")

    t.holds("the restored database and its tables have other numbers than those written down", all(
        a != b for a, b in zip(made, oids(t))), {"before": made, "after": oids(t)})
    def restore_told():
        log = t.s.compose("logs", "--no-color", "--no-log-prefix", "portal-api", check=False).stdout
        return [line for line in log.splitlines() if "the database was restored" in line]

    try:
        t.s.wait("portal-api says that it was restored", restore_told, 30, 2)
    except Stopped as e:
        say(f"  {e}")
    told = restore_told()
    t.holds("portal-api says once that it was restored: 1 run stopped, 2 automations paused",
            len(told) == 1 and "1 runs stopped, 2 automations paused" in told[0], told)
    paused = rows(t)
    t.holds("every automation is paused, by the restore", set(paused) >= set(names) and all(
        paused[n]["state"] == "paused" and [p["by"] for p in paused[n]["pausedBy"]] == ["restore"] for n in names),
        {n: {k: paused.get(n, {}).get(k) for k in ("state", "pausedBy")} for n in names})
    held = t.portal("GET", f"/automation-runs/{under_way}")
    t.holds("the run that was under way in the dump is stopped, as restored",
            (held["state"], held.get("reason")) == ("stopped", "restored"), held)
    t.holds("the runs after the dump are not there", t.s.http("GET", "portal-api", f"/api/portal/automation-runs/{later}")[0] == 404)
    t.palette("catalog failed", "catalog retry all")
    status, _, refused = t.s.http("POST", "portal-api", f"/api/portal/automations/{name}/start")
    t.holds("nothing is started by hand", (status, (refused or {}).get("error")) == (409, "paused"), (status, refused))
    time.sleep(90)  # longer than a hold that nobody tells again lasts, and several of the runner's looks
    t.holds("nothing is called while they are paused", calls(t) == seen, {"before": seen, "after": calls(t)})

    failed = t.stand_failed()
    answer = t.portal("POST", "/automations/resume-restored")
    t.holds("resume-restored lets both go on", sorted(a["name"] for a in answer["resumed"]) == sorted(names)
            and not answer["paused"], answer)
    t.holds("both are on again", all(rows(t)[n]["state"] == "on" for n in names), {n: rows(t)[n]["state"] for n in names})
    time.sleep(90)
    t.holds("the stopped run is not taken up again, and nothing is called", calls(t) == seen,
            {"before": seen, "after": calls(t)})

    before = calls(t)
    last = t.portal("POST", f"/automations/{name}/start", want=201)["id"]
    t.a_night(last, failed, "after the resume", (before[1], before[0]))
    t.failed_again(failed, settle=5)

    # by now it is past the 3 minutes a run may be written by nobody before it is told
    t.holds("a restore, its stopped run and its pauses raise no alert that an automation stopped",
            not t.alerts_stopped(), t.alerts_stopped())

    keys = [t.key_of(e) for e in t.calls(RETRY)]
    wanted = sorted(t.key_for(r) for r in (first, under_way, later, last))
    t.holds("nothing was called twice: one request of retry all per run, of the four", sorted(keys) == wanted,
            {"keys": keys, "runs": wanted})

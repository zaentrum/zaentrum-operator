# An automation from its making to its end

The test of the automations
([operations](https://github.com/zaentrum/zaentrum/blob/main/spec/portal/operations.md),
section Automations). It starts PostgreSQL, Kafka, portal-api with automations
switched on, katalog-manager and the analyzer as containers, and drives an
automation by portal-api's own routes: made, saved as code, published, started,
by hand, by a schedule or by a fact.
What it says of the catalog it reads from katalog-manager, and from what went
through the door between portal-api and it. The scenario `page` does it by the
pages instead, in a browser, with the portal's web in front.

| Scenario | What it goes through |
|---|---|
| `nightly` | three titles whose files are broken stand failed. The flow of `nightly.yaml` is made, saved as code, published and started by hand: it finds them, tries them again with one call, and tells the admins. Then the same by its schedule, two minutes ahead. Each run's notice is there once for two admins, and each sees it for themselves, one by one or all at once. The platform's settings are refused without an operator, and no alert says the automation stopped. The catalog offers the command `older-catalog` holds the last release to lack |
| `fact` | the flow of `fact.yaml` starts by the catalog's fact `catalog.step.ended` of a failed step, asks the admins with the title's id and the step, and on yes retries that step, waits for the step of that title to end, and tells. The palette offers the fact with its label and fields, and a flow by a fact nobody offers is not published. Three titles handed over broken make three runs, one each, with their questions. Yes by one admin, no by the other, both at the same moment, and nobody until the limit, which has its own exit. The retried step's own end names the run and starts nothing, and another title's does not meet the run's wait. A fact from before the approval, while paused, without an approval or while switched off starts nothing, and what comes after does. portal-api ended by force at a write, with a second one beside it and with none, and the broker stopped for a minute: each fact starts its run, once |
| `killed-before` | two portal-apis beside each other on one database; portal-api is ended by force (`SIGKILL`) at every write of a run's log before it is kept, and with a request under way that the catalog never gets. The other portal-api carries each run to its end, and retry all is done once |
| `killed-after` | the same with every write kept, the writer ended before it learns of it, and with requests the catalog has: its answer never reaches portal-api, or it gets the request only after the sender is gone |
| `held` | a run held in its middle, after the catalog said what failed: paused and resumed; its approval withdrawn; automations switched off and on; retry all declared otherwise than approved, as an update of the catalog might, which fails the run and raises the alert until a run ends done again. And the pass of retry all, taken from its request and sent again: the same request, another request, another route, portal-api's own routes, and once the pass has run out |
| `restored` | the platform's databases dumped with the platform's own backup while a run is under way, two runs later put back with its own restore: every automation is paused, the run under way is stopped, nothing is called; **resume restored** lets them go on, and nothing is called twice. The two are the scripts of the chart's Jobs (`files/postgres-backup.sh`, `files/postgres-restore.sh`), run as the Jobs run them, with their settings: a Job itself needs a cluster |
| `older-catalog` | the last release's katalog-manager with the portal-api under test: the nightly retry runs to its end. For a command the release has not, the palette leaves it out, the draft and publishing answer `not-offered` for that step, and there is nothing to start; every request is answered. It declares no facts and sends none: the flow of `fact.yaml` is not published, `not-offered`; approved while the fact was declared, as before going back to this release, its fact is `away` and no step that ends starts a run |
| `older-portal` | the last release's portal-api with the catalog under test. Whether it runs automations is read from it: whether an automation has runs. Without a runner (v0.8.0), published with a schedule two minutes ahead, its time passes, nothing is sent to the catalog and nothing is lost. With one, the flow runs against the catalog under test |
| `page` | what an admin does on the first evening, by mouse and keyboard in a browser (`page/nightly-retry.spec.ts`): signs in, opens the tile **automations**, makes `nightly retry`, draws the flow of `nightly.yaml` from nothing, reads it as code and compares it with `nightly.yaml` without its layout, changes the hour in the code and sees it in the form of the start, publishes, presses **run now** and watches the run on its drawing, opens the notice from the bell, and finds the automation on, its last run done, in the list. Then the services are asked: one run, by hand; retry all once; each failed step run once more; one notice |

A schedule that comes due while a scenario runs would start a run of its own, so
the flows are published with a time about twelve hours from the clock. Only where
the clock itself is tested is it two minutes ahead: `nightly`'s second run, and
`older-portal` without a runner.

A **moment** is a write of the run's log or a call under way. A write is held in
the database: a trigger of the test's waits there for a lock the test holds. A
call is held at the door (`door.py`). What is done once is read at the door (every
request of retry all has the run's key `<run>/again:1/1` and the one answer) and
at the catalog (each failed step ran once more). The killed test is two
scenarios, so that each ends within its time; together they are 31 moments. The
writes are read from the transactions of the run's log after one run that nothing
ends, and have to be the ones `killed.py` names. A write elsewhere is not among
them: what portal-api writes to another table alone is not a moment here.

In `fact` a title handed over with a broken file is one failed step, and so one
fact the flow starts by. A title no run has tried again is a quiet one: where a
worker says once more that its step failed, the fact names no run, which is how
a fact is made while the analyzer or the broker is stopped. What the facts were
is read from the bus and from what portal-api wrote of them, and whether it has
looked at one from the automation's place in them, not from a time that passed.
portal-api is ended at three writes, each held in the database as in `killed`: of
a fact, before it is kept; of a run's beginning, before it is kept; and of a
fact as it is kept, with no second portal-api, while more steps end.

## At a release

`versions.json` pins under `released` the release the `older` scenarios take.
Whoever finishes a platform release raises it to that release, in the same hour.
When a scenario then goes red:

- `older-catalog`, at the palette or at the refusal: the release's catalog has
  `catalog storages move`. Name in `older.py` (`LACKS`, `MOVE`, `NOT_OFFERED`) a
  command the catalog under test has and the release has not; where there is none,
  the part about a missing command goes.
- `older-catalog`, at the palette's facts or `not-offered`: the release's catalog
  declares `facts[]`. Then `older.py` (`facts`) goes, as `fact` covers it, unless
  there is a fact the catalog under test has and the release has not, which the
  flow can then start by.
- `older-portal`: it takes the branch the release calls for by itself. Red then
  says that the release does not go with the catalog under test, which is a
  finding, or that runs have changed since the release, which the checks of a run
  (`automations.py`) have to learn.

## Run it

`.github/workflows/automations.yml` runs it, each scenario on a runner of its
own: by hand with the versions, on a pull request that changes it (the versions
of `versions.json`), and every night on the images `main` published. A version
is a branch, a tag or a commit, which is built, or `image:<tag>`, which is
pulled.

```sh
gh workflow run automations.yml -f images=v0.8.0
gh workflow run automations.yml -f versions="portal-api=main analyzer=0123abc"
```

A run keeps `automations-<scenario>`: `result.md`, the services' logs, what went
through the door (`door/exchanges.jsonl`), what the analyzer asked
(`exchanges.jsonl`), the bus and the rows of both databases.

A run of `page` also keeps, under `page/`, four pictures of the pages (1,440 by
900 at twice the pixels), the code of the flow that was drawn, the values from
before that two fields offered (`offered.json`, `offered-*.png`), what the
browser said (`browser.txt`), and where it failed a trace and a screenshot
(`failed/`).

By hand on a Linux machine with Docker, Python 3.12 and OpenSSL, and for `page`
Node 22 (it installs Chromium, by `npx playwright install --with-deps`):

```sh
python3 test/automations/automations.py nightly --work <folder>
python3 test/automations/automations.py page --work <folder>
```

The browser's test alone is type-checked without the stand:

```sh
cd test/automations/page && npm ci && npm run check
```

## What stands in for something

- `../common/standin.py`: the sign-in, the film database, which knows no title,
  and the doors, which write down what goes through. A browser is sent back with
  a code at once, without a form, as the one person, an admin; its access token
  holds two minutes, so that a page that stays open renews it.
- In `page`, `front.conf` is the platform's one address: the paths of the chart's
  Ingress to the services the stand has. `/api/config`, which chino-api answers,
  is not there, and the portal's web takes the sign-in of its own origin.
- In `restored`, the settings of the two scripts. They are a copy, not read from
  the rendered chart: of the `env` of the `backup` container in
  `templates/backup.yaml` (CronJob `zaentrum-backup`) and of the `restore`
  container in `templates/postgres-restore.yaml`. Left out: `RECORD_DIR`, so the
  set has no `backup.json`; the operator's `PLATFORM_UID`, `KEEP_BEFORE`,
  `KEEP_LAST_BEFORE` and `RESTORED_AT`; and the restore's `identity` container.
- In `killed` and `fact`, a trigger in the portal's database, which makes a write
  wait.
- The door between portal-api and the catalog can hold a request or its answer,
  and give the catalog's descriptor with one command declared otherwise, or with
  facts it does not declare.
- The broken files: films made with ffmpeg, every byte of them turned over.
- The catalog retries no failed step by itself here
  (`KATALOG_RETRY_MAX_ATTEMPTS=1`), so that whatever is tried again was tried
  again by the automation.

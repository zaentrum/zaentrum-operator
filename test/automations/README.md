# An automation from its making to its end

The test of the automations
([operations](https://github.com/zaentrum/zaentrum/blob/main/spec/portal/operations.md),
section Automations). It starts PostgreSQL, Kafka, portal-api with automations
switched on, katalog-manager and the analyzer as containers, and drives an
automation by portal-api's own routes: made, saved as code, published, started.
What it says of the catalog it reads from katalog-manager, and from what went
through the door between portal-api and it.

| Scenario | What it goes through |
|---|---|
| `nightly` | three titles whose files are broken stand failed. The flow of `nightly.yaml` is made, saved as code, published and started by hand: it finds them, tries them again with one call, and tells the admins. Then the same by its schedule, two minutes ahead. Each run's notice is there once for two admins, and each sees it for themselves, one by one or all at once. The platform's settings are refused without an operator, and no alert says the automation stopped |
| `killed-before` | two portal-apis beside each other on one database; portal-api is ended by force (`SIGKILL`) at every write of a run's log before it is kept, and with a request under way that the catalog never gets. The other portal-api carries each run to its end, and retry all is done once |
| `killed-after` | the same with every write kept, the writer ended before it learns of it, and with requests the catalog has: its answer never reaches portal-api, or it gets the request only after the sender is gone |
| `held` | a run held in its middle, after the catalog said what failed: paused and resumed; its approval withdrawn; automations switched off and on; retry all declared otherwise than approved, as an update of the catalog might, which fails the run and raises the alert until a run ends done again. And the pass of retry all, taken from its request and sent again: the same request, another request, another route, portal-api's own routes, and once the pass has run out |
| `restored` | the platform's databases dumped with the platform's own backup while a run is under way, two runs later put back with its own restore: every automation is paused, the run under way is stopped, nothing is called; **resume restored** lets them go on, and nothing is called twice. The two are the scripts of the chart's Jobs (`files/postgres-backup.sh`, `files/postgres-restore.sh`), run as the Jobs run them, with their settings: a Job itself needs a cluster |
| `older-catalog` | the last release's katalog-manager with the portal-api under test: the nightly retry runs to its end; for a command the release has not, the palette, the draft, publishing and a start by hand say that it can't be done, and every request is answered |
| `older-portal` | the last release's portal-api, which keeps and approves automations and has nothing that runs them: published with a schedule two minutes ahead, its time passes and nothing is sent to the catalog; there is no start and no run |

A **moment** is a write of the run's log or a call under way. A write is held in
the database: a trigger of the test's waits there for a lock the test holds. A
call is held at the door (`door.py`). What is done once is read at the door (every
request of retry all has the run's key `<run>/again:1/1` and the one answer) and
at the catalog (each failed step ran once more). The killed test is two
scenarios, so that each ends within its time; together they are thirty moments
and more.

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

By hand on a Linux machine with Docker, Python 3.12 and OpenSSL:

```sh
python3 test/automations/automations.py nightly --work <folder>
```

## What stands in for something

- `../common/standin.py`: the sign-in, the film database, which knows no title,
  and the doors, which write down what goes through.
- In `killed`, a trigger in the portal's database, which makes a write wait.
- The door between portal-api and the catalog can hold a request or its answer,
  and give the catalog's descriptor with one command declared otherwise.
- The broken files: films made with ffmpeg, every byte of them turned over.
- The catalog retries no failed step by itself here
  (`KATALOG_RETRY_MAX_ATTEMPTS=1`), so that whatever is tried again was tried
  again by the automation.

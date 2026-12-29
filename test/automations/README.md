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
| `nightly` | three titles whose files are broken stand failed. The flow of `nightly.yaml` is made, saved as code, published and started by hand: it finds them, tries them again with one call, and tells the admins. Then the same by its schedule, two minutes ahead. Each run's notice is there once for two admins, and each sees it for themselves |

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
- The broken files: films made with ffmpeg, every byte of them turned over.
- The catalog retries no failed step by itself here
  (`KATALOG_RETRY_MAX_ATTEMPTS=1`), so that whatever is tried again was tried
  again by the automation.

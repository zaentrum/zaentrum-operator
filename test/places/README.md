# The services together, each with its storages at places of its own

The test of L.C42
([the library](https://github.com/zaentrum/zaentrum/blob/main/spec/catalog/library.md),
section How a file is named). It starts PostgreSQL, Kafka, katalog-manager,
katalog-api, the analyzer, the transcoder, the packager, chino-stream and the
live worker as containers, with two storages, `media` and `fast`. Each container
that opens files has the two at places no other container has (`APART` in
`stack.py`), so a full path that slips from one service to another finds nothing.

| Scenario | What it goes through |
|---|---|
| `titles` | on each storage a film handed over by its full path, one by its name, and one a scan finds, its file named as one on the other storage; the first segment live and from the package, a subtitle, an extra, a better file with `replaceSource`, the removal |
| `away` | a storage's mark is taken away for a while: `fast`'s with a title half made, then `media`'s |
| `unmounted` | the transcoder without `fast`, and with it again |
| `old-workers` | the last release's workers, chino-stream and live worker with the catalog under test, the storages at the usual places |
| `old-catalog` | the last release's catalog with the other services under test. It knows one storage, so the title lies on `media` |

At the end of each: every file on both storages is one the layout knows, nothing
is left of a removed title, no container wrote into its own file system. Where the
places differ: the catalog's records hold katalog-manager's full paths, and the
requests between the services, the bus and each service's log name no other
service's place. An app is told no place, no storage and no file.

In `titles` the replaced original on `media` is retired: its file is gone, its record
stays. Until zaentrum/transcoder#12 is done it may be kept instead, if the deletion
check names that the whole title was not read through and nothing else. The run's
summary then says `not retired: zaentrum/transcoder#12`.

## Run it

`.github/workflows/places.yml` runs it, each scenario on a runner of its own: by
hand with the versions, on a pull request that changes it (the versions of
`versions.json`), and every night on the images `main` published. A version is a
branch, a tag or a commit, which is built, or `image:<tag>`, which is pulled.

```sh
gh workflow run places.yml -f images=v0.8.0-rc.1
gh workflow run places.yml -f versions="packager=main transcoder=0123abc"
```

A run keeps `places-<scenario>`: `result.md`, the services' logs, what they said to
each other (`exchanges.jsonl`), the bus, both storages' trees and the catalog's
rows.

By hand on a Linux machine with Docker, about 40 GB free, Python 3.12 and OpenSSL;
`<folder>/media` and `<folder>/fast` are two file systems, as the workflow makes them:

```sh
python3 test/places/places.py titles --work <folder>
```

## What stands in for something

- `../common/standin.py`: the sign-in (keys, the client-credentials grant, tokens of any
  role); the film database, which knows no title; and a door in front of the
  catalog and the live worker for each caller, which writes down what goes through.
- The films: 24 to 30 seconds, made with ffmpeg, each of a colour of its own, by
  which a segment is told to be of the right title.
- No graphics card: the encodes run on the processor.

A storage is away by its mark alone here; a share whose server does not answer is
in the services' own tests.

"""What the tests of the platform's services together stand on (test/places, test/automations):
the versions under test, the containers every stand has (PostgreSQL, Kafka, the stand-in of
standin.py and a container with ffmpeg), and how a scenario says what held.

A test's own stand is a Containers with its services added to config().
"""

import argparse
import concurrent.futures
import json
import os
import pathlib
import re
import secrets
import base64
import subprocess
import sys
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request

COMMON = pathlib.Path(__file__).resolve().parent
CHART_SQL = COMMON.parent.parent / "operator" / "platform" / "chart" / "files" / "sql"
TOPICS = ("item.discovered", "item.enriched", "item.analyzed", "item.transcoded", "item.packaged", "item.removed",
          "extra.queued", "extra.transcoded", "extra.packaged")
ISSUER = "http://standin:9000/realm"


class Stopped(Exception):
    """Something without which the scenario can't go on."""


def run(*cmd, check=True, timeout=600, **kw):
    p = subprocess.run([str(c) for c in cmd], capture_output=True, text=True, timeout=timeout, **kw)
    if check and p.returncode:
        raise Stopped(f"{' '.join(map(str, cmd))[:300]}: exit {p.returncode}\n{p.stdout[-3000:]}\n{p.stderr[-3000:]}")
    return p


def say(text):
    print(time.strftime("%H:%M:%S"), text, flush=True)


# ---- the versions under test


def resolve(name, spec, work, project, repository=None, folder=""):
    """The image of a service: image:<tag> is a published one, anything else a branch, a tag or a commit that is built,
    from the service's repository and the folder of its Dockerfile there."""
    if spec.startswith("image:"):
        image = f"ghcr.io/zaentrum/{name}:{spec[6:]}"
        run("docker", "pull", "-q", image, timeout=1500)
        digest = run("docker", "image", "inspect", "-f", "{{index .RepoDigests 0}}", image).stdout.strip()
        return image, f"{spec} ({digest.split('@')[-1][:19]})"
    src = work / "src" / name
    src.mkdir(parents=True)
    run("git", "init", "-q", src)
    run("git", "-C", src, "fetch", "-q", "--depth", "1", f"https://github.com/zaentrum/{repository or name}", spec)
    run("git", "-C", src, "checkout", "-q", "FETCH_HEAD")
    commit = run("git", "-C", src, "rev-parse", "HEAD").stdout.strip()
    image = f"{project}/{name}:{commit[:12]}"
    built = run("docker", "build", "--progress", "plain", "--build-arg", f"IMAGE_VERSION={commit}", "-t", image, src / folder,
                check=False, timeout=2400)
    (work / "out").mkdir(exist_ok=True)
    (work / "out" / f"build-{name}.log").write_text(built.stdout + built.stderr)
    if built.returncode:
        raise Stopped(f"{name} {spec} ({commit}) does not build:\n{built.stderr[-3000:]}")
    return image, f"{spec} ({commit[:12]})"


def arguments(scenarios):
    """The scenario, the work folder and the versions named on the command line."""
    args = argparse.ArgumentParser()
    args.add_argument("scenario", choices=scenarios)
    args.add_argument("--work", type=pathlib.Path, required=True)
    args.add_argument("--set", action="append", default=[], metavar="service=version")
    return args.parse_args()


def versions_named(said, named, released):
    """The version of every service: versions.json's, those named with --set, and of the services in released the last
    release's."""
    versions = dict(said["under test"])
    for one in named:
        name, _, version = one.partition("=")
        if name not in versions or not version:
            sys.exit(f"--set {one}: a service of {', '.join(versions)}, =, and its version")
        versions[name] = version
    return versions | {name: said["released"] for name in released}


def images_of(versions, work, project, began, built_from={}):
    """The images of all services, and what each is, three at a time."""
    images, shown = {}, {}

    def of(name):
        return resolve(name, versions[name], work, project, *built_from.get(name, ()))

    with concurrent.futures.ThreadPoolExecutor(3) as pool:
        for name, (image, what) in zip(versions, pool.map(of, versions)):
            images[name], shown[name] = image, what
            say(f"{name}: {what}")
    say(f"the images are there after {time.time() - began:.0f} s")
    return images, shown


# ---- what holds and what does not


class Checks:
    def __init__(self, stack):
        self.s = stack
        self.faults = []
        self.held = 0
        self.notes = []  # what a reader of a run that passed has to know

    def holds(self, what, ok, shown=""):
        if ok:
            self.held += 1
            say(f"  ok     {what}")
        else:
            text = shown if isinstance(shown, str) else json.dumps(shown, default=str)
            self.faults.append((what, text[:3000]))
            say(f"  FAULT  {what}\n         {text[:3000]}")
        return bool(ok)

    def part(self, what, do, *args, **kw):
        """A part of a scenario: one that stops is a fault, and the others go on."""
        say(f"== {what}")
        try:
            return do(*args, **kw)
        except Stopped as e:
            self.holds(what, False, str(e))
        except Exception:
            self.holds(what, False, traceback.format_exc())


def report(scenario, checks, began, shown, out):
    """What a run came to, printed, kept in <out>/result.md and in the runner's summary; then the exit code."""
    lines = [f"## {scenario}: " + (f"{len(checks.faults)} faults" if checks.faults else "passed"), "",
             f"{checks.held} checks held, {(time.time() - began) / 60:.0f} minutes", "",
             *(line for note in checks.notes for line in (note, "")), "| Service | Version |", "|---|---|",
             *(f"| {n} | {v} |" for n, v in shown.items()), ""]
    for what, why in checks.faults:
        lines += [f"**{what}**", "", "```", why[:1500], "```", ""]
    text = "\n".join(lines)
    print("\n" + text, flush=True)
    (out / "result.md").write_text(text)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as f:
            f.write(text + "\n")
    sys.exit(1 if checks.faults or not checks.held else 0)


# ---- the containers


class Containers:
    PROJECT = None  # the compose project's name
    TOOLS = None  # the service whose image has ffmpeg
    PORTS = {}  # service: its port on the host, "standin" among them
    ROLES = {}  # client: the realm role its token carries
    READY = {}  # service: the path that answers 200 once it is up, /healthz unless said

    def __init__(self, work, images):
        self.work, self.images = work, images
        self.out = work / "out"
        self.key = base64.b64encode(secrets.token_bytes(32)).decode()
        self.password = secrets.token_hex(12)
        self.user = f"{os.getuid()}:0"
        self.tokens = {}

    def common_services(self):
        """PostgreSQL, Kafka, the stand-in and the container of the tools, for the compose project."""
        return {
            "postgres": {
                "image": "postgres:16-alpine",
                "environment": {"POSTGRES_USER": "zaentrum", "POSTGRES_PASSWORD": self.password, "POSTGRES_DB": "katalog"},
                "volumes": [f"{CHART_SQL}:/sql:ro"],
                "healthcheck": {"test": ["CMD", "pg_isready", "-h", "127.0.0.1", "-U", "zaentrum", "-d", "katalog"],
                                "interval": "2s", "retries": 60}},
            "kafka": {
                "image": "apache/kafka:3.8.0",
                "environment": {
                    "KAFKA_NODE_ID": "1", "KAFKA_PROCESS_ROLES": "broker,controller",
                    "KAFKA_CONTROLLER_QUORUM_VOTERS": "1@127.0.0.1:9093", "KAFKA_CONTROLLER_LISTENER_NAMES": "CONTROLLER",
                    "KAFKA_LISTENERS": "CLIENT://0.0.0.0:9092,CONTROLLER://0.0.0.0:9093",
                    "KAFKA_ADVERTISED_LISTENERS": "CLIENT://kafka:9092",
                    "KAFKA_LISTENER_SECURITY_PROTOCOL_MAP": "CLIENT:PLAINTEXT,CONTROLLER:PLAINTEXT",
                    "KAFKA_INTER_BROKER_LISTENER_NAME": "CLIENT", "KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR": "1",
                    "KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR": "1", "KAFKA_TRANSACTION_STATE_LOG_MIN_ISR": "1",
                    "KAFKA_DEFAULT_REPLICATION_FACTOR": "1", "KAFKA_NUM_PARTITIONS": "1",
                    "KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS": "0",
                    "CLUSTER_ID": "zaentrum-kraft-0000000000001", "KAFKA_HEAP_OPTS": "-Xmx512m -Xms512m"}},
            "standin": {
                "image": "python:3.12-alpine", "command": ["python", "-u", "/standin/standin.py"],
                "ports": [f"127.0.0.1:{self.PORTS['standin']}:9000"],
                "volumes": [f"{COMMON}/standin.py:/standin/standin.py:ro", f"{self.work}/tls/tls.crt:/standin/tls.crt:ro",
                            f"{self.work}/tls/tls.key:/standin/tls.key:ro", f"{self.out}:/tap"],
                "networks": {"default": {"aliases": ["api.themoviedb.org", "image.tmdb.org", "webservice.fanart.tv",
                                                     "www.omdbapi.com"]}}},
            # ffmpeg and ffprobe to make the films and to look at what is played
            "tools": {"image": self.images[self.TOOLS], "user": self.user, "init": True, "network_mode": "none",
                      "entrypoint": ["sleep", "infinity"], "volumes": [f"{self.work}/films:/films", f"{self.out}:/out"]},
        }

    def config(self):
        """The compose project."""
        return {"name": self.PROJECT, "services": self.common_services()}

    def compose(self, *args, check=True, timeout=600):
        file = self.work / "compose.json"
        file.write_text(json.dumps(self.config(), indent=1))
        return run("docker", "compose", "-f", file, *args, check=check, timeout=timeout)

    def up(self, *names):
        self.compose("up", "-d", "--no-deps", *names)

    def keep_logs(self, name):
        p = self.compose("logs", "--no-color", "--no-log-prefix", "--timestamps", name, check=False)
        with open(self.out / f"log-{name}.txt", "a", encoding="utf-8") as f:
            f.write(p.stdout + p.stderr)

    def again(self, name):
        """The service with the mounts and the settings it has to have now; what it said so far is kept."""
        self.keep_logs(name)
        self.compose("rm", "-sf", name)
        self.up(name)

    def start(self):
        """The common containers, the topics of the bus and the catalog's base schema."""
        self.out.mkdir(exist_ok=True)
        self.out.chmod(0o777)
        (self.work / "films").mkdir(exist_ok=True)
        (self.work / "tls").mkdir(exist_ok=True)
        run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", f"/CN={self.PROJECT}",
            "-keyout", self.work / "tls" / "tls.key", "-out", self.work / "tls" / "tls.crt", "-addext",
            "subjectAltName=DNS:api.themoviedb.org,DNS:image.tmdb.org,DNS:webservice.fanart.tv,DNS:www.omdbapi.com")
        (self.work / "tls" / "tls.key").chmod(0o644)
        self.compose("up", "-d", "--wait", "postgres", "kafka", "standin", "tools", timeout=900)
        self.wait("the sign-in", lambda: self.http("GET", "standin", "/realm/keys", token=None)[0] == 200)
        for topic in TOPICS:
            self.wait("the bus", lambda: self.compose(
                "exec", "-T", "kafka", "/opt/kafka/bin/kafka-topics.sh", "--bootstrap-server", "kafka:9092", "--create",
                "--if-not-exists", "--topic", "stube.catalog." + topic, check=False).returncode == 0)
        # the base schema as the chart's init container brings it in: the first file until it is clean, then the second
        psql = ("exec", "-T", "postgres", "psql", "-q", "-h", "127.0.0.1", "-U", "zaentrum", "-d", "katalog")
        for _ in range(6):
            if "ERROR:" not in self.compose(*psql, "-f", "/sql/schema-postgres.sql", check=False).stderr:
                break
        self.compose(*psql, "-v", "ON_ERROR_STOP=1", "-f", "/sql/schema-extra.sql")

    # ---- asking

    def token(self, client):
        if client not in self.tokens:
            roles = self.ROLES.get(client, "")
            query = urllib.parse.urlencode({"client": client, "roles": roles})
            self.tokens[client] = self.http("GET", "standin", "/mint?" + query, token=None)[2]["token"]
        return self.tokens[client]

    def heard_by(self, service, path, status, got, data):
        """What a service answered, for a stand that looks at it."""

    def http(self, method, service, path, body=None, token="admin", headers=None, timeout=120):
        """(status, headers, the answer: JSON where it is one, else its bytes)"""
        head = dict(headers or {})
        if token:
            head["Authorization"] = "Bearer " + self.token(token)
        raw = None
        if body is not None:
            raw, head["Content-Type"] = json.dumps(body).encode(), "application/json"
        req = urllib.request.Request(f"http://127.0.0.1:{self.PORTS[service]}{path}", data=raw, headers=head, method=method)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                status, got, data = r.status, r.headers, r.read()
        except urllib.error.HTTPError as e:
            status, got, data = e.code, e.headers, e.read()
        except OSError as e:
            return 0, {}, str(e).encode()
        self.heard_by(service, path, status, got, data)
        if "json" in got.get("Content-Type", ""):
            try:
                data = json.loads(data)
            except ValueError:
                pass
        return status, got, data

    def gql(self, query, token="admin", names=False, **variables):
        """(the data, the first error's code and message or None)"""
        head = {"Zaentrum-File-Names": "1"} if names else {}
        status, _, got = self.http("POST", "katalog-manager", "/query", {"query": query, "variables": variables}, token, head)
        if status != 200 or not isinstance(got, dict):
            return None, f"HTTP {status}: {got!r:.500}"
        errors = got.get("errors")
        if errors:
            e = errors[0]
            return got.get("data"), f"{(e.get('extensions') or {}).get('code', '')}: {e.get('message')}"
        return got["data"], None

    def ask(self, query, **kw):
        data, error = self.gql(query, **kw)
        if error:
            raise Stopped(f"katalog-manager refuses {query[:120]!r}: {error}")
        return data

    def sql(self, query, database="katalog"):
        p = self.compose("exec", "-T", "postgres", "psql", "-h", "127.0.0.1", "-U", "zaentrum", "-d", database, "-At", "-F", "\t",
                         "-c", query)
        return [line.split("\t") for line in p.stdout.splitlines()]

    def wait(self, what, look, timeout=120, every=2):
        end, got = time.time() + timeout, None
        while time.time() < end:
            got = look()
            if got:
                return got
            time.sleep(every)
        raise Stopped(f"{what}: not within {timeout} s")

    def ready(self, name, timeout=180):
        path = self.READY.get(name, "/healthz")
        if name in self.PORTS:
            self.wait(f"{name} is up", lambda: self.http("GET", name, path, token=None)[0] == 200, timeout)
        else:  # no port is published: asked from inside
            look = "import urllib.request as u; u.urlopen('http://127.0.0.1:8080/readyz', timeout=5)"
            self.wait(f"{name} is up", lambda: self.compose("exec", "-T", name, "python3", "-c", look, check=False).returncode == 0,
                      timeout)

    def ffmpeg(self, *args, tool="ffmpeg"):
        p = subprocess.run(["docker", "compose", "-f", str(self.work / "compose.json"), "exec", "-T", "tools", tool, "-v", "error",
                            *map(str, args)], capture_output=True, timeout=600)
        return p.returncode, p.stdout, p.stderr.decode("utf-8", "replace")

    # ---- what is kept when it ends

    def bus(self):
        p = self.compose("exec", "-T", "kafka", "/opt/kafka/bin/kafka-console-consumer.sh", "--bootstrap-server", "kafka:9092",
                         "--include", r"stube\..*", "--from-beginning", "--timeout-ms", "15000", check=False)
        (self.out / "bus.txt").write_text(p.stdout)
        return p.stdout

    def rows(self, database="katalog", file="catalog.sql"):
        p = self.compose("exec", "-T", "postgres", "pg_dump", "-h", "127.0.0.1", "-U", "zaentrum", "-d", database, "--data-only",
                         "--column-inserts", check=False)
        (self.out / file).write_text(p.stdout)
        return p.stdout

    def changed(self, name):
        """What a container's own file system holds beyond its image."""
        box = self.compose("ps", "-aq", name).stdout.strip()
        return re.findall(r"^[AC] (.+)$", run("docker", "diff", box).stdout, re.M) if box else []

    def down(self):
        self.compose("down", "-v", "--remove-orphans", "-t", "5", check=False)

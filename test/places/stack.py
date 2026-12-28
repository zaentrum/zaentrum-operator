"""The platform's services as containers, each with the two storages at places of its own."""

import json
import os
import pathlib
import re
import secrets
import base64
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
CHART_SQL = HERE.parent.parent / "operator" / "platform" / "chart" / "files" / "sql"
VOLUMES = ("media", "fast")

# Where each container that opens files has the two storages.
USUAL = ("/var/lib/katalog", "/var/lib/katalog-volumes/fast")
APART = {
    "katalog-manager": USUAL,  # its records hold full paths, and these are the places the chart gives it
    "analyzer": ("/an/one", "/an/two"),
    "transcoder": ("/tc/first/disk", "/tc/second-disk"),
    "packager": ("/pk/a", "/srv/pk/b"),
    "chino-stream": ("/cs/films", "/cs/quick"),
    "live-worker": ("/lw/m", "/mnt/lw/f"),
}
SERVICES = ("katalog-manager", "katalog-api", "analyzer", "transcoder", "packager", "chino-stream", "live-worker")
WORKERS = ("analyzer", "transcoder", "packager")
TOPICS = ("item.discovered", "item.enriched", "item.analyzed", "item.transcoded", "item.packaged", "item.removed",
          "extra.queued", "extra.transcoded", "extra.packaged")
PORTS = {"katalog-manager": 18081, "katalog-api": 18082, "chino-stream": 18083, "live-worker": 18084, "standin": 18085}
INSIDE = {"live-worker": 8090, "standin": 9000}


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


def resolve(name, spec, work):
    """The image of a service: image:<tag> is a published one, anything else a branch, a tag or a commit that is built."""
    if spec.startswith("image:"):
        image = f"ghcr.io/zaentrum/{name}:{spec[6:]}"
        run("docker", "pull", "-q", image, timeout=1500)
        digest = run("docker", "image", "inspect", "-f", "{{index .RepoDigests 0}}", image).stdout.strip()
        return image, f"{spec} ({digest.split('@')[-1][:19]})"
    src = work / "src" / name
    src.mkdir(parents=True)
    run("git", "init", "-q", src)
    run("git", "-C", src, "fetch", "-q", "--depth", "1", f"https://github.com/zaentrum/{name}", spec)
    run("git", "-C", src, "checkout", "-q", "FETCH_HEAD")
    commit = run("git", "-C", src, "rev-parse", "HEAD").stdout.strip()
    image = f"places/{name}:{commit[:12]}"
    built = run("docker", "build", "--progress", "plain", "--build-arg", f"IMAGE_VERSION={commit}", "-t", image, src,
                check=False, timeout=2400)
    (work / "out").mkdir(exist_ok=True)
    (work / "out" / f"build-{name}.log").write_text(built.stdout + built.stderr)
    if built.returncode:
        raise Stopped(f"{name} {spec} ({commit}) does not build:\n{built.stderr[-3000:]}")
    return image, f"{spec} ({commit[:12]})"


# ---- the containers


class Stack:
    def __init__(self, work, images, places):
        self.work, self.images, self.places = work, images, places
        self.out = work / "out"
        self.key = base64.b64encode(secrets.token_bytes(32)).decode()
        self.password = secrets.token_hex(12)
        self.without = {}  # service: volumes it does not have
        self.user = f"{os.getuid()}:0"
        self.tokens = {}
        self.heard = []  # what a viewer's app was answered

    def disk(self, volume):
        return self.work / volume

    def place(self, service, volume):
        return self.places[service][VOLUMES.index(volume)]

    def has(self, service):
        return [v for v in VOLUMES if v not in self.without.get(service, ())]

    def files(self, service, read_only=False):
        mounts = [{"type": "bind", "source": str(self.disk(v)), "target": self.place(service, v), "read_only": read_only}
                  for v in self.has(service)]
        return mounts, ",".join(f"{v}={self.place(service, v)}" for v in self.has(service))

    def config(self):
        """The compose project, with the settings the platform's chart gives each service."""
        base = {"user": self.user, "init": True}
        db = f"postgres:5432/katalog?sslmode=disable"
        issuer = "http://standin:9000/realm"
        services = {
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
                "ports": [f"127.0.0.1:{PORTS['standin']}:9000"],
                "volumes": [f"{HERE}/standin.py:/standin/standin.py:ro", f"{self.work}/tls/tls.crt:/standin/tls.crt:ro",
                            f"{self.work}/tls/tls.key:/standin/tls.key:ro", f"{self.out}:/tap"],
                "networks": {"default": {"aliases": ["api.themoviedb.org", "image.tmdb.org", "webservice.fanart.tv",
                                                     "www.omdbapi.com"]}}},
            # ffmpeg and ffprobe to make the films and to look at what is played
            "tools": {"image": self.images["transcoder"], "user": self.user, "init": True, "network_mode": "none",
                      "entrypoint": ["sleep", "infinity"], "volumes": [f"{self.work}/films:/films", f"{self.out}:/out"]},
        }

        mounts, table = self.files("katalog-manager")
        media, fast = self.places["katalog-manager"]
        services["katalog-manager"] = base | {
            "image": self.images["katalog-manager"], "ports": [f"127.0.0.1:{PORTS['katalog-manager']}:8080"],
            "environment": {
                "SERVER_PORT": "8080", "SPRING_SECURITY_OAUTH2_RESOURCESERVER_JWT_ISSUER_URI": issuer,
                "KATALOG_AUDIENCE": "katalog", "SPRING_DATASOURCE_URL": f"jdbc:postgresql://{db}",
                "SPRING_DATASOURCE_USERNAME": "zaentrum", "SPRING_DATASOURCE_PASSWORD": self.password,
                "KEYCLOAK_KATALOG_CLIENT_ID": "zaentrum-manager", "NFS_ROOT": f"{media}/media",
                "LIBRARY_VOLUMES": f"fast={fast}", "MEDIA_VOLUMES": table, "TMDB_API_KEY": "places",
                "TMDB_REFRESH_INTERVAL": "off", "SSL_CERT_FILE": "/tls.crt", "KAFKA_BROKERS": "kafka:9092",
                "KAFKA_GROUP_ID": "places", "CHAPTERSDB_ENABLED": "false", "STREAM_SIGNING_KEY": self.key,
                "KATALOG_RETRY_INTERVAL": "5s", "KATALOG_RETRY_BACKOFF": "15s"},
            "volumes": mounts + [{"type": "bind", "source": f"{self.work}/tls/tls.crt", "target": "/tls.crt", "read_only": True}]}
        services["katalog-api"] = base | {
            "image": self.images["katalog-api"], "ports": [f"127.0.0.1:{PORTS['katalog-api']}:8080"],
            "environment": {"KATALOG_API_ADDR": ":8080", "KATALOG_API_OIDC_ISSUER": issuer, "KATALOG_API_OIDC_AUDIENCE": "katalog",
                            "KATALOG_API_PG_URL": f"postgres://zaentrum:{self.password}@{db}"}}

        doors = {"analyzer": 9101, "transcoder": 9102, "packager": 9103}
        of_its_own = {
            "analyzer": {"ENABLE_WHISPER": "false", "TIDB_ENABLED": "false"},
            "transcoder": {"ENCODER": "cpu", "DECODER": "cpu", "LADDER": "source:hevc", "EXTRA_LADDER": "source:hevc",
                           "X264_PRESET": "ultrafast", "X265_PRESET": "ultrafast"},
            "packager": {"EXTRAS_GROUP_ID": "packager-extras"},
        }
        for name in WORKERS:
            mounts, table = self.files(name)
            tops = [self.place(name, v) for v in self.has(name)]
            services[name] = base | {
                "image": self.images[name], "volumes": mounts,
                "environment": {
                    "KATALOG_API_URL": f"http://standin:{doors[name]}", "OIDC_TOKEN_URL": issuer + "/token",
                    "OIDC_CLIENT_ID": "zaentrum-manager", "OIDC_CLIENT_SECRET": "places", "KAFKA_BROKERS": "kafka:9092",
                    "MEDIA_ROOTS": ":".join([tops[0] + "/media", *tops]), "MEDIA_VOLUMES": table} | of_its_own[name]}

        mounts, table = self.files("chino-stream", read_only=True)
        services["chino-stream"] = base | {
            "image": self.images["chino-stream"], "ports": [f"127.0.0.1:{PORTS['chino-stream']}:8080"], "volumes": mounts,
            "tmpfs": ["/var/cache/katalog-hls:mode=1777"],
            "environment": {
                "LISTEN_ADDR": ":8080", "KATALOG_API_BASE_URL": "http://standin:9104",
                "MEDIA_ROOT": ":".join(self.place("chino-stream", v) for v in self.has("chino-stream")), "MEDIA_VOLUMES": table,
                "OIDC_ISSUER": issuer, "OIDC_AUDIENCE": "chino", "AUTH_ENABLED": "true", "STREAM_SIGNING_KEY": self.key,
                "HLS_CACHE_DIR": "/var/cache/katalog-hls", "USE_NVENC": "false", "TRANSCODE_PRESET": "veryfast",
                "LIVE_WORKER_URL": "http://standin:9105", "LIVE_WORKER_MODE": "on", "LIVE_WORKER_TOKEN": "places"}}
        mounts, table = self.files("live-worker", read_only=True)
        services["live-worker"] = base | {
            "image": self.images["live-worker"], "ports": [f"127.0.0.1:{PORTS['live-worker']}:8090"], "volumes": mounts,
            "environment": {
                "LIVE_WORKER_LISTEN": ":8090", "LIVE_WORKER_GPU_SLOTS": "0", "LIVE_WORKER_CPU_SLOTS": "2", "LIVE_WORKER_HW": "none",
                "LIVE_WORKER_MEDIA_ROOTS": ":".join(self.place("live-worker", v) for v in self.has("live-worker")),
                "MEDIA_VOLUMES": table, "LIVE_WORKER_TOKEN": "places"}}
        return {"name": "places", "services": services}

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
        self.out.mkdir(exist_ok=True)
        self.out.chmod(0o777)
        (self.work / "films").mkdir(exist_ok=True)
        (self.work / "tls").mkdir(exist_ok=True)
        run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=places",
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
            roles = {"admin": "zaentrum-admin", "places-addon": "zaentrum-addon"}.get(client, "")
            query = urllib.parse.urlencode({"client": client, "roles": roles})
            self.tokens[client] = self.http("GET", "standin", "/mint?" + query, token=None)[2]["token"]
        return self.tokens[client]

    def http(self, method, service, path, body=None, token="admin", headers=None, timeout=120):
        """(status, headers, the answer: JSON where it is one, else its bytes)"""
        head = dict(headers or {})
        if token:
            head["Authorization"] = "Bearer " + self.token(token)
        raw = None
        if body is not None:
            raw, head["Content-Type"] = json.dumps(body).encode(), "application/json"
        req = urllib.request.Request(f"http://127.0.0.1:{PORTS[service]}{path}", data=raw, headers=head, method=method)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                status, got, data = r.status, r.headers, r.read()
        except urllib.error.HTTPError as e:
            status, got, data = e.code, e.headers, e.read()
        except OSError as e:
            return 0, {}, str(e).encode()
        if service == "chino-stream":
            kind = got.get("Content-Type", "")
            if not kind.startswith(("video/", "audio/", "image/")):
                self.heard.append((path, status, data.decode("utf-8", "replace")))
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

    def sql(self, query):
        p = self.compose("exec", "-T", "postgres", "psql", "-h", "127.0.0.1", "-U", "zaentrum", "-d", "katalog", "-At", "-F", "\t",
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
        path = {"live-worker": "/readyz", "chino-stream": "/readyz"}.get(name, "/healthz")
        if name in PORTS:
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

    def tree(self, volume):
        """Every file and empty folder of a storage, by its path from the storage's top."""
        found = {}
        top = self.disk(volume)
        for folder, folders, names in os.walk(top):
            for n in names:
                p = pathlib.Path(folder, n)
                found[str(p.relative_to(top))] = p.lstat().st_size
            if not folders and not names and pathlib.Path(folder) != top:
                found[str(pathlib.Path(folder).relative_to(top)) + "/"] = 0
        return dict(sorted(found.items()))

    def keep(self, label=""):
        for v in VOLUMES:
            (self.out / f"tree-{v}{label}.txt").write_text("".join(f"{s:>12} {p}\n" for p, s in self.tree(v).items()))

    def bus(self):
        p = self.compose("exec", "-T", "kafka", "/opt/kafka/bin/kafka-console-consumer.sh", "--bootstrap-server", "kafka:9092",
                         "--include", r"stube\..*", "--from-beginning", "--timeout-ms", "15000", check=False)
        (self.out / "bus.txt").write_text(p.stdout)
        return p.stdout

    def rows(self):
        p = self.compose("exec", "-T", "postgres", "pg_dump", "-h", "127.0.0.1", "-U", "zaentrum", "-d", "katalog", "--data-only",
                         "--column-inserts", check=False)
        (self.out / "catalog.sql").write_text(p.stdout)
        return p.stdout

    def changed(self, name):
        """What a container's own file system holds beyond its image."""
        box = self.compose("ps", "-aq", name).stdout.strip()
        return re.findall(r"^[AC] (.+)$", run("docker", "diff", box).stdout, re.M) if box else []

    def down(self):
        self.compose("down", "-v", "--remove-orphans", "-t", "5", check=False)

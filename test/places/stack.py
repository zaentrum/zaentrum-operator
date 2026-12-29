"""The platform's services as containers, each with the two storages at places of its own, on what every stand has
(../common/containers.py)."""

import os
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "common"))

from containers import ISSUER, Containers, Stopped, say  # noqa: E402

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
INSIDE = {"live-worker": 8090, "standin": 9000}


class Stack(Containers):
    PROJECT = "places"
    TOOLS = "transcoder"
    PORTS = {"katalog-manager": 18081, "katalog-api": 18082, "chino-stream": 18083, "live-worker": 18084, "standin": 18085}
    ROLES = {"admin": "zaentrum-admin", "places-addon": "zaentrum-addon"}
    READY = {"live-worker": "/readyz", "chino-stream": "/readyz"}

    def __init__(self, work, images, places):
        super().__init__(work, images)
        self.places = places
        self.without = {}  # service: volumes it does not have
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
        issuer = ISSUER
        services = self.common_services()

        mounts, table = self.files("katalog-manager")
        media, fast = self.places["katalog-manager"]
        services["katalog-manager"] = base | {
            "image": self.images["katalog-manager"], "ports": [f"127.0.0.1:{self.PORTS['katalog-manager']}:8080"],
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
            "image": self.images["katalog-api"], "ports": [f"127.0.0.1:{self.PORTS['katalog-api']}:8080"],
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
            "image": self.images["chino-stream"], "ports": [f"127.0.0.1:{self.PORTS['chino-stream']}:8080"], "volumes": mounts,
            "tmpfs": ["/var/cache/katalog-hls:mode=1777"],
            "environment": {
                "LISTEN_ADDR": ":8080", "KATALOG_API_BASE_URL": "http://standin:9104",
                "MEDIA_ROOT": ":".join(self.place("chino-stream", v) for v in self.has("chino-stream")), "MEDIA_VOLUMES": table,
                "OIDC_ISSUER": issuer, "OIDC_AUDIENCE": "chino", "AUTH_ENABLED": "true", "STREAM_SIGNING_KEY": self.key,
                "HLS_CACHE_DIR": "/var/cache/katalog-hls", "USE_NVENC": "false", "TRANSCODE_PRESET": "veryfast",
                "LIVE_WORKER_URL": "http://standin:9105", "LIVE_WORKER_MODE": "on", "LIVE_WORKER_TOKEN": "places"}}
        mounts, table = self.files("live-worker", read_only=True)
        services["live-worker"] = base | {
            "image": self.images["live-worker"], "ports": [f"127.0.0.1:{self.PORTS['live-worker']}:8090"], "volumes": mounts,
            "environment": {
                "LIVE_WORKER_LISTEN": ":8090", "LIVE_WORKER_GPU_SLOTS": "0", "LIVE_WORKER_CPU_SLOTS": "2", "LIVE_WORKER_HW": "none",
                "LIVE_WORKER_MEDIA_ROOTS": ":".join(self.place("live-worker", v) for v in self.has("live-worker")),
                "MEDIA_VOLUMES": table, "LIVE_WORKER_TOKEN": "places"}}
        return {"name": self.PROJECT, "services": services}

    def heard_by(self, service, path, status, got, data):
        if service == "chino-stream":
            kind = got.get("Content-Type", "")
            if not kind.startswith(("video/", "audio/", "image/")):
                self.heard.append((path, status, data.decode("utf-8", "replace")))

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

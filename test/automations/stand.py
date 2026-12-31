"""The services an automation goes through, as containers, on what every stand has (../common/containers.py):
portal-api, katalog-manager and the analyzer, with the door of door.py between portal-api and the catalog. Where an
image of the portal's web is given, that too, and in front of both the one address a browser has (front.conf)."""

import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "common"))

from containers import COMMON, ISSUER, Containers, Stopped, run, say  # noqa: E402

SERVICES = ("portal-api", "katalog-manager", "analyzer")
WEB = "zaentrum-portal"  # the portal's web, for the scenario with a browser
# where a service is built from, where that is not the repository of its own name: (repository, folder)
BUILT_FROM = {"portal-api": ("zaentrum-portal", "server")}
MEDIA = "/var/lib/katalog"  # where katalog-manager and the analyzer have the one storage


class Stand(Containers):
    PROJECT = "automations"
    TOOLS = "analyzer"
    # the platform's databases, as the chart names them; the stand's services use two, the others are there and empty
    DATABASES = ("chino", "katalog", "keycloak", "portal")
    PORTS = {"katalog-manager": 18081, "standin": 18085, "door": 18086, "portal-api": 18087, "portal-api-2": 18088,
             "front": 18080}
    ADDRESS = f"http://localhost:{PORTS['front']}"  # the platform's, as a browser has it
    # the portal-apis that can run beside each other on the one database, and the door's port each calls the catalog by
    PORTALS = {"portal-api": 9106, "portal-api-2": 9107}
    # two admins: what an automation tells is told to both, and seen by each alone
    ROLES = {"admin": "zaentrum-admin", "admin-two": "zaentrum-admin", "addon": "zaentrum-addon"}

    def __init__(self, work, images):
        super().__init__(work, images)
        self.media = work / "media"
        self.door = self.out / "door"  # what went through the door
        self.switched_off = False  # whether portal-api is given automations switched off
        self.page = WEB in images  # whether there is a browser's way in

    def portal_env(self, name):
        """portal-api's settings, as the platform's chart gives them, automations switched on. Its name in the database
        is its container's."""
        return {
            "SERVER_PORT": "8080",
            "PG_URL": f"postgres://zaentrum:{self.password}@postgres:5432/portal?sslmode=disable&application_name={name}",
            "OIDC_ISSUER": ISSUER, "PORTAL_ADMIN_ROLE": "zaentrum-admin",
            # with a browser, the portal's web's own client too, as the chart has it
            "PORTAL_ADMIN_CLIENTS": "admin,admin-two" + (",zaentrum-web" if self.page else ""),
            "PORTAL_KATALOG_MANAGER_URL": f"http://door:{self.PORTALS[name]}", "PORTAL_KATALOG_API_URL": "-",
            "PORTAL_AUTOMATIONS_ENABLED": str(not self.switched_off).lower(), "PORTAL_PUBLIC_URL": "http://platform.test",
            "PORTAL_PASS_KEY_FILE": "/pass/key", "KAFKA_BROKERS": "kafka:9092"}  # where the facts are read

    def config(self):
        services = self.common_services()
        base = {"user": self.user, "init": True}
        storage = {"type": "bind", "source": str(self.media), "target": MEDIA}
        services["katalog-manager"] = base | {
            "image": self.images["katalog-manager"], "ports": [f"127.0.0.1:{self.PORTS['katalog-manager']}:8080"],
            "environment": {
                "SERVER_PORT": "8080", "SPRING_SECURITY_OAUTH2_RESOURCESERVER_JWT_ISSUER_URI": ISSUER,
                "KATALOG_AUDIENCE": "katalog", "SPRING_DATASOURCE_URL": "jdbc:postgresql://postgres:5432/katalog?sslmode=disable",
                "SPRING_DATASOURCE_USERNAME": "zaentrum", "SPRING_DATASOURCE_PASSWORD": self.password,
                "KEYCLOAK_KATALOG_CLIENT_ID": "zaentrum-manager", "NFS_ROOT": f"{MEDIA}/media",
                "MEDIA_VOLUMES": f"media={MEDIA}", "TMDB_API_KEY": "automations", "TMDB_REFRESH_INTERVAL": "off",
                "SSL_CERT_FILE": "/tls.crt", "KAFKA_BROKERS": "kafka:9092", "KAFKA_GROUP_ID": "automations",
                "CHAPTERSDB_ENABLED": "false", "STREAM_SIGNING_KEY": self.key,
                # whose passes it takes: whichever portal-api is there
                "PORTAL_API_URL": "http://portals:8080",
                # a step that failed stays failed, until somebody or something tries it again
                "KATALOG_RETRY_MAX_ATTEMPTS": "1", "KATALOG_RETRY_INTERVAL": "5s"},
            "volumes": [storage, {"type": "bind", "source": f"{self.work}/tls/tls.crt", "target": "/tls.crt", "read_only": True}]}
        services["analyzer"] = base | {
            "image": self.images["analyzer"], "volumes": [storage],
            "environment": {
                "KATALOG_API_URL": "http://standin:9101", "OIDC_TOKEN_URL": ISSUER + "/token",
                "OIDC_CLIENT_ID": "zaentrum-manager", "OIDC_CLIENT_SECRET": "automations", "KAFKA_BROKERS": "kafka:9092",
                "MEDIA_ROOTS": f"{MEDIA}/media:{MEDIA}", "MEDIA_VOLUMES": f"media={MEDIA}",
                "ENABLE_WHISPER": "false", "TIDB_ENABLED": "false"}}
        services["door"] = {
            "image": "python:3.12-alpine", "command": ["python", "-u", "/door/door.py"],
            "ports": [f"127.0.0.1:{self.PORTS['door']}:9099"],
            "volumes": [f"{COMMON}/standin.py:/door/standin.py:ro", f"{HERE}/door.py:/door/door.py:ro", f"{self.door}:/tap"]}
        for name in self.PORTALS:
            services[name] = {
                "image": self.images["portal-api"], "init": True, "ports": [f"127.0.0.1:{self.PORTS[name]}:8080"],
                "environment": self.portal_env(name), "networks": {"default": {"aliases": ["portals"]}},
                "volumes": [{"type": "bind", "source": f"{self.work}/pass/key", "target": "/pass/key", "read_only": True}]}
        # where the chart's backup and restore are run (restored.py)
        services["jobs"] = {"image": "postgres:16-alpine", "init": True, "entrypoint": ["sleep", "infinity"],
                            "volumes": [f"{self.work}/backups:/backups"]}
        if self.page:
            services[WEB] = {"image": self.images[WEB], "init": True, "environment": {"PUBLIC_ORIGIN": self.ADDRESS}}
            services["front"] = {"image": "nginxinc/nginx-unprivileged:1.27-alpine", "init": True,
                                 "ports": [f"127.0.0.1:{self.PORTS['front']}:8080"],
                                 "volumes": [f"{HERE}/front.conf:/etc/nginx/conf.d/default.conf:ro"]}
        return {"name": self.PROJECT, "services": services}

    def start(self):
        """The common containers, the platform's databases, and the key portal-api's passes are signed with."""
        for folder in (self.media / "media", self.door, self.work / "pass", self.work / "backups"):
            folder.mkdir(parents=True, exist_ok=True)
        run("openssl", "ecparam", "-name", "prime256v1", "-genkey", "-noout", "-out", self.work / "pass" / "key")
        (self.work / "pass" / "key").chmod(0o644)  # portal-api runs as a user of its image's
        self.out.mkdir(exist_ok=True)
        self.door.chmod(0o777)
        super().start()
        for database in self.DATABASES:
            if database != "katalog":  # made with the server
                self.sql(f"CREATE DATABASE {database}")
        there = {row[0] for row in self.sql("SELECT datname FROM pg_database")}
        if not set(self.DATABASES) <= there:
            raise Stopped(f"the platform's databases were not all made: {sorted(there)}")

    def exchanges(self):
        """What went through the door, in order."""
        file = self.door / "exchanges.jsonl"
        if not file.exists():
            return []
        return [json.loads(line) for line in file.read_text().splitlines() if line.endswith("}")]

"""The services an automation goes through, as containers, on what every stand has (../common/containers.py):
portal-api, katalog-manager and the analyzer, with the door of door.py between portal-api and the catalog."""

import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "common"))

from containers import COMMON, ISSUER, Containers, Stopped, run, say  # noqa: E402

SERVICES = ("portal-api", "katalog-manager", "analyzer")
# where a service is built from, where that is not the repository of its own name: (repository, folder)
BUILT_FROM = {"portal-api": ("zaentrum-portal", "server")}
MEDIA = "/var/lib/katalog"  # where katalog-manager and the analyzer have the one storage


class Stand(Containers):
    PROJECT = "automations"
    TOOLS = "analyzer"
    PORTS = {"katalog-manager": 18081, "standin": 18085, "portal-api": 18087}
    # two admins: what an automation tells is told to both, and seen by each alone
    ROLES = {"admin": "zaentrum-admin", "admin-two": "zaentrum-admin", "addon": "zaentrum-addon"}

    def __init__(self, work, images):
        super().__init__(work, images)
        self.media = work / "media"
        self.door = self.out / "door"  # what went through the door

    def portal_env(self):
        """portal-api's settings, as the platform's chart gives them, automations switched on."""
        return {
            "SERVER_PORT": "8080", "PG_URL": f"postgres://zaentrum:{self.password}@postgres:5432/portal?sslmode=disable",
            "OIDC_ISSUER": ISSUER, "PORTAL_ADMIN_ROLE": "zaentrum-admin", "PORTAL_ADMIN_CLIENTS": "admin,admin-two",
            "PORTAL_KATALOG_MANAGER_URL": "http://door:9106", "PORTAL_KATALOG_API_URL": "-",
            "PORTAL_AUTOMATIONS_ENABLED": "true", "PORTAL_PUBLIC_URL": "http://platform.test",
            "PORTAL_PASS_KEY_FILE": "/pass/key"}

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
                # whose passes it takes
                "PORTAL_API_URL": "http://portal-api:8080",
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
            "volumes": [f"{COMMON}/standin.py:/door/standin.py:ro", f"{HERE}/door.py:/door/door.py:ro", f"{self.door}:/tap"]}
        services["portal-api"] = {
            "image": self.images["portal-api"], "init": True, "ports": [f"127.0.0.1:{self.PORTS['portal-api']}:8080"],
            "environment": self.portal_env(),
            "volumes": [{"type": "bind", "source": f"{self.work}/pass/key", "target": "/pass/key", "read_only": True}]}
        return {"name": self.PROJECT, "services": services}

    def start(self):
        """The common containers, the portal's own database, and the key its passes are signed with."""
        for folder in (self.media / "media", self.door, self.work / "pass"):
            folder.mkdir(parents=True, exist_ok=True)
        run("openssl", "ecparam", "-name", "prime256v1", "-genkey", "-noout", "-out", self.work / "pass" / "key")
        (self.work / "pass" / "key").chmod(0o644)  # portal-api runs as a user of its image's
        self.out.mkdir(exist_ok=True)
        self.door.chmod(0o777)
        super().start()
        self.sql("CREATE DATABASE portal")
        if not self.sql("SELECT 1 FROM pg_database WHERE datname = 'portal'"):
            raise Stopped("the portal's database was not made")

    def exchanges(self):
        """What went through the door, in order."""
        file = self.door / "exchanges.jsonl"
        if not file.exists():
            return []
        return [json.loads(line) for line in file.read_text().splitlines() if line.endswith("}")]

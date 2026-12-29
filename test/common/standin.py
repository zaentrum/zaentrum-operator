"""What stands beside the platform's services in the test of the places (README.md).

One process, the standard library alone:

- the sign-in, on :9000: an issuer with its keys, the client-credentials grant
  the workers use, the authorization code with PKCE and the refresh token a page
  in a browser asks for (one person, an admin, with no form), and /mint, which
  gives the test a token of any client and role;
- the film database, on :443 with the test's own certificate: it knows no title,
  so every title keeps the name it came with and goes on;
- a door in front of the catalog for each of its callers (DOORS): what goes
  through is passed on as it is and written down, a line of JSON each, to
  /tap/exchanges.jsonl.
"""

import base64
import hashlib
import http.client
import json
import os
import random
import secrets
import ssl
import threading
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ISSUER = "http://standin:9000/realm"
AUDIENCE = ["katalog", "chino"]

# port: (who calls through it, where it leads)
DOORS = {
    9101: ("analyzer", "katalog-manager:8080"),
    9102: ("transcoder", "katalog-manager:8080"),
    9103: ("packager", "katalog-manager:8080"),
    9104: ("chino-stream", "katalog-api:8080"),
    9105: ("chino-stream", "live-worker:8090"),
}
KEPT = 400_000  # characters of a body that are written down


# ---- the key: RS256 with the standard library alone


def probably_prime(n):
    if n % 2 == 0:
        return False
    d, s = n - 1, 0
    while d % 2 == 0:
        d, s = d // 2, s + 1
    for _ in range(24):
        x = pow(random.randrange(2, n - 1), d, n)
        if x in (1, n - 1):
            continue
        for _ in range(s - 1):
            x = x * x % n
            if x == n - 1:
                break
        else:
            return False
    return True


def prime(bits):
    while True:
        n = random.getrandbits(bits) | 1 | 3 << (bits - 2)
        if n % 65537 != 1 and probably_prime(n):
            return n


P, Q = prime(1024), prime(1024)
N, E = P * Q, 65537
D = pow(E, -1, (P - 1) * (Q - 1))
SHA256 = bytes.fromhex("3031300d060960864801650304020105000420")


def b64(raw):
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def token(client, roles):
    now = int(time.time())
    return signed({"iss": ISSUER, "sub": client, "azp": client, "aud": AUDIENCE, "iat": now, "exp": now + 4 * 3600,
                   "preferred_username": client, "realm_access": {"roles": roles}})


def signed(claims):
    head = {"alg": "RS256", "typ": "JWT", "kid": "places"}
    said = b64(json.dumps(head).encode()) + "." + b64(json.dumps(claims).encode())
    size = (N.bit_length() + 7) // 8
    digest = SHA256 + hashlib.sha256(said.encode()).digest()
    block = b"\x00\x01" + b"\xff" * (size - len(digest) - 3) + b"\x00" + digest
    return said + "." + b64(pow(int.from_bytes(block, "big"), D, N).to_bytes(size, "big"))


# ---- a person's sign-in, in a browser
#
# The browser asks through a front door, which says by the header PUBLIC under which address the browser has the
# sign-in: the endpoints are then named there. There is no form: whoever asks is the one person, an admin.

PUBLIC = "X-Public-Realm"
PERSON, PERSON_ROLES = "admin", ["zaentrum-admin"]
PERSON_SECONDS = 120  # how long an access token holds: a page that stays open has to renew it
codes = {}  # code: what its sign-in was asked with
sessions = {}  # refresh token: (client, when signed in)


def person_tokens(client, since, nonce=""):
    now, refresh = int(time.time()), secrets.token_urlsafe(32)
    sessions[refresh] = (client, since)
    who = {"iss": ISSUER, "sub": PERSON, "azp": client, "preferred_username": PERSON, "auth_time": since, "iat": now,
           "exp": now + PERSON_SECONDS}
    return {"access_token": signed(who | {"aud": AUDIENCE, "realm_access": {"roles": PERSON_ROLES}}),
            "id_token": signed(who | {"aud": client} | ({"nonce": nonce} if nonce else {})),
            "refresh_token": refresh, "token_type": "Bearer", "expires_in": PERSON_SECONDS,
            "scope": "openid profile email"}


# ---- the servers


class Quiet(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def body(self):
        return self.rfile.read(int(self.headers.get("Content-Length") or 0))

    def answer(self, status, value):
        raw = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


class SignIn(Quiet):
    def do_GET(self):
        url = urllib.parse.urlsplit(self.path)
        if url.path == "/realm/.well-known/openid-configuration":
            at = self.headers.get(PUBLIC) or ISSUER
            self.answer(200, {"issuer": ISSUER, "jwks_uri": at + "/keys", "token_endpoint": at + "/token",
                              "authorization_endpoint": at + "/auth", "response_types_supported": ["code"],
                              "subject_types_supported": ["public"], "id_token_signing_alg_values_supported": ["RS256"]})
        elif url.path == "/realm/auth":
            self.sign_in(urllib.parse.parse_qs(url.query))
        elif url.path == "/realm/keys":
            size = (N.bit_length() + 7) // 8
            self.answer(200, {"keys": [{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "places",
                                        "n": b64(N.to_bytes(size, "big")), "e": b64(E.to_bytes(3, "big"))}]})
        elif url.path == "/mint":
            q = urllib.parse.parse_qs(url.query)
            self.answer(200, {"token": token(q["client"][0], [r for r in q.get("roles", [""])[0].split(",") if r])})
        else:
            self.answer(404, {"error": "not found"})

    def sign_in(self, asked):
        """Sends the browser back at once with a code, as a sign-in service does where the person is signed in."""
        one = lambda name: asked.get(name, [""])[0]
        if one("response_type") != "code" or one("code_challenge_method") != "S256" or not (
                one("code_challenge") and one("redirect_uri") and one("client_id")):
            return self.answer(400, {"error": "invalid_request"})
        code = secrets.token_urlsafe(32)
        codes[code] = {name: one(name) for name in ("client_id", "redirect_uri", "code_challenge", "nonce")}
        self.send_response(302)
        self.send_header("Location", one("redirect_uri") + "?" + urllib.parse.urlencode({"code": code, "state": one("state")}))
        self.send_header("Content-Length", "0")
        self.end_headers()

    def person(self, grant, form):
        """The tokens of the person, for a code with its proof or for a refresh token."""
        one = lambda name: form.get(name, [""])[0]
        if grant == "authorization_code":
            asked = codes.pop(one("code"), None)  # a code is good once
            proof = b64(hashlib.sha256(one("code_verifier").encode()).digest())
            if not asked or proof != asked["code_challenge"] or any(one(n) != asked[n] for n in ("client_id", "redirect_uri")):
                return self.answer(400, {"error": "invalid_grant"})
            tokens = person_tokens(asked["client_id"], int(time.time()), asked["nonce"])
        else:
            held = sessions.get(one("refresh_token"))
            if not held or one("client_id") != held[0]:
                return self.answer(400, {"error": "invalid_grant"})
            tokens = person_tokens(*held)
        print(f"standin: tokens for {grant}", flush=True)
        self.answer(200, tokens)

    def do_POST(self):
        form = urllib.parse.parse_qs(self.body().decode())
        grant = form.get("grant_type", [""])[0]
        if grant in ("authorization_code", "refresh_token"):
            return self.person(grant, form)
        client = form.get("client_id", [""])[0]
        basic = self.headers.get("Authorization", "")
        if basic.startswith("Basic "):
            client = urllib.parse.unquote(base64.b64decode(basic[6:]).decode().split(":")[0])
        self.answer(200, {"access_token": token(client, []), "token_type": "Bearer", "expires_in": 3600})


class FilmDatabase(Quiet):
    def do_GET(self):
        path = urllib.parse.urlsplit(self.path).path
        if path == "/3/authentication":
            self.answer(200, {"success": True})
        elif "/search/" in path or path.endswith("/changes"):
            self.answer(200, {"page": 1, "results": [], "total_pages": 1, "total_results": 0})
        else:
            self.answer(404, {"success": False, "status_code": 34, "status_message": "Not found."})


written = threading.Lock()


def door(caller, target, gate=None, rewrite=None):
    """gate(phase, caller, request, body) may hold a request: "before" it is passed on, and "after" the answer came,
    before it is given back. Where it answers False the request is dropped there, and the caller gets nothing.
    rewrite(request, headers, answer) may give the caller another answer than the one written down."""
    class Door(Quiet):
        def through(self):
            sent = self.body()
            if gate and not gate("before", caller, self, sent):
                self.close_connection = True
                return
            headers = {k: v for k, v in self.headers.items() if k.lower() not in ("host", "connection")}
            host, port = target.split(":")
            conn = http.client.HTTPConnection(host, int(port), timeout=900)
            try:
                conn.request(self.command, self.path, body=sent or None, headers=headers)
                got = conn.getresponse()
                raw, status, heads = got.read(), got.status, got.getheaders()
            except OSError as e:
                raw, status, heads = json.dumps({"error": f"{target}: {e}"}).encode(), 502, [("Content-Type", "application/json")]
            finally:
                conn.close()
            note(caller, target, self, sent, status, heads, raw)
            if gate and not gate("after", caller, self, sent):
                self.close_connection = True
                return
            if rewrite:
                heads, raw = rewrite(self, heads, raw)
            self.send_response(status)
            for k, v in heads:
                if k.lower() not in ("transfer-encoding", "connection", "content-length", "date", "server"):
                    self.send_header(k, v)
            if status not in (204, 304):
                self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(raw)

        do_GET = do_POST = do_PUT = do_DELETE = do_HEAD = do_PATCH = through

    return Door


def text(headers, raw):
    kind = next((v for k, v in headers if k.lower() == "content-type"), "")
    if "json" in kind or kind.startswith("text/"):
        return raw.decode("utf-8", "replace")[:KEPT]
    return f"({len(raw)} bytes, {kind or 'no type'})" if raw else ""


def note(caller, target, req, sent, status, heads, raw):
    said = {k: v for k, v in req.headers.items() if k.lower() != "authorization"}
    line = {"at": round(time.time(), 3), "from": caller, "to": target.split(":")[0], "method": req.command, "path": req.path,
            "headers": said, "body": text(list(req.headers.items()), sent), "status": status,
            "answerHeaders": dict(heads), "answer": text(heads, raw)}
    with written, open("/tap/exchanges.jsonl", "a", encoding="utf-8") as f:
        f.write(json.dumps(line) + "\n")


def serve(port, handler, tls=None):
    server = ThreadingHTTPServer(("0.0.0.0", port), handler)
    server.daemon_threads = True
    if tls:
        server.socket = tls.wrap_socket(server.socket, server_side=True)
    threading.Thread(target=server.serve_forever, daemon=True).start()


if __name__ == "__main__":
    os.umask(0)
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain("/standin/tls.crt", "/standin/tls.key")
    serve(443, FilmDatabase, tls)
    for at, (who, where) in DOORS.items():
        serve(at, door(who, where))
    serve(9000, SignIn)
    print("standin: up", flush=True)
    threading.Event().wait()

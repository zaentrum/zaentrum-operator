"""The platform's services together, each with two storages at places of its own (L.C42; README.md).

    python3 places.py <scenario> --work <folder> [--set <service>=<version> ...]

<folder>/media and <folder>/fast are the two storages, each a file system of its own.
"""

import argparse
import colorsys
import concurrent.futures
import json
import os
import pathlib
import re
import shutil
import sys
import time
import traceback
import urllib.parse

from stack import APART, HERE, SERVICES, USUAL, VOLUMES, WORKERS, Stack, Stopped, resolve, say

ID = r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
FAST_CLIENT = "hvc:2160,avc:2160,aac"  # an app that decodes a package's HEVC


class Title:
    def __init__(self, n, key, storage, codec="h264"):
        self.n, self.key, self.storage, self.codec = n, key, storage, codec
        self.colour = tuple(round(c * 255) for c in colorsys.hsv_to_rgb((n * 5 % 13) / 13, 0.85, 0.75))
        self.name = f"Places Film {n:02d}"
        self.year = 2000 + n
        self.id = None
        self.arrived = None  # its file on the host, where it was put

    def __str__(self):
        return f"{self.key} ({self.codec}, {self.storage})"


class Test:
    def __init__(self, stack):
        self.s = stack
        self.titles = []
        self.faults = []
        self.held = 0
        self.notes = []  # what a reader of a run that passed has to know
        self.kept = set()  # the files of extras, which stay in the work folder as long as their title does
        self.storages = True  # whether the catalog knows several storages

    # ---- what holds and what does not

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

    # ---- films

    def film(self, title, better=False):
        """A film with a colour of its own, two languages and a subtitle that names it."""
        file = self.s.work / "films" / f"{title.key}{'-better' if better else ''}.mkv"
        colour = title.colour if not better else tuple(255 - c for c in title.colour)
        length = 24 + title.n % 7
        words = f"{title.key}{' better' if better else ''}"
        cues = "".join(f"{i}\n00:00:{i * 4 - 3:02d},000 --> 00:00:{i * 4 - 1:02d},500\n{words} line {i}\n\n" for i in range(1, 6))
        file.with_suffix(".srt").write_text(cues)
        size = "1280x720" if better else "640x360"
        encode = {"h264": ["-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-b:v", "900k", "-g", "48"],
                  "hevc10": ["-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le", "-b:v", "900k",
                             "-x265-params", "log-level=error:keyint=48:min-keyint=48:open-gop=0"]}[title.codec]
        code, _, err = self.s.ffmpeg(
            "-y", "-f", "lavfi", "-i", "color=c=0x%02x%02x%02x:s=640x360:r=24:d=%d" % (*colour, length),
            "-f", "lavfi", "-i", f"sine=f={300 + 20 * title.n}:d={length}", "-f", "lavfi", "-i", f"sine=f=900:d={length}",
            "-i", f"/films/{file.stem}.srt", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-map", "3:s",
            # a pattern that moves, round the colour's own brightness: a picture that stands still says nothing of its
            # fields, and an original of which that isn't known is never retired
            "-vf", "geq=lum='lum(X,Y)+24*sin((X+3*N)/7)*sin((Y+2*N)/5)':cb='cb(X,Y)':cr='cr(X,Y)',"
                   f"scale={size.replace('x', ':')},noise=alls=4:allf=t", *encode, "-c:a", "aac", "-ac", "2", "-b:a", "128k", "-c:s", "srt",
            "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=deu", "-metadata:s:s:0", "language=eng",
            f"/films/{file.name}")
        if code:
            raise Stopped(f"no film {file.name}: {err}")
        return file

    # ---- places

    def host(self, path):
        """A path of katalog-manager's, or a file's name, as the test finds it."""
        volume, sep, rest = path.partition(":/")
        if sep and volume in VOLUMES:
            return self.s.disk(volume) / rest
        for v in reversed(VOLUMES):
            top = self.s.place("katalog-manager", v)
            if path == top or path.startswith(top + "/"):
                return self.s.disk(v) / path[len(top):].lstrip("/")
        raise Stopped(f"{path!r} lies on no storage of katalog-manager")

    def full(self, volume, rest):
        return f"{self.s.place('katalog-manager', volume)}/{rest}"

    def put(self, film, folder, name):
        """The file as something else would bring it: written under another name, then renamed."""
        to = self.host(folder) / name
        part = to.with_name("." + name + ".part")
        shutil.copyfile(film, part)
        part.rename(to)
        return to

    def room(self, use, film, named=False, **what):
        size = film.stat().st_size
        if not self.storages:
            return self.full("media", ".work/incoming")
        kinds = {"kind": "PlaceKind", "itemId": "ID"}
        args = "".join(f", ${k}: {kinds[k]}" for k in what)
        given = "".join(f", {k}: ${k}" for k in what)
        got = self.s.ask(f"mutation($bytes: Float!{args}) {{ takePlace(use: {use}, bytes: $bytes{given}) "
                         "{ id storage folder waits } }", token="places-addon", names=named, bytes=size, **what)["takePlace"]
        if not got["folder"]:
            raise Stopped(f"takePlace answers no folder: {got}")
        return got["folder"]

    def new_titles_go_to(self, storage):
        if self.storages:
            self.s.ask("mutation($n: String!) { updateStorage(name: $n, newTitles: true) { name } }", n=storage)

    # ---- arrivals

    def hand_over(self, title, named):
        """takePlace, the file, POST /api/ingest: with the file's name, or with its full path in katalog-manager."""
        film = self.film(title)
        self.new_titles_go_to(title.storage)
        folder = self.room("NEW", film, named, kind="MOVIE")
        want = (f"{title.storage}:/" if named else self.s.place("katalog-manager", title.storage) + "/") + ".work/incoming"
        self.holds(f"{title}: takePlace answers its storage's arrivals" + (" by name" if named else ""), folder == want,
                   {"folder": folder, "want": want})
        name = f"{title.name} ({title.year}).mkv"
        title.arrived = self.put(film, folder, name)
        status, _, got = self.s.http("POST", "katalog-manager", "/api/ingest", {
            "path": f"{folder}/{name}", "type": "movie", "title": title.name, "year": title.year}, "places-addon")
        if status not in (200, 201) or not isinstance(got, dict) or not got.get("itemId"):
            raise Stopped(f"POST /api/ingest of {folder}/{name}: {status} {got}")
        title.id = got["itemId"]
        self.titles.append(title)
        say(f"  {title} is {title.id}")

    def scan(self, *titles):
        """Files of one name, one in each storage's arrivals, found by a scan."""
        name = f"{titles[0].name} ({titles[0].year}).mkv"
        for t in titles:
            t.arrived = self.put(self.film(t), self.full(t.storage, ".work/incoming"), name)
        self.s.ask("mutation { triggerScan { id } }")

        def found():
            for t in titles:
                got = self.s.sql("SELECT item_id FROM com_nalet_katalog_playbackassets WHERE path = "
                                 f"'{self.full(t.storage, '.work/incoming/' + name)}'")
                t.id = got[0][0] if got else t.id
            return all(t.id for t in titles)

        try:
            self.s.wait("the scan makes a title of each file", found, 150)
        finally:
            jobs = self.s.ask("{ scanJobs(limit: 6) { id status trigger filesSeen itemsInserted errorMessage "
                              "report { kind path reason } } }")["scanJobs"]
            say(f"  scans: {json.dumps(jobs)}")
            self.titles += [t for t in titles if t.id]
        self.holds("files of one name on two storages are two titles", len({t.id for t in titles}) == len(titles),
                   [t.id for t in titles])

    # ---- how a title is

    def item(self, title):
        more = "storage library { dir versions { id state dir } sources { id state filename arrivalPath hold error } }"
        return self.s.ask("query($id: ID!) { item(id: $id) { id title " + (more if self.storages else more[8:]) +
                          " overallStatus { overallStatus } assets { path isPrimary kind missingSince } "
                          "processingSteps { step status attempts failures details error lastError } subtitles { id format lang } } }",
                          id=title.id)["item"]

    def packaged(self, *titles, timeout=600):
        """Waits until every title is complete, and says of each step that failed on the way."""
        left, last = list(titles), {}

        def look():
            for t in list(left):
                item = self.item(t)
                last[t.key] = {s["step"]: [s["status"], s["details"], s["error"] or s["lastError"]] for s in item["processingSteps"]}
                if item["overallStatus"]["overallStatus"] == "complete" and any(
                        s["step"] == "package" and s["status"] == "done" for s in item["processingSteps"]):
                    left.remove(t)
                    failed = [s for s in item["processingSteps"] if s["failures"] or s["lastError"] or s["error"]]
                    self.holds(f"{t}: complete, no step failed on the way", not failed, failed)
            return not left

        try:
            self.s.wait("the titles are packaged", look, timeout, 3)
        except Stopped as e:
            for t in left:
                self.holds(f"{t}: is packaged", False, f"{e}: {json.dumps(last.get(t.key))}")
        return [t for t in titles if t not in left]

    # ---- playing

    def seen(self, media):
        """The mean colour of the first picture."""
        code, raw, err = self.s.ffmpeg("-i", f"/out/{media.name}", "-map", "0:v:0", "-frames:v", "1", "-vf",
                                       "scale=1:1:flags=area", "-pix_fmt", "rgb24", "-f", "rawvideo", "-")
        return tuple(raw[:3]) if code == 0 and len(raw) >= 3 else err or "no picture"

    def whose(self, colour):
        def far(c):
            return sum((a - b) ** 2 for a, b in zip(c, colour))
        known = {t.key: t.colour for t in self.titles} | {t.key + " better": tuple(255 - c for c in t.colour)
                                                         for t in self.titles if getattr(t, "better", False)}
        return min(known, key=lambda k: far(known[k]))

    def fetch(self, path, timeout=90):
        """A player's request: one that is told to come again does."""
        end = time.time() + timeout
        while True:
            status, head, got = self.s.http("GET", "chino-stream", path, token="viewer")
            if status not in (503, 504, 502, 0) or time.time() > end:
                return status, head, got
            time.sleep(2)

    def first_segment(self, base, query):
        """(the first segment of a master's first rung with its init and the playlist's address, or why not)"""
        at = f"{base}/master.m3u8?{urllib.parse.urlencode(query)}"
        status, _, got = self.fetch(at)
        if status != 200:
            return None, f"{at}: {status} {got!r:.400}"
        lines = got.decode().splitlines()
        rungs = [lines[i + 1] for i, line in enumerate(lines) if line.startswith("#EXT-X-STREAM-INF")]
        sounds = re.findall(r'#EXT-X-MEDIA:TYPE=AUDIO.*?URI="([^"]+)"', "\n".join(lines))
        parts = []
        for uri in rungs[:1] + sounds[:1]:
            at2 = urllib.parse.urljoin(at, uri)
            status, _, got = self.fetch(at2)
            if status != 200:
                return None, f"{at2}: {status} {got!r:.400}"
            text = got.decode()
            start = re.search(r'#EXT-X-MAP:URI="([^"]+)"', text)
            first = next((line for line in text.splitlines() if line and not line.startswith("#")), None)
            raw = b""
            for piece in ([start.group(1)] if start else []) + [first]:
                at3 = urllib.parse.urljoin(at2, piece)
                status, _, got = self.fetch(at3)
                if status != 200 or not isinstance(got, bytes) or not got:
                    return None, f"{at3}: {status} {got!r:.400}"
                raw += got
            parts.append(raw)
        return (parts, at) if parts else (None, f"{at} names no rung: {lines}")

    def plays(self, title, what, base=None, better=False, colour=True, **query):
        query = {"caps": FAST_CLIENT} | query
        parts, why = self.first_segment(base or f"/api/play/{title.id}", query)
        if not self.holds(f"{title}: {what}: the first segment is served", parts, why):
            return False
        file = self.s.out / f"segment-{title.key}-{re.sub(r'[^a-z0-9]+', '-', what)}.mp4"
        file.write_bytes(parts[0])
        picture = self.seen(file)
        if not self.holds(f"{title}: {what}: its picture decodes", isinstance(picture, tuple), picture):
            return False
        ok = True
        if colour:
            want = title.key + (" better" if better else "")
            ok = self.holds(f"{title}: {what}: it is this title's picture", self.whose(picture) == want,
                            f"a picture of colour {picture} is of {self.whose(picture)}")
        file.unlink()
        if len(parts) > 1:
            sound = file.with_suffix(".m4a")
            sound.write_bytes(parts[1])
            code, _, err = self.s.ffmpeg("-i", f"/out/{sound.name}", "-f", "null", "-")
            ok = self.holds(f"{title}: {what}: its sound decodes", code == 0, err) and ok
            sound.unlink()
        return ok

    def says(self, title, what, path, better=False):
        """A subtitle that names its title."""
        status, _, got = self.fetch(path)
        want = f"{title.key}{' better' if better else ''} line 1"
        self.holds(f"{title}: {what}", status == 200 and isinstance(got, bytes) and want in got.decode("utf-8", "replace"),
                   f"{path}: {status} {got!r:.400}")

    def mode(self, title):
        status, _, got = self.s.http("GET", "chino-stream", f"/api/play/{title.id}/info?caps={FAST_CLIENT}", token="viewer")
        return got.get("mode") if status == 200 and isinstance(got, dict) else None

    def plays_live(self, title):
        """From the original, before there is a package: chino-stream's own reading and the live worker's."""
        mode = self.s.wait(f"{title} is known to playback", lambda: self.mode(title), 60)
        self.holds(f"{title}: plays live, from its original", mode != "packaged", mode)
        self.plays(title, "live, the original's own video")
        self.plays(title, "live, encoded by the live worker", caps="avc:1080,aac", q="low")
        self.says(title, "live, the original's subtitle", f"/api/play/{title.id}/subtitles/0.vtt")

    def plays_packaged(self, title, better=False):
        self.s.wait(f"{title}: playback knows of the package", lambda: self.mode(title) == "packaged", 60)
        if better:
            def new():
                got = self.s.http("GET", "chino-stream", f"/api/play/{title.id}/master.m3u8?caps={FAST_CLIENT}", token="viewer")
                served = re.findall(rf"[?&]v=({ID})", got[2].decode()) if got[0] == 200 else []
                return served and not set(served) & set(title.old)
            self.s.wait(f"{title}: playback serves the new version", new, 60)
        self.plays(title, "its package", better=better)
        self.plays(title, "its package, encoded for an app without HEVC", better=better, caps="avc:1080,aac")
        subs = self.item(title)["subtitles"]
        if self.holds(f"{title}: its package has a subtitle", subs, "the catalog lists none"):
            self.says(title, "its package's subtitle", f"/api/play/subs/{subs[0]['id']}.vtt", better)

    # ---- where files are

    def lies_right(self, title):
        """The original, the package and the records at the paths the layout gives them, on the title's storage."""
        item = self.item(title)
        folder = f"movies/{title.id[:2]}/{title.id}"
        done = [v for v in item["library"]["versions"] if v["state"] == "complete"]
        path = next((a["path"] for a in item["assets"] if a["isPrimary"] and a["kind"] != "packaged"), None) or \
            next((a["path"] for a in item["assets"] if a["isPrimary"]), None)
        want = [self.full(title.storage, f"{folder}/versions/{v['id']}/original.mkv") for v in done]
        self.holds(f"{title}: the catalog keeps its original's full path in katalog-manager", path in want, {"path": path, "want": want})
        self.holds(f"{title}: its versions' folders are on its storage",
                   done and all(v["dir"] == self.full(title.storage, f"{folder}/versions/{v['id']}") for v in done), done)
        if self.storages:
            self.holds(f"{title}: the catalog says its storage", item["storage"] == title.storage, item["storage"])
        files = self.s.tree(title.storage)
        for v in done:
            at = f"{folder}/versions/{v['id']}/"
            need = [at + n for n in ("package.json", "version.json", "checksums.sha256", ".complete", "hls/master.m3u8")]
            self.holds(f"{title}: version {v['id'][:8]} is whole on the disk", all(n in files for n in need),
                       [n for n in need if n not in files])
        self.holds(f"{title}: its original lies in its version", any(self.host(w).exists() for w in want), want)
        if title.arrived:
            self.holds(f"{title}: its arrival is gone from the arrivals", not title.arrived.exists(), str(title.arrived))

    def nothing_else(self, when):
        """Every file of both storages is one the layout knows, of a title of that storage."""
        of = {t.id: t.storage for t in self.titles if t.id}
        version = (r"original(-\d+)?\.[a-z0-9]+|version\.json|package\.json|checksums\.sha256|\.complete|"
                   r"hls/[a-z0-9./-]+|subs/[a-z0-9./-]+|trickplay/[a-z0-9./-]+")
        inside = (r"item\.json|metadata\.json|checksums\.sha256|metadata/[0-9a-f]+\.jpg|events/[^/]+/(event\.json|checksums\.sha256)|"
                  rf"sources/{ID}/(source\.json|ffprobe\.json|checksums\.sha256|subtitle-\d+[a-z0-9.-]*)|versions/{ID}/({version})|"
                  rf"extras/{ID}/(extra\.json|{version})")
        work = (r"\.storage\.json|\.work/|movies/|series/|people/|(media|packages)/|"
                r"\.work/(incoming|extras|replace|inbox|staging|trash|legacy|migration|quarantine)/|"
                r"\.work/staging/\.source-[0-9a-f-]+\.lock")
        for v in VOLUMES:
            strange = []
            for path in self.s.tree(v):
                m = re.fullmatch(rf"movies/([0-9a-f]{{2}})/({ID})/({inside})", path)
                if m and m[1] == m[2][:2] and of.get(m[2]) == v or re.fullmatch(work, path) or path in self.kept:
                    continue
                strange.append(path)
            self.holds(f"{when}: nothing on {v} that the layout does not know", not strange, "\n".join(strange[:60]))

    # ---- replacing, extras, removing

    def replace(self, title, named):
        title.better = True
        title.old = [v["id"] for v in self.item(title)["library"]["versions"]]
        film = self.film(title, better=True)
        folder = self.room("REPLACE", film, named, itemId=title.id)
        name = f"{title.name} ({title.year}) better.mkv"
        self.holds(f"{title}: takePlace has its better file go to its own storage", self.host(folder).is_relative_to(
            self.s.disk(title.storage)), folder)
        self.put(film, folder, name)
        got = self.s.ask("mutation($id: ID!, $p: String!) { replaceSource(itemId: $id, path: $p, deleteOldFile: true, ifIdle: true, "
                         "key: \"places\") { replaced oldPath path oldFileSuperseded message reencode { reencoded message } } }",
                         token="places-addon", names=named, id=title.id, p=f"{folder}/{name}")["replaceSource"]
        say(f"  {json.dumps(got)}")
        self.holds(f"{title}: replaceSource gives it the better file", got["replaced"] and got["oldFileSuperseded"], got)
        self.packaged(title)
        title.arrived = None

    def extra(self, title, named):
        t = Title(title.n + 6, title.key + "-extra", title.storage)
        film = self.film(t)
        folder = self.room("EXTRA", film, named, itemId=title.id)
        file = self.put(film, folder, f"{t.key}.mkv")
        self.kept.add(str(file.relative_to(self.s.disk(title.storage))))
        status, _, got = self.s.http("POST", "katalog-manager", "/api/extras", {
            "itemId": title.id, "path": f"{folder}/{file.name}", "kind": "trailer", "title": "Trailer"}, "places-addon")
        if status != 201:
            raise Stopped(f"POST /api/extras of {folder}/{file.name}: {status} {got}")
        t.id = got["extraId"]
        return t

    def extra_plays(self, title, extra, timeout=600):
        def state():
            got = self.s.ask("query($id: ID!) { extra(id: $id) { state error failures packagePath sourcePath } }", id=extra.id)["extra"]
            return got if got["state"] in ("ready", "failed") else None
        got = self.s.wait(f"{extra} is packaged", state, timeout, 3)
        self.holds(f"{extra}: ready, no run failed", got["state"] == "ready" and not got["failures"], got)
        want = self.full(title.storage, f"movies/{title.id[:2]}/{title.id}/extras/{extra.id}")
        self.holds(f"{extra}: its package is in its title's folder", got["packagePath"] == want, got)
        self.titles.append(extra)
        try:
            self.plays(extra, "an extra's package", base=f"/api/play/{title.id}/extras/{extra.id}")
        finally:
            self.titles.remove(extra)

    def remove(self, *titles):
        for t in titles:
            got, error = self.s.gql("mutation($id: ID!) { deleteItem(id: $id, deleteFiles: true, deletePackages: true, reason: \"places\") "
                                    "{ deleted filesRemoved packagesRemoved errors } }", id=t.id)
            self.holds(f"{t}: is removed", not error and got["deleteItem"]["deleted"] and not got["deleteItem"]["errors"], error or got)
            left = [p for v in VOLUMES for p in self.s.tree(v) if t.id in p]
            self.holds(f"{t}: nothing of it is left on a storage", not left, "\n".join(left[:40]))

            def gone():
                return self.s.http("GET", "chino-stream", f"/api/play/{t.id}/master.m3u8?caps={FAST_CLIENT}",
                                   token="viewer")[0] == 404
            try:
                self.s.wait("playback", gone, 60)
                self.holds(f"{t}: playback does not find it any more", True)
            except Stopped as e:
                self.holds(f"{t}: playback does not find it any more", False, str(e))

    # ---- the storages

    def setting(self, key, value):
        self.s.ask("mutation($k: String!, $v: String!) { createSetting(key: $k, valueText: $v) { id } }", k=key, v=value)

    def begin(self, *not_yet, without=None):
        """The containers up, the layout v2, and fast made a storage beside media."""
        self.s.without = without or {}
        self.s.start()
        self.s.up("katalog-manager")
        self.s.ready("katalog-manager")
        for key, value in {"library.layout": "v2", "scan.settle": "0s", "library.superseded.delay": "0", "library.trash.grace": "0",
                           "library.replace.clients": "places-addon"}.items():
            self.setting(key, value)
        self.s.again("katalog-manager")  # its start makes the folders of the layout
        self.s.ready("katalog-manager")
        self.s.wait("the arrivals are made", (self.s.disk("media") / ".work" / "incoming").is_dir, 60)
        if self.storages:
            got = self.s.ask("mutation { addStorage(volume: \"fast\") { name state newTitles } }")["addStorage"]
            say(f"  {got}")
            for v in VOLUMES:
                self.holds(f"{v} has its mark", (self.s.disk(v) / ".storage.json").is_file(), "no .storage.json")
            self.s.wait("both storages are connected", lambda: self.states() == ["CONNECTED"] * 2, 60)
            kept = sorted(self.s.sql("SELECT name, place FROM com_nalet_katalog_volumes"))
            want = sorted([v, self.s.place("katalog-manager", v)] for v in VOLUMES)
            self.holds("the catalog keeps katalog-manager's places", kept == want, kept)
        rest = [n for n in SERVICES if n != "katalog-manager" and n not in not_yet]
        self.s.up(*rest)
        for n in rest:
            self.s.ready(n)

    def states(self):
        return [s["state"] for s in self.s.ask("{ storages { name state } }")["storages"]]

    # ---- what holds of everything, at the end

    def ends(self):
        self.s.keep()
        for name in SERVICES:
            self.s.keep_logs(name)
        bus, rows = self.s.bus(), self.s.rows()
        own = {n: set(p) for n, p in self.s.places.items()}
        every = set().union(*own.values())
        apart = self.s.places is APART

        def places_in(text, places):
            return sorted(p for p in places if re.search(re.escape(p) + r"(?![A-Za-z0-9_-])", text))

        if apart:
            manager = own["katalog-manager"]
            self.holds("the bus names no service's place", not places_in(bus, every), places_in(bus, every))
            strange = [line for line in rows.splitlines() if places_in(line, every - manager)]
            self.holds("the catalog's records hold no other service's place", not strange, "\n".join(strange[:10]))
            named = [line for line in rows.splitlines() if re.search(r"'(media|fast):/", line)]
            self.holds("the catalog's records hold full paths, no names", not named, "\n".join(named[:10]))
            for name in SERVICES:
                log = self.s.out / f"log-{name}.txt"
                strange = [line for line in log.read_text().splitlines() if places_in(line, every - own.get(name, set()))]
                self.holds(f"{name}'s log has no other service's place", not strange, "\n".join(strange[:10]))
            talk = [json.loads(line) for line in (self.s.out / "exchanges.jsonl").read_text().splitlines()]
            for who in sorted({e["from"] for e in talk}):
                mine = [e for e in talk if e["from"] == who]
                strange = [f"{e['method']} {e['path']} -> {e['to']} {e['status']}: {places_in(e['path'] + e['body'] + e['answer'], every)} "
                           f"in {(e['body'] + ' => ' + e['answer'])[:600]}" for e in mine
                           if places_in(e["path"] + e["body"] + e["answer"], every)]
                named = sum(bool(re.search(r'"(media|fast):/', e["body"] + e["answer"])) for e in mine)
                self.holds(f"{who} and who it asks name files by storage and path alone ({len(mine)} requests, {named} with names)",
                           not strange and named, "\n".join(strange[:8]) or "no request had a name")
        told = [f"{path}: {status} {text[:300]}" for path, status, text in self.s.heard
                if places_in(text, every) or re.search(r"\b(media|fast):/|\.work/|versions/", text)]
        self.holds(f"an app is told no place, no storage and no file ({len(self.s.heard)} answers)", not told, "\n".join(told[:10]))
        for name in SERVICES:
            mounts = self.s.places.get(name, ())
            fine = [r"/tmp(/.*)?", r"/var/cache/katalog-hls", r"/(root|app)/\.cache(/.*)?", r"/(var(/cache|/lib)?|tls\.crt|srv|mnt|etc|run)",
                    r"(/usr)?/sbin(/docker-init)?|/usr"]
            for m in mounts:
                fine += [re.escape(str(p)) for p in [pathlib.PurePosixPath(m), *pathlib.PurePosixPath(m).parents]]
            made = [p for p in self.s.changed(name) if not any(re.fullmatch(f, p) for f in fine)]
            self.holds(f"{name} wrote nothing into its own file system", not made, "\n".join(made[:20]))


# ---- the scenarios


def titles(t):
    """Every way in on both storages, live and packaged, a better file, an extra, and the removal."""
    a = [Title(1, "path-media", "media"), Title(2, "name-media", "media", "hevc10"),
         Title(3, "path-fast", "fast", "hevc10"), Title(4, "name-fast", "fast")]
    twins = [Title(5, "scan-media", "media"), Title(6, "scan-fast", "fast")]
    twins[1].name, twins[1].year = twins[0].name, twins[0].year
    t.begin("transcoder")
    for x in a:
        t.part(f"{x} is handed over", t.hand_over, x, named=x.key.startswith("name"))
    t.part("a scan finds files of one name", t.scan, *twins)
    for x in list(t.titles):
        t.part(f"{x} plays before it is packaged", t.plays_live, x)
    first = next((x for x in t.titles if x.storage == "fast"), None)
    extra = first and t.part(f"{first} gets an extra", t.extra, first, True)
    t.s.up("transcoder")
    t.s.ready("transcoder")
    done = t.part("the titles are packaged", t.packaged, *t.titles) or []
    for x in done:
        t.part(f"{x} plays its package", t.plays_packaged, x)
        t.part(f"{x} lies where the layout says", t.lies_right, x)
    if extra:
        t.part("the extra plays", t.extra_plays, first, extra)
    t.nothing_else("packaged")
    better = [x for x in done if x.key in ("path-media", "name-fast")]
    t.part("the captions of the files to be replaced are read", captions_read, t, better)
    for x in better:
        t.part(f"{x} gets a better file", t.replace, x, named=x.key.startswith("name"))
        t.part(f"{x} plays its new version", t.plays_packaged, x, better=True)
    t.part("the old files go as the settings say", old_ones, t, better)
    for x in better:
        t.part(f"{x} plays after its old file was dealt with", t.plays_packaged, x, better=True)
    t.nothing_else("replaced")
    t.part("the titles are removed", t.remove, *list(t.titles))
    t.titles = []
    t.kept = set()
    t.nothing_else("removed")


def captions_read(t, titles):
    """An original goes only once a scan of its every packet found no captions, and scans are off unless set. The analyzer
    asks for originals to read when it starts, then once an hour; and the catalog looks once an hour at a replaced
    original it had to keep, as one whose captions aren't known. So they are read before the replace."""
    t.setting("captions.scan", "on")
    t.s.again("analyzer")
    t.s.ready("analyzer")
    ids = {x.id for x in titles}

    def rows():
        return {row[0]: row[1:] for row in t.s.sql("SELECT item_id, state, coalesce(scanstate, '-'), coalesce(scanreason, '-') "
                                                   "FROM com_nalet_katalog_sourcecaptions")}

    def read():
        got = rows()
        return all(i in got and list(got[i][:2]) == ["read", "none"] for i in ids)
    try:
        t.s.wait("every packet of the originals is read", read, 300, 3)
        t.holds("the originals to be replaced are read, every packet, and have no captions", True)
    except Stopped as e:
        t.holds("the originals to be replaced are read, every packet, and have no captions", False, f"{e}: {rows()}")


# What the deletion check names, in its own words, of an original whose package's record lacks the counts of the whole
# read-through: the one reason for which a replaced original may stay (zaentrum/transcoder#12).
NOT_READ_THROUGH = "interlaced (the scan of a package of the title found progressive without its whole title read through)"


def check_names(t, source):
    """What the deletion check named last of an original, by version, as katalog-manager's log says it."""
    p = t.s.compose("logs", "--no-color", "--no-log-prefix", "katalog-manager", check=False)
    said = re.findall(rf"the deletion check of original {source} of item {ID} names, (against version .*)", p.stdout + p.stderr)
    if not said:
        return {}
    parts = re.split(rf"(?:; )?against version ({ID}): ", said[-1].strip())
    return dict(zip(parts[1::2], parts[2::2]))


def old_on_media(t, x):
    """The replaced original on media goes, its record stays; or it is kept whole, for NOT_READ_THROUGH and nothing else."""
    def old():
        return [s for s in t.item(x)["library"]["sources"] if s["state"] != "present"]

    def dealt_with():
        got = old()
        return len(got) == 1 and (got[0]["state"] == "deleted" or got[0]["state"] == "superseded" and check_names(t, got[0]["id"]))
    try:
        t.s.wait("the replaced original on media is dealt with", dealt_with, 300, 5)
    except Stopped as e:
        t.holds(f"{x}: its old original is dealt with", False, f"{e}: {old()}")
        return
    [source] = old()
    folder, files = f"movies/{x.id[:2]}/{x.id}", t.s.tree("media")
    record = f"{folder}/sources/{source['id']}/source.json"
    t.holds(f"{x}: the record of its old original is there", record in files, record)
    left = [p for p in files if p in {f"{folder}/versions/{v}/original.mkv" for v in x.old}]
    if source["state"] == "deleted":
        t.holds(f"{x}: its old original is retired, its file gone", not left, left)
        return
    t.holds(f"{x}: its old original is kept, its file there", len(left) == 1, {"source": source, "files": left})
    names = check_names(t, source["id"])
    if t.holds(f"{x}: its old original is kept only because the whole title was not read through",
               names and set(names.values()) == {NOT_READ_THROUGH}, {"source": source, "the check names": names}):
        t.notes.append("not retired: zaentrum/transcoder#12")


def old_ones(t, better):
    """media's old original goes, with no delay and no grace set; no original of a further storage goes."""
    def sources(x):
        return {s["id"]: [s["state"], s["hold"], s["error"]] for s in t.item(x)["library"]["sources"]}
    on = {x.storage: x for x in better}
    if "media" in on:
        t.part(f"the old original of {on['media']}", old_on_media, t, on["media"])
    if "fast" in on:
        got = sources(on["fast"])
        kept = [p for p in t.s.tree("fast") if on["fast"].id in p and p.endswith("/original.mkv")]
        t.holds(f"{on['fast']}: its old original stays, superseded", sorted(s[0] for s in got.values()) == ["present", "superseded"]
                and len(kept) == 2, {"sources": got, "files": kept})


def away(t):
    """One storage's mark goes away for a while: first fast's, with a title half made there, then media's."""
    t.begin()
    m, f = Title(1, "there-media", "media", "hevc10"), Title(2, "there-fast", "fast", "hevc10")
    for x in (m, f):
        t.hand_over(x, named=True)
    if len(t.packaged(m, f)) < 2:
        raise Stopped("no title to go on with")
    half = Title(3, "half-fast", "fast")
    t.s.compose("stop", "packager")
    t.hand_over(half, named=True)
    t.s.wait(f"{half} is encoded", lambda: any(s["step"] == "transcode" and s["status"] == "done"
                                               for s in t.item(half)["processingSteps"]), 300, 3)
    t.part("fast is away", gone_for_a_while, t, "fast", f, m, half)
    t.part("media is away", gone_for_a_while, t, "media", m, f, None)
    t.part("the titles are removed", t.remove, *list(t.titles))
    t.titles = []
    t.nothing_else("removed")


def gone_for_a_while(t, storage, there, other, half):
    disk = t.s.disk(storage)
    other_storage = other.storage
    meanwhile = Title(4 if storage == "fast" else 5, f"meanwhile-{other_storage}", other_storage)
    t.new_titles_go_to(other_storage)
    before = {p: s for p, s in t.s.tree(storage).items() if p != ".storage.json"}
    mark, kept = disk / ".storage.json", t.s.work / f"mark-{storage}.json"
    shutil.copyfile(mark, kept)
    mark.unlink()
    say(f"  {storage}'s mark is taken away")
    try:
        t.s.wait(f"{storage} is away", lambda: "AWAY" in t.states(), 60)
        if half:
            t.s.up("packager")
            t.s.ready("packager")
        t.part(f"a title arrives on {other_storage} meanwhile", t.hand_over, meanwhile, named=True)
        if meanwhile.id and t.packaged(meanwhile):
            t.part(f"{meanwhile} plays meanwhile", t.plays_packaged, meanwhile)
        t.part(f"{other} plays meanwhile", t.plays, other, "its package, meanwhile")
        status, _, got = t.s.http("GET", "chino-stream", f"/api/play/{there.id}/master.m3u8?caps={FAST_CLIENT}", token="viewer")
        t.holds(f"{there}: playback says it plays or that its storage is away, not that it is not there", status in (200, 503),
                f"{status} {got!r:.300}")
        scan = t.s.ask("mutation { triggerScan { id } }")["triggerScan"]["id"]
        t.s.wait("a scan ends", lambda: t.s.ask("query($i: ID!) { scanJob(id: $i) { status } }", i=scan)["scanJob"]["status"]
                 not in ("running", "RUNNING", "pending", "queued"), 180)
        marked = [a for x in t.titles for a in t.item(x)["assets"] if a["missingSince"]]
        t.holds(f"{storage} away: a scan marks no file as gone", not marked, marked)
        got, error = t.s.gql("mutation($id: ID!) { deleteItem(id: $id, deleteFiles: true, deletePackages: true) { deleted errors } }",
                             id=there.id)
        t.holds(f"{there}: its removal is refused while {storage} is away", error and error.startswith("STORAGE_AWAY"), error or got)
        got, error = t.s.gql("mutation($id: ID!) { takePlace(itemId: $id, use: REPLACE, bytes: 1000) { folder waits } }", id=there.id)
        t.holds(f"{there}: takePlace says that {storage} is away", not error and got["takePlace"]["waits"] == "STORAGE_AWAY",
                error or got)
        if half:
            def waits():
                s = next(s for s in t.item(half)["processingSteps"] if s["step"] == "package")
                return s if s["status"] in ("pending", "failed", "done") else None
            step = t.s.wait("the half-made title's step", waits, 60)
            t.holds(f"{half}: its package waits, no failure counted", step["status"] == "pending" and not step["failures"], step)
        after = {p: s for p, s in t.s.tree(storage).items() if p != ".storage.json"}
        t.holds(f"{storage} away: nothing was written there or taken away", before == after,
                {"new": sorted(set(after) - set(before))[:20], "gone": sorted(set(before) - set(after))[:20],
                 "other": [p for p in before if p in after and before[p] != after[p]][:20]})
    finally:
        shutil.copyfile(kept, mark)
        say(f"  {storage}'s mark is back")
    t.s.wait("both storages are connected", lambda: t.states() == ["CONNECTED"] * 2, 90)
    t.plays_packaged(there)
    if half:
        if t.packaged(half, timeout=900):
            t.plays_packaged(half)
    for x in t.titles:
        t.part(f"{x} lies where the layout says", t.lies_right, x)
    t.nothing_else(f"{storage} back")


def unmounted(t):
    """The transcoder without fast: its step waits, and goes on once it has it."""
    t.begin(without={"transcoder": ["fast"]})
    m, f = Title(1, "has-it-media", "media"), Title(2, "waits-fast", "fast")
    for x in (m, f):
        t.hand_over(x, named=True)
    extra = t.part("the title gets an extra", t.extra, f, True)
    t.packaged(m)
    t.plays_packaged(m)

    def step():
        return next((s for s in t.item(f)["processingSteps"] if s["step"] == "transcode"), None)
    try:
        t.s.wait("the step waits", lambda: (step() or {}).get("details"), 180, 3)
    except Stopped:
        pass
    got = step()
    t.holds(f"{f}: its encode waits for the volume", got and got["status"] == "pending" and
            got["details"] == "waits_for=not-mounted:fast", got)
    t.holds(f"{f}: no attempt and no failure is counted", got and not got["attempts"] and not got["failures"], got)
    t.part("the waiting title plays live", t.plays_live, f)
    t.s.without = {}
    t.s.again("transcoder")
    t.s.ready("transcoder")
    say("  the transcoder has fast now")
    if t.packaged(f, timeout=1000):
        t.plays_packaged(f)
        t.lies_right(f)
    if extra:
        t.part("the extra plays", t.extra_plays, f, extra, 900)
    t.part("the titles are removed", t.remove, *list(t.titles))
    t.titles = []
    t.nothing_else("removed")


def mixed(t):
    """Services of two versions, the storages at the usual places: a title on each storage the catalog knows."""
    t.storages = t.s.new_catalog
    t.begin("transcoder")
    for x in [Title(1, "mixed-media", "media")] + ([Title(2, "mixed-fast", "fast")] if t.storages else []):
        t.part(f"{x} is handed over", t.hand_over, x, named=False)
    for x in list(t.titles):
        t.part(f"{x} plays before it is packaged", t.plays_live, x)
    t.s.up("transcoder")
    t.s.ready("transcoder")
    for x in t.packaged(*t.titles) if t.titles else []:
        t.part(f"{x} plays its package", t.plays_packaged, x)
        t.part(f"{x} lies where the layout says", t.lies_right, x)
    t.nothing_else("packaged")
    t.part("the titles are removed", t.remove, *list(t.titles))
    t.titles = []
    t.nothing_else("removed")


SCENARIOS = {
    # name: (what it does, where the services have the storages, which services are of the last release)
    "titles": (titles, APART, ()),
    "away": (away, APART, ()),
    "unmounted": (unmounted, APART, ()),
    "old-workers": (mixed, None, (*WORKERS, "chino-stream", "live-worker")),
    "old-catalog": (mixed, None, ("katalog-manager", "katalog-api")),
}


def main():
    args = argparse.ArgumentParser()
    args.add_argument("scenario", choices=SCENARIOS)
    args.add_argument("--work", type=pathlib.Path, required=True)
    args.add_argument("--set", action="append", default=[], metavar="service=version")
    args = args.parse_args()
    scenario, places, released = SCENARIOS[args.scenario]
    said = json.loads((HERE / "versions.json").read_text())
    versions = dict(said["under test"])
    for one in args.set:
        name, _, version = one.partition("=")
        if name not in versions or not version:
            sys.exit(f"--set {one}: a service of {', '.join(versions)}, =, and its version")
        versions[name] = version
    versions |= {name: said["released"] for name in released}

    began, work = time.time(), args.work.resolve()
    (work / "out").mkdir(parents=True, exist_ok=True)
    images, shown = {}, {}
    with concurrent.futures.ThreadPoolExecutor(3) as pool:
        for name, (image, what) in zip(versions, pool.map(lambda n: resolve(n, versions[n], work), versions)):
            images[name], shown[name] = image, what
            say(f"{name}: {what}")
    say(f"the images are there after {time.time() - began:.0f} s")

    stack = Stack(work, images, places or dict.fromkeys(APART, USUAL))
    stack.new_catalog = "katalog-manager" not in released
    test = Test(stack)
    try:
        test.part(args.scenario, scenario, test)
        test.part("what holds of everything", test.ends)
    finally:
        stack.keep("-end")
        for name in ("standin", "kafka", "postgres"):
            stack.keep_logs(name)
        (stack.out / "containers.txt").write_text(stack.compose("ps", "-a", check=False).stdout)
        stack.down()
    lines = [f"## {args.scenario}: " + (f"{len(test.faults)} faults" if test.faults else "passed"), "",
             f"{test.held} checks held, {(time.time() - began) / 60:.0f} minutes", "",
             *(line for note in test.notes for line in (note, "")), "| Service | Version |", "|---|---|",
             *(f"| {n} | {v} |" for n, v in shown.items()), ""]
    for what, why in test.faults:
        lines += [f"**{what}**", "", "```", why[:1500], "```", ""]
    text = "\n".join(lines)
    print("\n" + text, flush=True)
    (stack.out / "result.md").write_text(text)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as f:
            f.write(text + "\n")
    sys.exit(1 if test.faults or not test.held else 0)


if __name__ == "__main__":
    main()

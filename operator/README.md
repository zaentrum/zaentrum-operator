# Zaentrum Operator

A controller-runtime operator (Operator SDK / kubebuilder layout) that
reconciles the **whole Zaentrum platform** from a single `Zaentrum` custom resource.

```
apiVersion: zaentrum.io/v1alpha1
kind: Zaentrum
metadata: { name: zaentrum, namespace: zaentrum }
spec:
  channel: stable          # stable | edge  (Stage-2 auto-update train)
  version: latest          # tag applied to every ghcr.io/zaentrum/* image
  hostname: zaentrum.localhost
  identity: { mode: bundled, clientId: chino-web, audience: chino }
  storage:  { mediaSize: 50Gi, postgres: { size: 10Gi } }
  features: { gpu: false, kafka: true }
  automations: { enabled: true } # on for a new install; left out: off
  update:   { mode: manual }   # manual | auto  (Stage-2)
```

## How it works

The platform is the Helm chart in [`platform/chart`](platform/chart) — the
chart a plain `helm install` takes — compiled into the binary (`go:embed`,
`platform/embed.go`). The operator renders it with Helm's template engine
alone, client-side: no release, no Helm apply (`internal/templates`). The CR's
spec maps onto the chart's values (`chartValues`; the keys `values.yaml`
documents), with what the operator decides each pass: the tag to run, whether
the cluster is OpenShift and serves cert-manager, where the bundled Postgres
keeps its data, whether a restore runs, whether a backup asked for holds the
backups' schedule still, the platform's certificate for the Routes.

### Reconcile

`internal/controller/zaentrum_controller.go`, every 30 seconds — every 10 while
a run is in flight or a backup asked for waits to start — and whenever the
Zaentrum, a Deployment it owns or one of the backups' Jobs changes:

1. Read the Zaentrum from the API server, not the cache: the pass starts Jobs
   from what status says about the last ones.
2. Decide what the render needs: the release channel's tag
   (`internal/updates`), OpenShift (asked once), where the bundled Postgres
   keeps its data (`database.go`), a restore in flight (`restore.go`), a
   backup asked for (`backuprequest.go`), the platform's certificate
   (`tls.go`).
3. Render the chart and split off its hooks — the verification, the realm
   Job, the database copy, the restore — which are never applied with the
   platform: the operator starts each itself, as a Job of its own, when its
   time comes.
4. Pin every `ghcr.io/zaentrum/*` image to its current digest
   (`internal/digest`), so a new push on a moving tag rolls.
5. Make the platform's Secrets that are missing, once (`secrets.go`).
6. **Server-side apply** every object as field manager `zaentrum-operator`
   with `ForceOwnership`: the operator owns exactly the fields it sets, the API
   server prunes the ones it stopped setting, and an identical apply is a
   no-op. The Zaentrum is controller owner of every namespaced object — but
   what the chart marks `helm.sh/resource-policy: keep`, the claim with the
   backups — so they go with the CR, and every object is labelled
   `zaentrum.io/platform: <the Zaentrum's name>`. Then what the operator
   applied and the render no longer carries is removed — but never what holds
   data ([below](#what-the-render-no-longer-carries)).
7. Take the restore's step, start a backup asked for, read the backups and the
   certificate, refresh `status` — `phase`, `currentVersion`, `components[]`,
   the conditions, `status.controller` — and then keep the realm in step and
   verify the platform.

**Release channels.** `spec.channel` resolves through the front door's
`releases.json` (`internal/updates`) to a tag: `stable` to the newest release,
`edge` to `latest`. With `spec.update.mode: auto` that tag is rendered. With
`manual` an install keeps the version it runs (`status.currentVersion`) and
reports the channel's tag in `status.availableUpdate`; a new install starts on
the channel's tag, and a channel on `latest` is followed in both modes. When
the document cannot be read, an install keeps what it runs; but in auto mode,
where an update is held back for its backup or applied while the version it
is from still runs, that update goes on, to the version
`status.availableUpdate` names. Digest pinning
resolves the rendered tag — the release's, or `latest` push by push — so a push
to `main` moves only installs that render `latest`.

**A backup before an update.** Before another version is applied, where
backups are on, the operator makes a backup and applies the update when it has
ended. A failed backup does not stop the update. A backup that still runs
after 30 minutes is stopped, and the update is applied once it no longer runs,
35 minutes after it was first held back at the latest; a backup that still
runs then is stopped as the update is applied, or on the first pass after
that can see it. No backup starts while a pod of one before it still runs.
This holds on the all-in-one image too, which has no updater yet that keeps a
copy of the databases.
[Below](#backups-of-the-bundled-postgres-specbackup), under *Before an
update*, is how.

### What the render no longer carries

Server-side apply owns what the operator applies, never what it stops
applying: without more, the pipeline's workers would keep running after
`features.pipeline` went off. So after every apply the operator removes each
object (`internal/controller/prune.go`) that

- is a Deployment, Service, ServiceAccount, Route, Ingress, CronJob, Role,
  RoleBinding or cert-manager Certificate (`templates.PruneKinds`),
- carries `zaentrum.io/platform` for this Zaentrum, in its namespace, and is
  controlled by it,
- and is not in the render,

and logs each. It never removes an object without the label, nor one anything
else controls — an addon's, say; nor a claim, a Secret, a ConfigMap or a Job:
`postgres-data`, `backups`, the media library's claim, Kafka's, the generated
Secrets and the runs all stay, rendered or not; nor what the chart marks
`helm.sh/resource-policy: keep`; nor the bundled Postgres's Deployment, whose
data on an emptyDir lives in its pod. A lookup the render needs that gives no
answer — OpenShift, cert-manager, the running Postgres — defers the render, so
no pass removes what the next would render again.

The `Pruned` condition names what went, and when:

| Reason | | |
|---|---|---|
| `Removed` | True | what the last removal took, kept until the next |
| `NothingToRemove` | True | nothing the operator applied is left that the render no longer carries |
| `Failed` | False | what could not be listed or removed, and why; tried again on the next pass |

Only what carries the label can go, and an operator before this one labelled
nothing: an object it applied and stopped rendering stays. Find such objects
among those the Zaentrum owns, and remove them by hand (off OpenShift, leave
out `route`):

```sh
kubectl -n zaentrum get deploy,svc,sa,route,ingress,cronjob,role,rolebinding -l '!zaentrum.io/platform' \
  -o 'custom-columns=KIND:.kind,NAME:.metadata.name,OWNER:.metadata.ownerReferences[0].kind'
```

The backups' CronJob is removed once backups are off, labelled or not. RBAC
needs nothing new: the ClusterRole holds `list` and `delete` on each of these
kinds.

### The controller reports itself (`status.controller`)

Everything above is the **platform**. `status.controller` is the **operator**:

```yaml
status:
  controller:
    image:           ghcr.io/zaentrum/operator:sha-a3d32ba…   # as the pod spec writes it
    version:         sha-a3d32ba…      # the tag, else a 12-char short digest, else "unknown"
    source:          manifest          # olm | manifest | appliance | unknown
    availableUpdate: ""                # a newer version on the channel; "" when none/unknown
    observedAt:      2026-09-22T08:14:03Z
```

Reported, never acted on. Replacing a control plane is a cluster-admin / OLM /
GitOps job, and an operator that can upgrade itself mid-reconcile is a failure
mode, not a feature — Flux, Argo CD, cert-manager and every OLM-managed
operator draw the line in the same place. What the product owes its operator is
the *fact*, so "which operator is this cluster running, and is it current?"
stops being a question only `kubectl` can answer.

- **image / version** come from the pod the controller runs in, found through
  `POD_NAME` / `POD_NAMESPACE` (downward API, injected by every install
  bundle). Never a constant stamped in at build time: that is a claim about the
  past, and it goes stale the moment someone repoints a tag.
- **source** is derived, not configured. A `ClusterServiceVersion` owning the
  controller's Deployment (or pod) means `olm`. Otherwise
  `ZAENTRUM_INSTALL_SOURCE`, which only the all-in-one image sets — it bakes
  the same manifests a cluster-admin would apply, so nothing in the API tells
  the two apart. Otherwise `manifest`. `unknown` when the pod is unreadable.
  OLM outranks the env: it owns the upgrade path of what it installed.
- **availableUpdate** reuses the same channel document the platform reads
  (`internal/updates`), against the controller's own repository. Where the
  registry answers, the comparison is by **digest** through the shared cache in
  `internal/digest` — an operator pinned to `:sha-<commit>` that *is* the
  channel's current image must not be told to update forever, and a
  digest-pinned one has no tag to compare at all. Discovery failure costs the
  field, never the reconcile.
- **observedAt** marks when the reading last *changed*. A timestamp that moved
  every pass would make every status write a real change, and the CR watch
  would turn each one straight back into another reconcile.

A pinned `spec.version` opts the CR out of channel tracking for the platform
*and* the controller: an air-gapped pinned install makes no outbound call, so
`availableUpdate` stays `""`.

RBAC is unchanged — `pods/get` and `deployments/get` were already in the
ClusterRole (held so the operator may grant them to `portal-api`). The
Deployment's name is derived from the pod's ReplicaSet owner rather than read,
so this report does not add a `replicasets` rule.

### The platform checks itself (`status.verification`)

After every update that leaves the platform Ready, the operator checks it the
way a user meets it — from outside, through the public URL, with a real sign-in —
and reports the verdict on the CR:

```yaml
status:
  verification:
    result:      Passed           # Passed | Failed | Running | Skipped | Error
    trigger:     update           # update | request
    request:     ""               # the last zaentrum.io/verify-request value answered
    fingerprint: 7dc90b436e94     # which platform was verified (below)
    version:     latest           # status.currentVersion when the run started
    startedAt:   2026-10-03T09:00:10Z
    finishedAt:  2026-10-03T09:00:15Z
    job:         zaentrum-verify-cxklt
    passed: 5
    failed: 0
    warned: 0
    skipped: 0
    checks:
    - { name: tls,            status: ok, detail: "certificate valid, 61 days left" }
    - { name: routes,         status: ok, detail: "3 public paths answer" }
    - { name: oidc issuer,    status: ok, detail: "https://media.example.org/auth/realms/zaentrum serves discovery (advertised by /api/config)" }
    - { name: sign-in,        status: ok, detail: "zaentrum-verify signed in through the zae client" }
    - { name: image registry, status: ok, detail: "ghcr.io/zaentrum/portal-api:latest pulls anonymously" }
    message: 5 of 5 checks passed
  conditions:
  - { type: Verified, status: "True", reason: Passed, message: 5 of 5 checks passed }
```

A failed run names what failed, in `checks` and in one line:

```yaml
    result: Failed
    trigger: request
    request: "1759482305"
    passed: 3
    failed: 1
    warned: 0
    skipped: 1
    checks:
    - { name: routes,  status: fail, detail: "not serving: /portal (502)" }
    - { name: sign-in, status: skip, detail: "the portal is down, nothing to sign in to" }
    # …
    message: "1 of 5 checks failed: routes; skipped: sign-in"
  conditions:
  - { type: Verified, status: "False", reason: Failed, message: "1 of 5 checks failed: routes; skipped: sign-in" }
```

`kubectl get zaentrum` shows the result in its `VERIFIED` column, and `zae
platform status` shows the whole of it.

**What runs.** The checks ship the way Helm says a chart's checks should: as a
chart test, [`templates/tests/verify.yaml`](platform/chart/templates/tests/verify.yaml)
(`helm.sh/hook: test`), so a plain Helm install runs them with `helm test`. The
operator never applies a test hook with the platform. It splits them off every
render, pins their images to digests like the rest, and starts the verification
Job itself, as a Job of its own (`zaentrum-verify-<suffix>`, owned by the
Zaentrum). The Job runs `zae doctor --url <public URL> --sign-in --report
/dev/termination-log` from `ghcr.io/zaentrum/zae` on the platform's tag: TLS,
the published routes, the issuer, a real sign-in and whatever else the doctor
checks. A platform tag the zae image does not carry — a release cut without a
zae image of the same tag — would leave the run unable to start, so when the
registry says that tag does not exist, the run checks with `zae:latest` (pinned
like every image) and its message ends with "checked with zae:latest, as no zae
image is tagged <tag>". The checks are outside-in and skip what an instance does
not offer, so a newer checker suits an older platform. A registry that cannot be
asked keeps the tag. Its compact report is the container's termination message, which the
operator reads back from the pod — no log scraping, nothing in the run that may
write to the API. The public URL is `https://<hostname>` where the edge
terminates TLS (OpenShift Routes, or `identity.issuerScheme: https`), else
`http://<hostname>`. The Job gets the same `hostAliases` as the services that
validate tokens (`network.issuerHostAliasIP`), so the public host resolves from
inside the cluster the way it does for them. It runs under the restricted SCC:
non-root, no privilege escalation, every capability dropped, `RuntimeDefault`
seccomp, a read-only root filesystem, no service account token, one attempt
(`backoffLimit: 0`) and a ten-minute deadline.

**When a run happens.**

- *After an update.* The fingerprint is the first 12 hex characters of the
  sha256 over the sorted `deployment/container=image` lines of every platform
  Deployment, init containers included, with images as applied after digest
  pinning. When it differs from `status.verification.fingerprint` and the
  platform is Ready, a run starts. A replica count or a configuration change
  moves no image, so it starts no run by itself; ask for one.
- *On request.* Any value of the annotation `zaentrum.io/verify-request` that
  differs from `status.verification.request` asks for a run, once the platform
  is Ready. `zae platform verify` sets a fresh value, and so can you:

  ```sh
  kubectl -n zaentrum annotate zaentrum zaentrum --overwrite \
    zaentrum.io/verify-request="$(date +%s)"
  ```

  Only a run a request started answers it: an update-triggered run keeps the
  last answered value, so an annotation left in place never reads as a new
  request.
- *One at a time, nothing dropped.* An update or a request that arrives while a
  run is in flight waits for it to end; its verdict is written first, and the
  next run starts on the next pass. The previous run's Job is deleted when the
  next one starts, so at most the latest is kept, for its logs
  (`kubectl logs job/zaentrum-verify-…`); `ttlSecondsAfterFinished` (one day)
  is the backstop. "In flight" is what the API server holds, not what status
  says: a run Job that has not finished is never replaced, even by a pass whose
  status does not name it, and a run whose Job is gone while another run's Job
  is there is followed to that one, whose verdict is read. (A push that moved
  two images a second apart once had a pass, working from a stale read of the
  Zaentrum, replace the run in flight; the first was reported as an Error and
  the second's result never read.)
- *Never again by itself.* A failed run, or one that could not start, is not
  retried for the same fingerprint — a broken platform is not mended by asking
  again every 30 seconds. A new update or a new request starts the next run.

While a run is in flight the operator polls it every 10 seconds instead of 30
(a watch on every Job would cache every Job in the cluster; the operator
watches the backups' alone) and says in `message` what holds it up, if
anything does — an image that does not pull, say — long before the deadline
turns it into a verdict.

**Passed, Failed, Error.** A readable report decides: any failed check is
`Failed`; `Passed` takes no failed check *and* exit code 0. Without a verdict
the result is `Error`, and `message` says why — the run could not start, the
test account could not be prepared, the deadline passed, the runner was killed,
the report could not be read (the kubelet keeps only the last 4 KiB of a
termination message), or a report and an exit code disagree. `status.verification`
holds at most 40 checks (failures and warnings kept first) with 200 characters
of detail each. Verification never moves the phase or the `Ready` condition and
never fails a reconcile: a failed check is a reading beside the platform's
status, not a degraded platform. The `Verified` condition is `True` on Passed,
`False` with reason `Failed` or `Error`, `Unknown` while `Running` and with
reason `Disabled` when verification is off.

**The test account.** With bundled identity the checks sign in as
`zaentrum-verify`, a regular user of the `zaentrum` realm. Its credentials live
in the Secret `zaentrum-verify` (keys `username`, `password`), which is the
operator's own state: created once — even with `secrets.external` — with a
32-character password from `crypto/rand`, owned by the Zaentrum, and never
rotated; only a key that has gone missing is filled in. Before every run an
init container, from the same Keycloak image the platform runs, prepares the
account through the in-cluster admin API with the bootstrap admin from
`zaentrum-keycloak-admin` ([`files/verify-account.sh`](platform/chart/files/verify-account.sh)):
enabled, email and name set and verified so profile checks never interrupt the
sign-in, no required actions, the Secret's password (set only when it does not
already sign in, so a password-history policy is no obstacle), the realm role
`zaentrum-user` and nothing else, and no brute-force lockout. A password changed
by hand, a lockout or a role granted by mistake heals itself on the next run.
No password leaves the cluster: it is never printed, never an argument on a
command line (kcadm reads it from the environment), and blanked out of anything
copied into status. To rotate it, delete the Secret; the next run makes a new
one and the account follows.

**External identity.** There is no realm to prepare an account in, so the
account is yours to provide: create the Secret `zaentrum-verify` in the
platform's namespace with the keys `username` and `password` of an account in
your identity provider that holds the role the platform's users hold
(`zaentrum-user`) and needs no second factor. Without it, the sign-in checks
skip and the rest still run. The operator never makes up an account there, and
removes the Secret it generated if the platform moved off bundled identity.

```sh
kubectl -n zaentrum create secret generic zaentrum-verify \
  --from-literal=username=verify@example.org --from-literal=password='…'
```

**Turning it off.** `spec.verification.enabled: false` stops the runs (one in
flight is abandoned) and reports `result: Skipped`. Turning it back on verifies
the platform as it then stands, and answers a request made in the meantime.

Where the public host cannot reach the front door from inside the cluster, the
route checks fail there even though users are fine — for instance where an
in-cluster DNS rewrite sends the host to the identity provider alone. Resolve
the host to the edge instead: `network.issuerHostAliasIP`, or a DNS rewrite to
the ingress, as the all-in-one appliance does (its CoreDNS entry names Traefik),
so a pod takes the routes a browser takes.

RBAC needs nothing new: the ClusterRole already holds `jobs`, `secrets` and
`pods` `get`/`list`; reading a run's pod is the first use of `pods/list` by the
operator itself. Pods, Jobs and the Secret are read uncached.

### The platform's Secrets

Unless `spec.secrets.external` says someone else provides them, the operator
makes every Secret the platform reads, before anything that reads it is
applied, and once:

| Secret | Keys | |
|---|---|---|
| `zaentrum-db` | `user` (`zaentrum`), `password` | the bundled Postgres's superuser |
| `zaentrum-stream-signing` | `key` | 32 random bytes, base64 |
| `zaentrum-portal-pass` | `key` | an ECDSA key on P-256, PKCS #8 in PEM: the key portal-api signs an addon's passes with ([below](#the-pass-key)) |
| `zaentrum-keycloak` | `client-secret` | the `zaentrum-manager` client (bundled identity) |
| `zaentrum-keycloak-admin` | `username` (`admin`), `password`, `realm-admin-password` | the master realm's bootstrap admin; the first administrator's one-time password (bundled identity) |
| `zaentrum-demo-user` | `password` | the realm import's `${DEMO_USER_PASSWORD}` (bundled identity) |
| `zaentrum-people` | `client-secret`, `deletion-token` | the `zaentrum-people` client, which portal-api manages the realm's people with; the token chino-api and portal-api delete an account with ([below](#people-and-their-rights)) (bundled identity) |
| `zaentrum-live-worker` | `token` | the live worker's bearer token, which chino-stream sends ([below](#live-encodes-specliveworker)) (with `spec.liveWorker.enabled`) |

chino-api, chino-stream and katalog-manager read `zaentrum-stream-signing`. Beside
the playback links, chino-api signs with a key derived from it what it tells
katalog-manager: how many people say that a title is the wrong movie, series or
episode. It needs no account at the identity provider for that. An installation
that runs the services without the operator gives both the same
`STREAM_SIGNING_KEY` (at least 16 bytes, base64; `openssl rand -base64 32`), and
chino-api katalog-manager's address as `KATALOG_MANAGER_URL`. Where either lacks
the key, or the two differ, nobody is asked, and everything else works as before.
chino-stream could make such a signature too, and with it nothing but a wrong
number.

Every value comes from `crypto/rand` and is alphanumeric, but for the pass key,
which is a key in PEM. Each Secret is owned
by the Zaentrum (it goes with the platform) and labelled
`zaentrum.io/generated=true`. Nothing in one is ever rotated by a reconcile: a
key that went missing is filled in, a value that is there stays, because it
also lives where the Secret does not reach — the database's role, the realm's
client, Keycloak's admin user. The chart renders none of them for the
operator; a plain `helm install` makes its own, random, and reads them back on
every upgrade (`templates/secrets.yaml`).

**The first administrator** signs in as `admin` with a one-time password; the
realm import marks it temporary, so Keycloak asks for a new one at that first
sign-in. Status says where it is, never what it is:

```sh
kubectl get zaentrum zaentrum -n zaentrum \
  -o jsonpath='{.status.conditions[?(@.type=="SecretsGenerated")].message}'
kubectl -n zaentrum get secret zaentrum-keycloak-admin -o jsonpath='{.data.realm-admin-password}' | base64 -d
```

The bootstrap admin's `password` is a machine credential: the operator's Jobs
sign in to the admin API with it (`kcadm`). It is also how a person reaches the
admin console through a port-forward ([below](#the-admin-console)).

**An install made from an earlier chart** still holds the values that chart
shipped to every install. `SecretsGenerated` is then `False`, reason
`PublishedDefaults`, and names each Secret and key. They are reported, not
replaced: each has to change where it is used first. Through a port-forward or
`kubectl exec`, for instance:

```sh
ns=zaentrum
new() { LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 32; }

# The database: its role first, then the Secret.
pw=$(new)
kubectl -n $ns exec deploy/postgres -- psql -U zaentrum -c "ALTER ROLE zaentrum PASSWORD '$pw'"
kubectl -n $ns patch secret zaentrum-db -p "{\"stringData\":{\"password\":\"$pw\"}}"

# The signing key: nothing else holds it.
kubectl -n $ns patch secret zaentrum-stream-signing -p "{\"stringData\":{\"key\":\"$(openssl rand -base64 32)\"}}"

# zaentrum-manager's secret (Clients → zaentrum-manager → Credentials) and the
# bootstrap admin's password (master realm → Users → admin → Credentials): in the
# admin console through a port-forward, then the same values in zaentrum-keycloak
# and zaentrum-keycloak-admin. realm-admin-password only matters until the first
# sign-in: if admin has never signed in, sign in now and choose a password.

# Then restart what reads them — never the Postgres itself while it runs on an
# emptyDir: its restart would empty the database.
kubectl -n $ns rollout restart deploy -l 'app!=postgres'
```

With `secrets.external` (the demo, beta) the operator makes, reads and reports
none of them.

#### The pass key

portal-api hands an addon a pass of its own, never the person's token, for
each call it makes at the addon for what the addon adds to the apps
([chino, chapter 19](https://github.com/zaentrum/zaentrum/blob/main/spec/chino/addons.md#1942-the-pass)).
It signs the pass with the key in `zaentrum-portal-pass`, which the chart
mounts into every replica at `/var/run/secrets/zaentrum/pass`
(`PORTAL_PASS_KEY_FILE`), optionally: without the Secret portal-api starts,
and signs no pass. A pass names the platform's public origin as its issuer:
the chart gives portal-api `PORTAL_PUBLIC_URL`, from `spec.hostname`, mail or
not, so that nothing of a request chooses it. An addon checks a pass against the public half, which
portal-api answers at `/api/portal/pass/keys`.

Nothing else holds the key, so replacing it is deleting it: the operator
makes a new one, and each replica takes it up within about a minute, as the
mounted file changes. The key before stays in the set portal-api answers for
ten minutes, so that a pass made with it is still checked. The file is mode
0440, read by portal-api's group (65532 off OpenShift; the group the SCC
gives the pod on OpenShift):

```sh
kubectl -n zaentrum delete secret zaentrum-portal-pass
```

A restore clears the keys portal-api kept in its database (`pass_keys`), so
that none of the dump's day is served again. The operator keeps the Secret only where it made it itself: one somebody else
made (no controller reference to the Zaentrum, or not the label
`zaentrum.io/generated=true`) it never adopts nor writes a key into, and the
condition `PassKey` says so until it is deleted. No addon's chart may render an
object named after one of the platform's Secrets, this one among them, whether
that Secret is there or not.

With `secrets.external`, make it yourself, as an ECDSA key on P-256 in PEM:

```sh
openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt > key
kubectl -n zaentrum create secret generic zaentrum-portal-pass --from-file=key
```

### Optional Secrets you provide

Two features need a credential only you have. The operator never makes these
Secrets; when one is missing, its feature is off and nothing fails:

| Secret | Keys | Turns on |
|---|---|---|
| `katalog-tmdb` | `api-key` | metadata from TMDB for what is discovered (katalog-manager) |
| `zaentrum-feedback` | `kind` `openproject` (or no `kind`): `url`, `token`, `project-id`, `bug-type-id`; `kind` `gitlab`: `url`, `project`, `token` | bug reports from the players (chino-api `POST /api/v1/feedback`): with `openproject`, each becomes a work package of that type in that OpenProject project, filed with that API token; with `gitlab`, an issue in that GitLab project (its path or id) at that address, filed with a project access token of that project, its screenshot uploaded to the project, labelled `report`, the app and the way it came; `GET /api/config` then says `features.feedback: true` and the players show their bug-report entry points. A `kind` chino-api does not know, or a key its kind needs left out, keeps the feature off, and chino-api's log says why |

Both are read when the service starts: after you create or change one, restart
what reads it (`kubectl -n $ns rollout restart deploy/chino-api`).

### The bundled Postgres keeps its data (`spec.storage.postgres`)

```yaml
spec:
  storage:
    postgres:
      size: 10Gi            # the claim postgres-data, ReadWriteOnce
      className: ""         # default storage.className, else the cluster's default
      claimName: ""         # an existing claim to keep it on instead
      migrate: false        # copy a database that lives elsewhere onto the claim
```

A new install keeps users, watch state and the catalog on a claim, so they
outlive the pod. Where the data is, though, is read from the running Postgres
before every render, and a Postgres that already runs somewhere else — on an
`emptyDir`, as the chart had it before, or on another claim — stays there: a
Postgres started on a new volume starts empty. `DatabasePersistent` says which:

| Reason | |
|---|---|
| `OnClaim` (True) | on its claim |
| `EmptyDir` / `OtherClaim` (False) | where it ran before; `migrate` moves it |
| `Migrating` (False) | a copy is running |
| `Migrated` (True) | the copy succeeded; the Postgres switches now |
| `MigrationFailed` (False) | the copy failed, the reason beside it; the Postgres stays |

**Moving it.** Set `spec.storage.postgres.migrate: true`. The operator applies
the claim and starts `postgres-migrate-<suffix>` (the chart's
`templates/postgres-migrate.yaml`), from the Postgres's own image and Secret,
the claim mounted where the Postgres mounts it, while the Postgres keeps
serving. The Job initialises the claim as the image does at a first start,
then copies the roles and every database from the running Postgres —
`pg_dump` into `psql`, stopping at the first error — checks each copy holds its
source's tables, and records the checkpoint it stopped at. It writes only into
an empty claim or an earlier copy of its own nothing has run on, and refuses
anything else. Once it has succeeded, the next pass switches the Postgres onto
the claim; a copy older than five minutes is taken again instead, since it has
missed what was written since. While it copies, neither a realm run nor a
verification run starts.

Writes made while the copy runs and until the Postgres has switched — a
minute, typically — are not carried across: do it when the platform is quiet.
A failed copy is not repeated by itself; `kubectl logs job/postgres-migrate-…`
says what happened, and deleting the Job asks for another. `migrate` may stay
set: on its claim there is nothing to move.

A plain Helm release moves the same way, in two upgrades: one with
`storage.postgres.migrate=true` (the copy is a post-upgrade hook, the Postgres
stays), then, once it succeeded, one with `storage.postgres.current=postgres-data`
and `migrate=false` (the switch). Without `current`, an upgrade looks at the
running Postgres and keeps it where it is.

On a cluster without dynamic provisioning the claim cannot come by itself:
make a PersistentVolume and a claim bound to it, as for `storage.kafkaPvc`,
and name the claim in `claimName` — the chart then creates none, and the copy
and the Postgres follow the volume to its node.

With `databases.mode: external` the databases are the tenant's: no claim, no
copy, no condition.

### The host (`spec.hostname`)

The platform has one host, a name or an IPv4 address. The issuer, Keycloak's
`KC_HOSTNAME`, the Ingress and the sign-in redirects come from it. The portal's
web server and portal-api are given the origin, the scheme with the host, as
`PUBLIC_ORIGIN`.

- **A name** is the host of the Ingress's rule.
- **An IPv4 address**, such as `192.168.1.50`: the rule names no host, as
  Kubernetes allows none that is an address, with the same paths. Such an
  Ingress answers every request no other Ingress names, so it is for a cluster
  whose ingress serves this platform alone. An address takes no certificate.

A change of host restarts Keycloak, which reads it as it starts: its pod
template carries `KC_HOSTNAME`, in the annotation `zaentrum.io/kc-hostname`.

### The platform's certificate (`spec.tls`)

```yaml
spec:
  hostname: media.example.org
  tls:
    secretName: zaentrum-tls         # default; kubernetes.io/tls: tls.crt, tls.key (ca.crt)
    issuerRef:                       # optional: cert-manager issues it into that Secret
      name: letsencrypt
      kind: ClusterIssuer            # Issuer (default) | ClusterIssuer
```

With `spec.tls` the platform serves its hosts — `hostname`, and in subdomains
routing `routing.hosts.chino` — over https with a certificate of its own, and
every URL it derives is https: the issuer, Keycloak's `KC_HOSTNAME`, the
sign-in redirects (the realm Job writes them), the public URL its checks
use. That holds whatever `identity.issuerScheme` says, which keeps its
default, `http`, for an install without TLS.

- **A Secret you bring.** The Ingresses' `tls` name it. OpenShift Routes
  cannot name a Secret: the operator reads it every pass and the Routes carry
  it inline, edge-terminated as before; a renewed certificate reaches them on
  the next pass. (Anyone who may read the namespace's Routes may read the key
  there, as with any Route that carries its own certificate.)
- **cert-manager.** With `issuerRef`, where the cluster serves cert-manager's
  API, the chart renders a `Certificate` named `zaentrum` for the hosts, and
  cert-manager writes and renews the Secret. The operator's ClusterRole holds
  `cert-manager.io/certificates`; `deploy/operator-install.yaml` gains the rule
  with its next re-pin.

Keep `network.issuerHostAliasIP` (or a DNS entry) pointing the hostname at the
ingress from inside the cluster, so the services validating tokens reach the
https issuer; they trust the public certificate authorities their images
carry, so use a certificate from one — as the phone and TV apps only trust
those too.

The `TLS` condition says how the hosts are served, and never moves the phase:

| Reason | | |
|---|---|---|
| `Certificate` | True | the platform's certificate, for every host, valid until the date it names |
| `Router` | True | no `spec.tls`; the OpenShift Routes, with the router's certificate and an https issuer |
| `TerminatedInFront` | True | no `spec.tls`; `identity.issuerScheme: https`, TLS ends in a proxy in front |
| `Issuing` | Unknown | cert-manager has not written the Secret yet; what cert-manager says |
| `PlainHTTP` | False | plain http: a browser signs in only on a `localhost` name, phones and TVs not at all |
| `IssuerSchemeHTTP` | False | Routes serve https, but the issuer is http |
| `SecretMissing`, `BadCertificate`, `WrongHost`, `Expired` | False | no Secret, no certificate or key in it, one for another host, one past its date |
| `NoCertManager` | False | an `issuerRef`, and no cert-manager in the cluster |

### Backups of the bundled Postgres (`spec.backup`)

```yaml
spec:
  backup:
    enabled: true          # unset: on wherever the bundled Postgres is on a claim
    schedule: "@daily"     # a CronJob schedule, read in timeZone
    timeZone: Europe/Zurich  # unset: the time zone of the cluster's controller manager
    retention: 7           # the platform's own dumps kept, newest first
    size: 5Gi              # the claim backups, ReadWriteOnce
    className: ""          # empty: the Postgres's StorageClass
    claimName: ""          # an existing claim instead, e.g. one kept from before
```

The CronJob `zaentrum-backup` (the chart's `templates/backup.yaml`) dumps every
platform database — `databases.chino`, `.katalog`, `.keycloak`, `.portal` —
over the network while the platform serves, from the image the Postgres runs
([`files/postgres-backup.sh`](platform/chart/files/postgres-backup.sh)). One
run at a time; one that was missed while the cluster was down runs within six
hours. Each run writes one dump, a directory on the claim `backups` named
after when it began, in UTC:

```
backups/2026-10-04T00-00-05Z/
  backup.json     what made the set (below)
  globals.sql     the roles and their grants, but the superuser's
  chino.dump      each database, pg_dump's custom format, compressed
  katalog.dump
  keycloak.dump
  portal.dump
  SHA256SUMS      the sha256 of each file above, backup.json's included
```

It is written as `.partial-<name>` and renamed once whole; then the platform's
newest `retention` dumps stay and its older ones go, but those held back
(below). Each database's dump is one consistent snapshot of it; the databases
are dumped one after another.

`backup.json` says what made the set, `platform` its first field:

```json
{"platform":{"name":"zaentrum","operator":"v0.5.0","uid":"…","version":"v0.5.0"},
 "v":1,"createdAt":"2026-10-04T00:00:05Z",
 "databases":{"chino":{"tables":12,"bytes":102400},…},
 "resource":{…the Zaentrum's spec…},
 "secrets":["katalog-tmdb","zaentrum-tls"],
 "addons":[{"chart":"oci://…","name":"…","version":"…"}]}
```

`platform` is the resource's name and uid, the version that runs
(`status.currentVersion`) and the operator's (`status.controller.version`);
`createdAt` is when the run began, and `databases` each database's tables and
the size of its dump. `resource` is the spec as it was; `secrets` names, never
a value, the Secrets the resource refers to and those an admin provides under a
fixed name where they exist (`katalog-tmdb`, `zaentrum-feedback`,
`zaentrum-worker-oidc`) — what a new install is given again, beside its own
generated ones, which are named only with `spec.secrets.external`, where the
admin provides them all; `addons` are the `ZaentrumAddon`s, each with its chart
and the version installed (else the one asked for); where they cannot be
listed, the last known, or `null` where none is known, never an empty list. A
URL in the file, an addon's chart or one in the spec, is written without its
user, its password and its query; a value whose URLs cannot all be read so, as
a password that holds a comma or a slash makes it, is written as
`(left out)`. The operator keeps all but the time and the databases in the
ConfigMap `zaentrum-backup`, which the backup's Job mounts; without it, as under
plain Helm, the set is made without `backup.json` and the Job's log says so. A
restore reads none of it into the install: it changes no setting.

**Dumps held back.** A run tells from each dump's `backup.json` which dumps are
not to be removed, however old:

| reason | the dump | for how long |
|---|---|---|
| `OtherInstallation` | names another platform's uid: a claim kept from an earlier install, or another's | until you delete it |
| `UnknownMaker` | has no `backup.json` the run can read, or no uid in it: made before sets held one, or under plain Helm | until you delete it |
| `BeforeFailedRestore` | is the platform's and was made before a restore that failed | below |
| `BeforeVersionChange` | is the platform's newest before a change of the version that runs, an update or its undoing | 30 days from when it was made |

Dumps of the first three kinds take no place among the newest `retention`. The
dump a run has just written is never removed by it. A `backup.json` that cannot
be read fails no run. Plain Helm has no uid to tell by: there, the dumps without
`backup.json` are its own, and one with a `backup.json` is held back.

What the last backup held, and since when a failed restore holds dumps:

```sh
kubectl -n zaentrum get zaentrum zaentrum \
  -o jsonpath='{range .status.backup.held[*]}{.name}{"  "}{.reason}{"\n"}{end}'
kubectl -n zaentrum get zaentrum zaentrum -o jsonpath='{.status.backup.pruningHeld}'; echo
```

```yaml
status:
  backup:
    held:                            # the first 25, newest first, and one for a failed restore
    - { name: 2026-10-03T00-00-04Z, reason: BeforeFailedRestore }
    - { name: 2026-10-01T00-00-04Z, reason: BeforeVersionChange }
    pruningHeld:                     # while a failed restore holds any
      since: 2026-10-04T09:12:00Z    # when it started
      restore: 2026-10-03T00-00-04Z  # the request that failed
      # firstSince: …                # the first of several failures with no good restore between
      # resumed: true                # the annotation below was set
      # resumedSince: …              # the first failure after an earlier annotation
      # restoredAt: …                # when a dump from before the first failure was restored
```

The `Backup` condition counts all that are kept and all that are held back.

**After a restore that failed** the databases may be partly restored, and what is
dumped from then on may be worth nothing. So every dump made before the failure
is held, and those made since are pruned to `retention` as ever.

| then | the dumps made before the failure |
|---|---|
| nothing | stay |
| a restore of one of them succeeds: of a dump made before `since`, or before `firstSince` where there is one | stay 30 days more, and until `retention` dumps were made since |
| a restore of a dump made after that succeeds | stay: that dump may be worth nothing. One made after such a good restore is as good as it |
| the annotation below, the databases being good as they are | the newest stays, and the newest before `firstSince` and before `resumedSince`, until a good restore as above; the others beyond `retention` go one a backup, the oldest first |
| another restore fails | stay, and those made between the two with them |
| a restore request is refused | stay |

So restore a dump made before `firstSince` where there is one, else `since`, not
the newest there is. A dump of an earlier failure's half-restored databases that
is still on the claim counts as one made before: the operator tells them by their
time alone.

```sh
kubectl -n zaentrum annotate zaentrum zaentrum --overwrite \
  zaentrum.io/backup-pruning-resume=2026-10-04T09:12:00Z   # status.backup.pruningHeld.since
```

The time is that failure's, in any zone's writing (`Z`, `+00:00`, `+02:00`): the
annotation lets go of nothing after a later failure. Once the annotation was set,
restoring a newer dump does not end a hold: set the annotation again after each
later failure, or the dumps add up. One to three dumps then stay until you delete
them by hand (below). If you delete those from before `firstSince`, only the
annotation can end a later hold. On a claim that is full the annotation frees
nothing until a backup succeeds: dumps are removed only after one.

`since` is `status.backup.restore.startedAt` of the restore that failed, so an
install whose last restore already reads `Failed` when its operator gains this
holds what it still has from before that time, and nothing else: the dumps made
since are pruned as before. On a cluster whose CRD is older than the operator
`pruningHeld` is not kept: the hold then lasts only while
`status.backup.restore` says `Failed`. There, any restore request answered after
the failure, a refused one or one that succeeds, ends the hold at once, and the
next backup removes the held dumps beyond `retention`: apply the CRD of the
operator's version first.

While the resource is refused (`ResourceRefused`) right after a restore failed,
the schedule stands still until the resource is corrected: the CronJob cannot be
told of the hold before.

Under plain Helm nothing tracks a restore: set `backup.keepBefore` to when the
one that failed started (`--set-string backup.keepBefore=2026-10-04T09:12:00Z`),
and add `backup.restoredAt` once one of a dump made before has succeeded; to let
go of the dumps without one, move the time to `backup.keepLastBefore`. A
`keepBefore` or `keepLastBefore` that is no such time holds every dump.

**The size of the claim.** Nothing is removed to make room. A backup that cannot
write fails, and says how many bytes were free and how many dumps are held back.
Reckon with `retention` dumps, one for each change of version in 30 days, and one
being written: with the default 7 and an update every ten days, 7 + 3 + 1 = 11. A
restore that failed holds all there were then: 10 more, 21. Each restore that
fails after it adds those made since the one before, and with less than 30 days
between a good restore and the next failure none of them goes: they add up until
the last hold has run out, or you set the annotation.

**Delete a dump by hand.** A pod with the claim, while no backup runs
(`status.backup.running` is empty); on OpenShift without `runAsUser` and
`fsGroup`, and with `claimName` as `spec.backup.claimName` has it:

```sh
kubectl -n zaentrum apply -f - <<'EOF'
apiVersion: v1
kind: Pod
metadata:
  name: backups-shell
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    fsGroup: 65532
    seccompProfile: { type: RuntimeDefault }
  containers:
  - name: shell
    image: postgres:16-alpine
    command: ["sleep", "3600"]
    securityContext:
      allowPrivilegeEscalation: false
      capabilities: { drop: ["ALL"] }
    volumeMounts:
    - { name: backups, mountPath: /backups }
  volumes:
  - name: backups
    persistentVolumeClaim: { claimName: backups }
EOF
kubectl -n zaentrum wait --for=condition=Ready pod/backups-shell --timeout=2m
kubectl -n zaentrum exec backups-shell -- sh -c 'du -sh /backups/*; df -h /backups'
kubectl -n zaentrum exec backups-shell -- rm -rf /backups/2026-10-01T00-00-04Z
kubectl -n zaentrum delete pod backups-shell
```

Delete the pod before the next backup: the claim is `ReadWriteOnce`, and a backup
on another node would wait for it.

**Before you install an operator older than this**, the one of an earlier
release to undo an update for instance, raise `retention` above the number of
dumps on the claim: that operator prunes by count alone, and its first backup
removes the dumps held back.

```sh
kubectl -n zaentrum patch zaentrum zaentrum --type merge -p '{"spec":{"backup":{"retention":60}}}'
```

**Time zone.** `timeZone` is a name of the time zone database, such as
`Europe/Zurich` or `UTC`, written to the CronJob (`backup.timeZone` under plain
Helm): the schedule then runs at that zone's time, summer time included. A time
that the change to summer time skips is not run that night, and a once-a-day time
in the hour that the change back repeats runs twice. Without the field
the CronJob is as before and the schedule is read in the time zone of the
cluster's controller manager, which nothing reports.

```yaml
status:
  backup:
    schedule: "0 3 * * *"          # as the CronJob holds it
    timeZone: Europe/Zurich        # as the CronJob holds it
    nextRun: 2026-10-04T22:00:00Z  # when the schedule is next due, in UTC
    # timeZoneRefused: …           # why spec.backup.timeZone is not the zone above
```

`schedule` is the CronJob's, the one that runs, also where no zone is set; it
is empty while backups are off.

`nextRun` is reported where `timeZone` is, computed as the CronJob's controller
computes it; an `@every` schedule has none. It is the schedule's time also while
a backup asked for or a restore holds the schedule.

The operator refuses a name the time zone database does not hold, `Local`, and
a zone beside a schedule that names one itself (`TZ=`, `CRON_TZ=`), and says
why in `status.backup.timeZoneRefused`. The CronJob then keeps the schedule and
zone it has: a `schedule` changed at the same time, or while the zone is still
refused, waits too, and `status.backup.schedule` names the one that runs. Where
there is no CronJob yet, it is made with `schedule` and no zone. A name that the cluster's
own database does not hold is refused the same way, with the cluster's words. A
`schedule` that names a zone itself is one a cluster takes in no new CronJob
since Kubernetes 1.29: with none yet, the apply fails and the `Applied`
condition says to name the zone in `timeZone`.

CronJobs take a time zone since Kubernetes 1.25 by default, and for good since
1.27, the oldest the operator's bundle installs on. A cluster without the field
drops or refuses it: the schedule is applied without a zone, and
`timeZoneRefused` says so.

Backups are on by default wherever the bundled Postgres keeps its data on a
claim — every new install — and off where it still runs on an `emptyDir`
(move it with `spec.storage.postgres.migrate`, or set `enabled: true`) and
with `databases.mode: external`, whose backups are the tenant's. Turned off,
the operator removes the CronJob; the claim stays. The claim is not owned by
the Zaentrum (nor by a Helm release: `helm.sh/resource-policy: keep`), so
deleting the platform leaves the backups; delete the claim yourself.

The operator reads each run's summary from its pod, as it reads a
verification run's:

```yaml
status:
  backup:
    lastSuccess: 2026-10-04T00:01:12Z
    lastDump:    2026-10-04T00-00-05Z      # the name a restore asks for
    lastFailure: 2026-10-02T00:00:40Z
    dumps: [2026-10-04T00-00-05Z, 2026-10-03T00-00-04Z, …]
    job: zaentrum-backup-29324160
    # running: zaentrum-backup-29325600  # while a backup runs, the schedule's or one asked for
    request: "1759536000"                # the last zaentrum.io/backup-request value answered
  conditions:
  - { type: Backup, status: "True", reason: Succeeded,
      message: "2026-10-04T00-00-05Z: 4 databases, 12.0 MiB; 7 dumps kept, 4.1 GiB free" }
```

`Backup` is `False` with reason `Failed` — the run's own reason, and the last
dump that succeeded — when the latest run failed, `Disabled` when backups are
off, and `Unknown` (`Scheduled`) until the first run; a backup that runs does
not move it. RBAC: the operator's ClusterRole holds `batch/cronjobs`;
`deploy/operator-install.yaml` gains the rule with its next re-pin.

**On request.** Annotate the Zaentrum with a value not answered yet, a fresh
one each time:

```sh
kubectl -n zaentrum annotate zaentrum zaentrum --overwrite \
  zaentrum.io/backup-request="$(date +%s)"
kubectl -n zaentrum get zaentrum zaentrum \
  -o jsonpath='{.status.backup.running} {.status.backup.request}'; echo
```

The CronJob is suspended (`backup.suspend` under plain Helm, `true` or
`"true"`) from the pass that takes the request up until its answer has been
written, also where the pass that finds the Job ended cannot read it; for as
long as a backup asked for runs, whatever has become of its request — the
annotation removed or changed, backups turned off and on — and while its Job
is being deleted; and while the backups' Jobs cannot be listed, so that its
run and the one asked for never
write at once (a finalizer on that Job that never goes holds the schedule, and
every later request, for as long as the Job's object exists: the finalizer has
to be cleared); a run the schedule missed meanwhile follows once it moves
again, if it was due within the last six hours. The backup starts on a later
pass, one that found the CronJob suspended before it applied anything and
finds no backup running and no restore that stops the platform or has it
stopped. Until then the request waits: it is never refused because a backup
runs, and a backup that began before it does not answer it. It runs as a Job
of the Zaentrum's, `zaentrum-backup-<five characters>`, made from the
CronJob's job template — the same script, mounts and label
`zaentrum.io/database: backup` — with the annotation
`zaentrum.io/backup-request: <value>`, by which an operator that starts again
finds it. The newest one asked for that has ended stays, for its logs
(`kubectl logs job/zaentrum-backup-…`); the ones before it are deleted once it
has been read. Turning backups off does not stop one that runs.

The CronJob's controller may still start a run it was about to start when the
suspension came: the operator waits one pass between suspending the CronJob
and starting the Job, and lists the backups' Jobs then, but a controller whose
view is older than that pass is not seen. Two operators reconciling one
platform would each start a Job; every shipped manifest runs the operator with
`--leader-elect`, so one leads.

`status.backup.running` names the backup Job that runs, the schedule's or one
asked for, one being deleted among them: the operator watches the backups' Jobs, by their label, so it
follows a run's start and end within a pass; of the Jobs, its cache holds those
alone. While the resource is refused (`ResourceRefused`) it is cleared once
that Job has ended; a request waits until the resource is corrected.

`status.backup.request` is the value answered: the backup it started has
ended, well or not, and has been read, so `lastSuccess`, `lastFailure` and the
`Backup` condition are that run's. A pass that cannot read a run's pod leaves
the status as it is, and the next pass reads it. A Job asked for that is gone,
or is being deleted, before it was read answers its request as not read, the
`Backup` condition keeping what it said, and no second backup starts for it —
unless the operator started again in between, which knows only the Jobs that
are there and starts the backup once more. That is said also of a Job that ran
to its end and wrote a set before it was lost: the status then says nothing of
that set, and with backups off the `Disabled` sentence says the backup asked
for is not made. No backup starts for a value an ended Job of the platform's
carries, and an answer counts once the status holding it has been written, so
where the resource's CRD does not serve `status.backup.request` (an operator
newer than its CRD) the schedule moves again on the pass after the answer, and
after each start of the operator one pass later, and no second backup starts;
the log says once that the status did not keep the answer, never for a status
write that merely failed. The log shows the first 64 characters of a value.

Where backups are off it is answered at once, and refused: while the
annotation holds that value and no backup carries it, the `Disabled` sentence
ends “; the backup asked for is not made: set spec.backup.enabled to true and
ask again with a new value” with `enabled: false`, and “; the backup asked for
is not made” on an `emptyDir`. The Job that answered a value is what tells: if
it is deleted by hand while backups are off and the annotation still holds
that value, the sentence says the backup was not made, although it was. With
external databases a request is answered and refused too, with no `Backup`
condition; the operator's log says why. RBAC: the ClusterRole's `jobs` rule
holds `watch`.

**Before an update.** Another version is another tag: the tag a pass renders
differs from `status.currentVersion`, both set. New images under the same tag
(an install that follows `latest`), another operator, another image for the
identity provider and a new install's first version are applied at once, as
before. Where the pass renders the CronJob, the operator holds the update
back: the platform goes on running the version it runs, so that the backup is
of that version, `status.currentVersion` stays, `status.availableUpdate` names
the version that waits, and the CronJob is suspended. The all-in-one image is
no exception: no updater there keeps a copy of the databases' files yet, so
this backup is the only one made before its update. With no CronJob in the
render (backups off, external databases) the update is applied at once, also
while a backup Job still runs.

The 30 minutes count from the pass that first holds the update back, whatever
that pass can read, and the count is kept on the cluster: from that pass until
the version that runs moves, the update is taken back or a restore starts, the
CronJob carries `zaentrum.io/backup-before-update: <the version that runs>`
and `zaentrum.io/backup-before-update-since: <when the update was first held
back>`, so an operator that starts again counts on; a target that moves
meanwhile does not start them again. A backup Job that already runs when the
update is first held back is the backup before it; otherwise the operator
starts one, as a request does, once the CronJob is suspended, and it also
answers a request that waits (one that waits behind a run that counts gets its
own Job after the update; a restore asked for while the update's backup runs
waits for that backup). Either Job carries the same two annotations: on a Job,
the version the backup was made of, before an update from it. A backup Job
that is being deleted and has not ended is waited for, as it may still write,
but it is not the backup before the update, and no backup starts beside it.
Where the CronJob does not carry the count yet, a backup marked with the
version that runs counts if it was marked in the last 40 minutes and, where it
has ended, after the last restore and for an update that was not applied: a
backup up to 40 minutes old counts for a target that is set again.

The update is applied once that Job has ended, well or not. One that still
runs after 30 minutes is stopped: its `activeDeadlineSeconds` is cut to 1, so
the Job controller ends it and it stays listed as a run that failed
(`DeadlineExceeded`), and `zaentrum.io/backup-before-update-stopped` holds
when; the update is applied once the Job has ended and no pod of it runs. A
stop counts only on a Job whose deadline is the stop's and for the update the
Job is marked with, from its 30 minutes on: a time set by hand is no stop,
and a mark for another update takes it off. Where no backup could be started
in the 30 minutes, the update is applied then, without one. Whatever else
holds it (a mark, a stop or a list the API server refuses, a backup being
deleted that does not end, an operator that starts again), the update is
applied 35 minutes after it was first held back at the latest, and a backup
that still runs then, neither stopped nor being deleted, is stopped on that
pass, or where the backups' Jobs cannot be listed then, on the first pass that
can list them; the update does not wait for its pod, and a backup that ended
after the 35 minutes is never said to be made before the update. The pass
that applies it marks the backup before it `zaentrum.io/backup-before-update-to:
<the version applied>`, in the same patch as that stop; where the patch is
refused, nothing of it is written, and every pass after tries again, also
once the version has moved and after the operator starts again: until that
is done the CronJob carries, beside the count, `zaentrum.io/backup-before-update-to`
and, where a stop is owed, `zaentrum.io/backup-before-update-stop-owed: <the
Job>` (`*` where the Jobs could not be listed: then the count's backup that
still runs, else one that began before the 35 minutes were over). A backup that
ends before the stop it was owed is not marked, and one the operator stopped is
never said to be made before the update; a backup that runs and is owed no
stop is left as it is. Where
the apply fails, the passes after it apply the update again, without holding
it back or backing up again, for as long as the version that runs has not
moved. In auto mode a pass that cannot look the channel up changes nothing of
an update held back or applied; one pinned to a version never goes on with
another. After the update, its own backup holds the schedule still for as
long as it has not ended. No backup starts, the schedule stands still and a
restore waits while a pod of a backup Job that has failed still runs: a Job is
failed at its deadline while its pod may still be in its grace period.
`status.backup.running` names such a Job while its pod runs. A pod that never
ends, as on a node that is gone, holds the schedule, every backup asked for
and a restore until its Job is deleted (`kubectl delete job {name}`): deleting
the pod may not remove it while its node is gone. During a restore the update
waits for the restore to end, and the 30 minutes start then, with a backup
first.

While it waits, the `Backup` condition keeps its status and reason, and its
sentence ends “; {job} backs up {version} before the update to {target}: the
update is applied once it has ended; a backup that still runs at {time} is
stopped”. Afterwards, as long as that backup is the latest: “…; made before
the update to {target}” where it succeeded, “{job} failed: {reason}; the update
to {target} was applied all the same; …” where it failed, and “{job} had not
ended after 30 minutes and was stopped; the update to {target} was applied
without a backup; …” where it was stopped, each ending with the latest that
succeeded, or “no backup has succeeded yet”. {target} is the version the
update was applied to after that backup; once the version the backup was made
of runs again, nothing of an update is said. A long reason is clipped, never
what follows it. The log says “update: {target} waits for a backup of the
version that runs” when the update is first held back, “update: backing up
before applying {target}”, then “update: the backup before {target} has ended;
applying it”, “… failed; applying it”, or “… has not ended in 30 minutes;
stopped it and applying” and, once that backup no longer runs, “update: the
stopped backup before {target} has ended; applying it”; where the 35 minutes
or the 30 without a backup apply it, “update: the backup before {target} has
not ended in 35 minutes; applying it” (with “update: the backup before
{target} still runs after 35 minutes; stopped it” where it is stopped then)
or “update: no backup before {target} could be started in 30 minutes;
applying it without one”. While a pod of a backup that has failed still runs,
it says “update: a backup that has ended still has a pod that runs; the
update to {target} waits for it”, and where the backups' Jobs cannot be listed
once the version has moved, “update: the backups' Jobs could not be listed;
the backup before {target} is marked on a pass after”. The newest such Job
that has ended is kept; older ones are deleted. RBAC: the ClusterRole's `jobs`
rule holds `patch`, with which the operator marks a run and stops one.

**Restoring.** Annotate the Zaentrum with the dump's name:

```sh
kubectl -n zaentrum get zaentrum zaentrum -o jsonpath='{.status.backup.dumps}'; echo
kubectl -n zaentrum annotate zaentrum zaentrum --overwrite \
  zaentrum.io/restore-request=2026-10-04T00-00-05Z
kubectl -n zaentrum get zaentrum zaentrum -o jsonpath='{.status.backup.restore}'; echo
```

The operator then:

1. **checks the set's version**, before anything stops: it reads it from
   `status.backup.sets`, which counts only for the claim it was listed on
   (after a change of `spec.backup.claimName` nothing listed before is
   trusted), and for a set not listed there it has the backups' claim
   measured first, with the set's name: 2 minutes at most for that run's
   answer, and 15 minutes at most in all where another run has to end first,
   a backup holds the claim, or the run cannot be made (the `Restore`
   condition is `Unknown`, `Waiting`, meanwhile, and says what it waits for;
   the request is not answered yet; taking the request away takes the
   condition with it). The version rule, against the version that runs
   (`status.currentVersion`, never `spec.version`, which may still wait for
   its backup; on a first install, the tag rendered):

   | the set's version | the platform's | the restore |
   |---|---|---|
   | a release (`v0.5.0`, `v0.5.0-rc.2`) | the same release or a newer one | goes on |
   | a release | an older release | is refused (`NewerVersion`) |
   | any other tag (`latest`, `0.5`, a build's) | the same tag | goes on |
   | anything else: no `backup.json`, a release against another tag, two different tags | | is refused (`VersionNotComparable`), unless `zaentrum.io/restore-any-version` holds the set's name |

   Releases are compared as version numbers are: `v0.10.0` is newer than
   `v0.9.0`, and `v0.5.0-rc.2` older than `v0.5.0`. A set made before sets held
   `backup.json` has no version, so it needs the annotation. A claim that is
   not there or not bound to a volume yet is refused as `NoClaim`, a set the
   claim does not hold as `NotOnClaim`, a claim that could not be read as
   `ClaimUnreadable`: nothing stops. Each set
   in `status.backup.sets` says what the rule says of it now, `versionRule`
   (`ok`, `newer`, `not-comparable`). To restore a set whose version cannot be
   compared all the same, name it in the annotation and ask again with a new
   value:

   ```sh
   kubectl -n zaentrum annotate zaentrum zaentrum --overwrite \
     zaentrum.io/restore-any-version=2026-10-04T00-00-05Z \
     zaentrum.io/restore-request=2026-10-04T00-00-05Z#2
   ```

   The operator reads the annotation and never writes or removes it: it lifts
   the rule for every later request of that set until you remove it. It never
   lets a set of a newer release be restored: update the platform first.
2. stops every client of the database — chino-api, katalog-api,
   katalog-manager-api, keycloak, portal-api, and the pipeline's workers and
   katalog-ingest, which write through katalog-manager-api — and suspends the
   backups (`result: Stopping`; the phase is `Restoring`, the platform is
   down meanwhile);
3. once none of their pods is left and no backup runs, starts
   `postgres-restore-<suffix>` ([`files/postgres-restore.sh`](platform/chart/files/postgres-restore.sh),
   `result: Running`), which makes sure the dump is whole — the directory is
   there, `SHA256SUMS` names `globals.sql`, a dump of every database and
   `backup.json` where the set has one, and nothing else is beside them,
   every checksum matches, `pg_restore` reads each dump — and **refuses**,
   changing nothing, when it is not; waits for any other session to leave the
   databases; makes the roles of the dump the Postgres lacks (never the
   superuser, whose password stays Secret `zaentrum-db`'s); recreates each
   database from its dump, stopping at the first error; and checks each holds
   the tables its dump lists;
4. with the bundled Keycloak, **brings it in step with this install's
   Secrets**, in the same Job's second container
   ([`files/restore-identity.sh`](platform/chart/files/restore-identity.sh)),
   while the platform's Keycloak is still stopped. Keycloak's own recovery
   (`kc.sh bootstrap-admin`) makes a temporary admin from the database's
   credentials alone; with it, in a Keycloak on the pod's loopback,

   | what | gets |
   |---|---|
   | Keycloak's own admin, in the realm `master` | the password of Secret `zaentrum-keycloak-admin`; it is made where the set has none of that username |
   | the client `zaentrum-manager` | the secret of Secret `zaentrum-keycloak` |
   | the self-test's account, `zaentrum-verify` | the password of Secret `zaentrum-verify` |
   | the demo user, `demo`, while nobody has changed its password | the password of Secret `zaentrum-demo-user` |
   | the first administrator, `admin`, while nobody has used the one-time password | the one-time password of Secret `zaentrum-keycloak-admin` |

   and the temporary admin is removed. What is so already is not written.
   Every other account keeps the password the set holds. An account that has
   one of these names and is not the platform's is left as it is: an account
   of the realm `master` that Keycloak did not mark as its own admin
   (`is_temporary_admin`), where this install's password does not sign in to
   it, fails the restore, and the message says to name another username in
   Secret `zaentrum-keycloak-admin`; for a `demo` or `zaentrum-verify` a person made,
   and for a `demo` with another password, the message says that it was left.
   A password counts as another one if it is newer than Keycloak's first admin,
   which Keycloak makes right after it imported the realm; where that admin is
   gone from the set, `demo` and `admin` are left.

   Nor does the step change a password it cannot: the message names each account
   that **keeps the password of the set**, which whoever knows it can go on
   using. That is Keycloak's own admin of another username than this install's
   (remove it in Keycloak's console if nobody needs it), an account of the table
   whose Secret holds no password here, and `zaentrum-verify`, `demo` or `admin`
   where the realm's password policy refuses this install's, with the policy's
   reason. A policy the password of Keycloak's own admin does not meet fails the
   restore, as the operator's jobs sign in with it.

   A step that is killed can't remove its temporary admin, named
   `zaentrum-restore-` and 16 hexadecimal digits, whose password was only ever in
   that pod. Once it can sign in, the realm Job removes every account of the realm
   `master` of exactly that form, and says so;
5. reads the result — `Succeeded`, `Refused` (nothing was changed) or
   `Failed` (one database may already be restored, or all of them and Keycloak
   is not in step: the message says which; restore again) — and starts the
   clients again; after a success or a failure the realm Job runs again over
   the restored realm. After a failure the dumps made before it are held back
   ("After a restore that failed", above).

`status.backup.restore` and the `Restore` condition say where it is; a
refusal's cause is the condition's reason: `NewerVersion`,
`VersionNotComparable`, `NoClaim`, `NotOnClaim`, `ClaimUnreadable`, and
`Refused` for the rest; a refusal ends with "; nothing was changed", kept
whole however long its reason is. A request is answered once: to restore the same dump again, give it a
value of its own, `2026-10-04T00-00-05Z#2`. A value that names no dump,
external databases, and what the version check refuses are refused at once,
before anything stops. A restore waits for a database copy
(`spec.storage.postgres.migrate`) to end, and neither a verification nor a
realm run starts while one runs. What was written after the dump was made is
gone once it is restored.

With plain Helm, the same in two upgrades: `--set backup.restore=<dump>`
stops the clients, suspends the backups and runs the restore as a post-upgrade
hook (`kubectl logs job/postgres-restore`); an upgrade without it starts them
again.

**What a backup does not hold.**

- *The platform's Secrets* — `zaentrum-db`, `zaentrum-keycloak`,
  `zaentrum-keycloak-admin`, `zaentrum-demo-user`, `zaentrum-people` and
  `zaentrum-stream-signing`. A restore keeps those of the install it runs in,
  and with the bundled Keycloak brings the restored realm in step with them
  (above, and the realm Job for `zaentrum-people`). So restoring into a new
  install — another cluster, a re-created appliance — doesn't lock its Jobs out
  without the Secrets of the one that made the dump. The pass key,
  `zaentrum-portal-pass`, needs no keeping either: a new install signs with a
  new one, and an addon reads its public half again. To have the new install
  keep the old one's Secrets all the same, keep them once, somewhere safe, as
  you would the dumps, which hold the realm's password hashes and client
  secrets:

  ```sh
  kubectl -n zaentrum get secret zaentrum-db zaentrum-keycloak zaentrum-keycloak-admin \
    zaentrum-demo-user zaentrum-people zaentrum-stream-signing -o yaml > zaentrum-secrets.yaml
  ```

  Into a new install: create the namespace; to keep the Secrets, apply them
  (drop `ownerReferences`, `uid` and `resourceVersion` first) before the
  Zaentrum, so the operator finds them and makes none; bring the claim with the
  dumps along (`spec.backup.claimName`); once the platform is up, restore. With
  `secrets.external` they are yours already.
- *The media library.* It lives on the `media` volume: back that up as you
  back up your files. The packaged streams beside it are made again by the
  pipeline.
- Kafka's topics and Valkey's cache, which the platform makes again.

### The volumes, measured (`status.storage`)

The operator measures each claim the platform uses: the library's, the
backups' and the event broker's each with a Job of its own,
`zaentrum-measure-{volume}-{five characters}` (label `zaentrum.io/measure`),
which mounts the claim read-only, and the databases' through the library's
Job, which asks the bundled Postgres. It does so every hour, the backups'
claim after each backup, and all at once for a `zaentrum.io/storage-request`
value it has not answered yet:

```sh
kubectl -n zaentrum annotate zaentrum zaentrum --overwrite \
  zaentrum.io/storage-request="$(date +%s)"
```

`status.storage` lists each claim with the size it asks for and, once
measured, the filesystem's size, what is free and when; `request` is the value
answered last. `status.backup.sets` lists the sets on the backups' claim, and
the condition `StorageMeasured` says what was found, or why not.

The backups' claim has one reader or writer at a time. While a backup runs or
may start, its run waits, and a request is answered without it, as
`StorageMeasured` says. While a run reads it, the schedule stands still, and a
backup asked for, the backup before an update and a restore wait: for 10
minutes at most, the run's deadline, and the 30 seconds of its pod's grace. A
run that has not ended by then, as on a node that is gone, is removed and
counted as failed, and holds nothing from then on; its pod may still read on
that node. To end a run that hangs sooner, delete its Job:

```sh
kubectl -n zaentrum get jobs -l zaentrum.io/measure
kubectl -n zaentrum delete job {name}
```

### Further volumes for libraries (`spec.storage.libraryVolumes`)

Beside the media library's own claim, `media`, the catalog may keep a
library's folders on up to 8 further volumes, each a claim that exists in the
platform's namespace; the chart makes none:

```yaml
spec:
  storage:
    libraryVolumes:
      - name: archive
        claimName: media-archive
```

Each is mounted at `/var/lib/katalog-volumes/<name>` in every workload that
mounts the media library (katalog-manager, the pipeline's workers, and
read-only in chino-stream and the live worker). katalog-manager is told them
in `LIBRARY_VOLUMES` (`archive=/var/lib/katalog-volumes/archive`), and
chino-stream (`MEDIA_ROOT`) and the live worker (`LIVE_WORKER_MEDIA_ROOTS`)
as roots after the library's. A chino-stream from before it took several
roots reads them as one folder, and plays no original: list a volume once the
platform's version has one that does.

Each of these workloads is told in `MEDIA_VOLUMES` where it has every volume,
the media library's own by the name `media`:
`media=/var/lib/katalog,archive=/var/lib/katalog-volumes/archive`. A service
finds a file named by its volume and its path on it (`archive:/movies/…`) by
this table, which is made from what the mounts are made from; without a further
volume it is `media=/var/lib/katalog`.

An addon's chart reads the further volumes' claims in
`zaentrum.media.storages`, a list of `{name, claimName}`, beside the library's
own in `zaentrum.media.claimName`, and its pods may mount them:

```yaml
{{- range .Values.zaentrum.media.storages }}
- name: storage-{{ .name }}
  persistentVolumeClaim: { claimName: {{ .claimName | quote }} }
{{- end }}
```

It has the volumes that are mounted, not those left out, and the key is not
there while there is none. A volume that comes or goes changes every addon's
values, and so starts its pods again.

The operator reads the claims on every pass and leaves out one the workloads
could not mount, so that it keeps none of them from starting: a claim that is
not there, is being deleted, is not bound yet or has lost its volume, is
`ReadWriteOncePod` or is a block device. It also leaves out one that is only
`ReadOnlyMany`, as titles are written there, and the platform's own claims (the
media library's, the database's, the backups', the event broker's) and an
addon's. The condition `LibraryVolumes` is true (`Mounted`) when every volume
listed is mounted, and else false (`ClaimNotFound`), naming the claims and why.
A volume that comes or goes starts those workloads again, and stops an encode
that runs.

With a volume mounted, the Deployment of katalog-manager's API is updated by
`Recreate`: one instance of the catalog runs at a time, and it does not answer
while an update starts the new pod. Where a mounted volume's server is away
during an update, the catalog stays down until the server is back or the volume
is taken off the list.

Taking the last volume out updates side by side again: the new instance has no
access to that storage. An old one that hangs on it could never end, so waiting
for it would keep the catalog down.

- A claim whose storage class binds on first use (`WaitForFirstConsumer`) stays
  `Pending`, as no workload names it before it is bound: bind it first with a pod
  of its own that mounts it once.
- Deleting a listed claim takes effect at once: the workloads let go of it on
  the operator's next pass, a running encode stops, and the claim is gone.
- A bound claim whose server is away is still mounted, and keeps the workloads
  that mount it from starting until the server is back or the volume is taken
  off the list.

The operator cannot tell where a volume can be reached from: every one of the
workloads mounts every volume, so where they run on several nodes a claim has
to be `ReadWriteMany`. One that is `ReadWriteOnce` keeps those on another node
from starting. Nor can it tell that two claims are one NFS export, which must
not be mounted twice in one pod: the kubelet may never finish.

### The originals' disk (`MEDIA_ROOTS`)

The pipeline's workers are told in `MEDIA_ROOTS` where the originals lie, so
that they can wait for a disk that is away instead of failing its titles:

```
/var/lib/katalog/media:/var/lib/katalog
```

and `/var/lib/katalog-volumes/<name>` for each further volume. A worker that
reads it takes a root that is missing, empty or unreachable for not ready, and
judges a file by the deepest root it lies under. The chart sets it for the
analyzer, the transcoder and the packager; an image that does not know the
variable ignores it. Empty means nothing but what a system puts in a folder
itself, names that begin with a dot among them.

| Where the original lies | Its root | Waited for while |
|---|---|---|
| `media/` (the legacy layout) | `media/` | `media/` is missing or empty, the packages beside it or not |
| elsewhere on the media volume: a library's folder, and the v2 layout's `.work/incoming`, `movies/` and `series/` | the volume | the volume shows nothing |
| a further volume | that volume | it is missing or empty |

- An empty folder holds up only a title whose file the catalog has under it, so
  a fresh installation waits for nothing. A title whose file was taken away by
  hand, the last one in `media/` or on a further volume, is waited for too, and
  the titles queued behind it with it: put something in that folder.
- The arrivals are no root of their own: with the v2 layout they are empty once
  everything is packaged.
- A folder on the media volume that is a disk of its own, other than `media/`,
  is not noticed while it is away: its titles fail as files that are gone.
- With the v2 layout, a volume that holds nothing but `.work/` shows nothing,
  and its titles are waited for although they are there. The catalog writes a
  title's record under `movies/` or `series/` before the title is analyzed, so
  this takes a new library whose first record could not be written.

### Automations (`spec.automations`)

The switch of the platform's automations
([operations](https://github.com/zaentrum/zaentrum/blob/main/spec/portal/operations.md#the-switch-in-the-resource)).

| Field | Values | Left out |
|---|---|---|
| `enabled` | `true`, `false` | `false`: the runner is off |
| `runsKeptDays` | 7 to 365 | 90 |

portal-api is given what the resource sets (`PORTAL_AUTOMATIONS_ENABLED`,
`PORTAL_AUTOMATIONS_RUNS_KEPT_DAYS`) and nothing else, and starts again when one
of the two changes. The chart's values have the same names and ranges
(`automations.*`). A new install's resource says `enabled: true` (the sample
`Zaentrum`, which the appliance boots); the operator never writes the field, so
an update leaves a resource as it is, with it or without. Under plain Helm set
`automations.enabled` yourself.

### The platform's time zone (`spec.timeZone`)

| Field | Values | Left out |
|---|---|---|
| `timeZone` | a name of the time zone database, such as `Europe/Zurich`; at most 64 characters | `UTC` |

A schedule and a time of day are read in it
([operations](https://github.com/zaentrum/zaentrum/blob/main/spec/portal/operations.md#the-switch-in-the-resource)).
portal-api is given it where it is set (`PORTAL_TIME_ZONE`) and starts again when
it changes. It judges whether the name exists: the resource and the chart check
its characters alone. The chart's value is `timeZone`. It is not the backups'
zone, `spec.backup.timeZone`.

### The media pipeline (`spec.pipeline`)

`features.pipeline` runs the workers that make a title playable everywhere:
the analyzer, the transcoder, the packager and katalog-ingest. `spec.pipeline`
says how:

```yaml
spec:
  features: { pipeline: true }
  pipeline:
    encoder: gpu               # gpu | cpu
    ladder: ""                 # e.g. "source,720p" (the transcoder's LADDER)
    extraLadder: ""            # e.g. "source:hevc" (the transcoder's EXTRA_LADDER)
    segmentSeconds: 6          # 1..30 (SEGMENT_SECONDS of both workers)
    surroundAudio: "off"       # off | eac3 | ac3
    hlsSubtitles: false
    preferredLanguages: []     # e.g. [de, en]
```

| Field | Default | |
|---|---|---|
| `encoder` | `gpu` | `gpu`: NVENC — the transcoder asks for `nvidia.com/gpu: 1` and is placed on a node labelled `nvidia.com/gpu.present=true`, tolerating the GPU taint, as before this field existed. `cpu`: libx264/libx265 on any node, no GPU asked for, tolerated or looked for, the transcoder asking for 500m CPU and 1Gi (limits 4 CPUs, 8Gi) |
| `ladder` | one rendition a title | extra renditions, `<source\|NNNp>[:<hevc\|h264>][:<maxrate>]` separated by commas; `source:hevc` is HEVC only, one rendition at the source's size, on the CPU too; checked by the CRD, as the transcoder would refuse a typo at its start |
| `extraLadder` | 720p and 480p H.264 | the ladder for a title's extras (trailers, featurettes), written and checked as `ladder` is; `source:hevc` packages extras like titles, HEVC only |
| `segmentSeconds` | the workers' 6 | the HLS segment length and the transcoder's keyframe interval |
| `surroundAudio` | off | a 5.1 rendition beside each surround track's stereo one; leave it off until chino-stream keeps it from players that cannot decode it |
| `hlsSubtitles` | false | name the WebVTT renditions in the HLS master; the clients draw the sidecars themselves |
| `preferredLanguages` | the catalog's language list | the order the default audio track is picked in |

An empty field is not passed on, so each worker keeps its own default and an
install that sets nothing renders its workers exactly as before. Either
encoder passes through HEVC every device decodes — Main or Main 10, 4:2:0, up
to 10-bit — which costs a remux; on the CPU so does H.264 a browser decodes
(8-bit 4:2:0, up to High), unless `ladder` is `source:hevc`. Anything else
(MPEG-2, VC-1, AV1, 10-bit H.264) is an encode: minutes on NVENC, hours a
title with x265 on a few cores, one title at a time. The packaged streams live
beside the library on the `media` volume, about as large again as what they
were made from, and more with a ladder.

### Live encodes (`spec.liveWorker`)

What chino-stream encodes while a title plays — a video rung for a client
that decodes none of the package's, an original's audio, an embedded
subtitle — the live worker can make instead, segment by segment: a supervisor
of warm worker processes, one per encode slot, on a GPU, so that an encoder
that crashes, runs away or is killed for memory costs a retry and never
reaches the stream origin (ADR-0013 of the platform, phase 1).

```yaml
spec:
  liveWorker:
    enabled: true
    mode: "off"              # off | shadow | on (quote off)
    slots: { gpu: 4, cpu: 2 }
    resources: {}            # the container's
    gpu:
      enabled: true
      nodeSelector: {}       # empty: nvidia.com/gpu.present: "true"
      tolerations: []        # empty: the nvidia.com/gpu NoSchedule taint
```

| Field | Default | |
|---|---|---|
| `enabled` | `false` | the Deployment and the Service `live-worker` (`ghcr.io/zaentrum/live-worker` at `spec.version`, digest-pinned as the platform's other images), the Secret `zaentrum-live-worker` with its token, and chino-stream's `LIVE_WORKER_URL` (`http://live-worker`), `LIVE_WORKER_MODE` and `LIVE_WORKER_TOKEN`. Off, chino-stream renders as before |
| `mode` | `off` | chino-stream's `LIVE_WORKER_MODE`. `off`: every session on chino-stream's own ffmpeg, the worker running without traffic. `shadow`: chino-stream serves as with `off` and asks the worker for the same segments at prefetch priority, checking and dropping what comes back. `on`: new on-the-fly sessions go to the worker; a session keeps the pipeline it began on whichever way the mode turns |
| `slots.gpu` | `4` | `LIVE_WORKER_GPU_SLOTS`: video encodes at once, a hardware encode session each; the pods sharing a GPU, the transcoder's included, must stay within its session limit together (8 on current consumer drivers). 0: video in the CPU slots |
| `slots.cpu` | `2` | `LIVE_WORKER_CPU_SLOTS`: audio and subtitle jobs at once (video too without GPU slots) |
| `resources` | the transcoder's on the GPU (requests 1 CPU, 2Gi, limits 4 CPUs, 8Gi, `nvidia.com/gpu: 1`); without it requests 500m and 1Gi, limits 4 CPUs and 8Gi | the container's resources; with the GPU, `nvidia.com/gpu: 1` is added where they name none, in requests and limits alike |
| `gpu.enabled` | `true` | placed as the transcoder is with `pipeline.encoder: gpu` — `nvidia.com/gpu`, the toleration and the node selector — with the CUDA backend and `NVIDIA_DRIVER_CAPABILITIES=all` (the driver's Vulkan, which HDR tone mapping on the GPU runs on). `false`: nothing asks for, tolerates or looks for a GPU, and video is encoded on the CPU, slowly |
| `gpu.nodeSelector` | `nvidia.com/gpu.present: "true"` | the CR's own in place of the transcoder's, not merged with it |
| `gpu.tolerations` | the `nvidia.com/gpu` `NoSchedule` taint | the CR's own in place of the transcoder's |

The worker mounts the library read-only at `/var/lib/katalog`, as
chino-stream does, and takes the sources chino-stream names under it
(`LIVE_WORKER_MEDIA_ROOTS`). It runs one pod at a time (`Recreate`): a new pod
beside the old would hold its encode sessions on top of the old one's. Turn it
on in steps: `enabled` with `mode: "off"` (the worker deployed, `/readyz` and
its metrics checked), then `shadow`, then `on`; back to `off`, new sessions
play on chino-stream's ffmpeg again while those pinned to the worker go on
there. Turned off, its Deployment and Service go with the next pass; the token
stays, as every Secret does.

### A broker shared with other instances (`spec.eventStreaming`)

The services and the pipeline's workers pass their events through Kafka: the
platform's own single-node broker by default, or a broker several instances
share, each with topics, consumer groups and a broker user of its own:

```yaml
spec:
  eventStreaming:
    mode: external                      # bundled | external
    bootstrap: kafka.example.org:9093   # the shared broker's bootstrap servers
    certSecret: kafka-mtls              # the instance's broker user, for mTLS
    topicPrefix: tenant.                # the instance's topics
    groupPrefix: tenant-                # the instance's consumer groups
```

| Field | Default | |
|---|---|---|
| `mode` | `bundled` | `external`: no bundled broker (`features.kafka` is ignored); the platform connects to `bootstrap` |
| `bootstrap` | | the broker's bootstrap servers; required with `external` |
| `certSecret` | plaintext | with `external`, a Secret in the platform's namespace with `user.crt`, `user.key` and `ca.crt`: the instance's broker user |
| `topicPrefix` | `stube.` | the start of every topic the platform names |
| `groupPrefix` | none | the start of every consumer group the pipeline's workers, the catalog enricher and portal-api's reader of facts consume in |

On a shared broker every instance needs a topic prefix and a group prefix of
its own, and a user whose ACLs allow its own topics and groups — on those
prefixes, typically — and nothing of another's. A group two instances share is
led by one member, which cannot see the other instance's topics: the other's
workers are assigned no partition and process nothing, and nothing says so.
With `groupPrefix: tenant-` the groups are

| Deployment | Variable | Group |
|---|---|---|
| analyzer | `KAFKA_GROUP_ID` | `tenant-analyzer-workers` |
| transcoder | `KAFKA_GROUP_ID`, `EXTRAS_GROUP_ID` | `tenant-transcoder-workers`, `tenant-transcoder-extras` |
| packager | `KAFKA_GROUP_ID`, `EXTRAS_GROUP_ID` | `tenant-packager-workers`, `tenant-packager-extras` |
| katalog-manager-api | `KAFKA_ENRICHER_GROUP` | `tenant-katalog-enricher` |
| portal-api | `PORTAL_AUTOMATIONS_GROUP` | `tenant-portal-automations` |

and without it the same names without `tenant-`, as before the field existed.
portal-api is given its variable only where there is a prefix, with automations
on or off; without one its own default is `portal-automations`.
chino-api's and katalog-manager-api's other groups are each pod's own, named
after the pod. So is the group of portal-api's event view,
`portal-event-tap-<pod>`: it carries no prefix, and the broker's ACLs have to
allow it by its own name.

`groupPrefix` has no default, so an instance that already consumes keeps its
groups and their committed offsets. Setting it moves the workers to groups
that have none: they start at the earliest offset the topics retain (the
workers' `auto.offset.reset=earliest`), and every event the topics still hold
is handled again. Set it before an instance first consumes, or while its
topics hold little.

### Sign-in redirects, and the realm Job

The clients people sign in through return only to the platform's own origins
— derived from `hostname` and the routing (`z.realmClients`) — and allow only
the flows their apps use, each a public client with PKCE (S256):

| Client | Who signs in | Flows | Redirect URIs | Post-logout |
|---|---|---|---|---|
| `chino-web` | the web app | code, device | `<origin>/auth/callback` | `<origin>` |
| `zaentrum-web` | the portal and the catalog consoles | code | `<origin>/portal/`, `/katalog/`, `/katalog-manage/` + `auth/callback` | `<origin>` + those bases |
| `chino-mobile` | the phone and tablet apps | code | `io.github.zaentrum.chino:/oauth/callback`, `cloud.nalet.chino:/oauth/callback` and those of `identity.mobileRedirectUris` | its redirects |
| `chino-tv` | the Android TV and Tizen apps | device | none | |
| `zae` | the command line | code, device | `http://127.0.0.1/*`, `http://localhost/*` | its redirects |

The apps learn which client is theirs from chino-api's `GET /api/config`
(`oidcClientId.web`, `.tv`, `.mobile`, `.portal`) and use chino-api's default,
`chino`, only where it names none. The bundled realm has no `chino`, so a
bundled install names `chino-tv` and `chino-mobile` there
(`spec.identity.tvClientId` / `mobileClientId` name others). With an external
provider they are named only when those fields are set: give your provider a
public client with the device grant and PKCE for the TV apps, and one with the
authorization code, PKCE and the redirect `cloud.nalet.chino:/oauth/callback`
— exactly that string; a wildcard does not cover it — for the phone apps, with
the published app's own, `io.github.zaentrum.chino:/oauth/callback`, beside it;
both with `offline_access` and an audience mapper for `identity.audience`; or one
`chino` client that does all of it. The CLI's client, `zae`, needs that
audience mapper too where it is there — portal-api forwards an admin's
requests to chino-api with the admin's bearer — and, where your clients map
a person's rights (`libraries`, `max_rating`, `downloads`, `max_height`,
`max_streams`), those mappers with it.

A phone app signs in through its own redirect URI, its app id and
`:/oauth/callback`, where `/api/config` names it (`oidcRedirectUris.mobile`), and
through `cloud.nalet.chino:/oauth/callback` where it doesn't. With the bundled
realm the two of the table are registered, and `spec.identity.mobileRedirectUris`
adds a fork's; chino-api names one once the realm has it, that is once the realm
Job of the render that registers it has succeeded. So it is on a new install
too, as the import skips a realm that exists, and after a restore, which brings
back the realm of its dump. Until then the apps sign in through
`cloud.nalet.chino:/oauth/callback`.

With an external provider, or a client of your own in `mobileClientId`, chino-api
names only what `mobileRedirectUris` lists, and at once: register a URI with the
client first, then list it there. The published app's own is no exception:
register `io.github.zaentrum.chino:/oauth/callback` and list it, or the app goes
on signing in through `cloud.nalet.chino:/oauth/callback`. To take a URI away,
take it off the list first, and off the client once chino-api runs without it.
The list takes at most 8, each an app's id and `:/oauth/callback`, of at most 255
characters.

`<origin>` is the public URL, plain `http` beside it where OpenShift Routes
serve the host (they allow it), and for `chino-web` also `https://<hosts.chino>`
in subdomains routing. Web origins are those origins. A new realm gets them
from the import. A realm that exists keeps what was imported when it was made,
so the operator runs the chart's realm Job, `zaentrum-realm-<suffix>`
(`templates/realm.yaml`, `files/realm-config.sh`), whenever what it sets
changes — and once a day besides, as a run's Job is kept a day — while Keycloak
is available, never beside a verification run. It sets exactly those lists
and the flows above with `kcadm` — public, which of the authorization code,
the implicit flow, the password grant and the device grant are on, and the
PKCE method, each as the realm import has it — nothing else of a client, and
leaves alone what is already so. A client the realm lacks, one imported before
the chart had it or deleted since, it makes from the realm import's own
representation. `RealmConfigured` reports its summary, or why it failed; a
failed run is tried again after ten minutes.

The same run retires a password every bundled install once shared: a realm
imported without Secret `zaentrum-demo-user` gave its `demo` user the
password `${DEMO_USER_PASSWORD}`, the placeholder itself. If `demo` still
signs in with it, it gets the Secret's password (the operator makes the Secret
unless secrets are external), or is disabled where there is none. A `demo`
user with a password of its own is left alone.

It also removes a temporary admin a restore left in Keycloak's realm `master`
([Restoring](#backups-of-the-bundled-postgres-specbackup), step 4).

### People, and their rights

One account per person: an admin adds people on the portal's People page and
sends each an invite link, where they choose their own password (zaentrum-
portal). portal-api does it through one client of the bundled realm,
`zaentrum-people` — confidential, the client credentials grant and no other
way in — whose service account holds `view-users`, `query-users` and
`manage-users` of `realm-management`, and nothing else: never `realm-admin`,
`manage-realm` or `manage-clients`. Its secret is `client-secret` in Secret
`zaentrum-people`; the realm import carries none (Keycloak makes one nobody
knows) and the realm Job sets the Secret's. portal-api reaches Keycloak
in-cluster (`http://keycloak:80/auth`), never through the public host.

The realm Job keeps it so in a realm that exists: it makes the client as the
import makes it when the realm lacks it, sets how it signs in as the import
says, sets the Secret's secret, and gives its service account exactly those
three roles — a role granted by hand, `realm-admin` or a realm role, goes
again with the next run. Without the Secret it says so in `RealmConfigured`,
and the People page says it is not set up. `manage-users` may change any
user of the realm, the realm's own administrators too; portal-api refuses to
touch an account that holds a `realm-management` role (the first `admin`), so
an admin of the platform cannot make themselves one of Keycloak's.

A person's **rights** are user attributes, each seen and changed by an admin
alone, and claims of the same names in the access token:

| Attribute and claim | In the user profile | Mapper | The claim |
|---|---|---|---|
| `libraries` | several values, each a library id: 1 to 32 lowercase letters, digits and hyphens, starting with a letter | `libraries` | a list of strings |
| `max_rating` | a whole number from 0 to 21, an age | `max-rating` | a whole number |
| `downloads` | one value, `false` | `downloads` | `false` |
| `max_height` | one value of `480`, `720`, `1080`, `2160` | `max-height` | a whole number |
| `max_streams` | a whole number from 1 to 10 | `max-streams` | a whole number |

The realm's user profile declares them — Keycloak keeps no attribute its
profile does not declare — and every client whose tokens chino-api takes
(`chino-web`, `chino-tv`, `chino-mobile`, `zaentrum-web` and `zae`) maps them
into its access tokens. No attribute, no claim: no limit. The same five
clients also put the time of the sign-in there, `auth_time` (mapper
`auth-time`, seconds since 1970), from the sign-in's own session (the note
`AUTH_TIME` Keycloak keeps with it), so a token an app renewed carries the
time the person signed in with their password, not the time of the renewal:
chino-api lets a sign-in of the last 5 minutes stand in for an account's code.
It goes into the access token alone, never the ID token: the web apps' OIDC
library compares each renewed ID token's `auth_time` with the one it stored,
and fails the renewal where they differ. The imported realm has no client
scope `basic`, which would carry it. Those five, and no other client, also put
chino-api's audience, `chino`, into their access tokens — the CLI's too, so
that what portal-api forwards to chino-api with an admin's bearer, deleting
someone's data among it, is taken there. The realm Job declares each
attribute the profile lacks at its end; of one the profile declares otherwise
it sets the validations, who may see and change it, whether it takes several
and that it is not required, keeping its display name, annotations and group;
every other attribute stays as it is. It puts each mapper on each of those
clients — the rights first, so that no run leaves a client with the audience
and without the rights — and sets in place one whose config differs. One of
another kind it makes anew, and takes the audience off that client before,
so that a make that fails leaves tokens chino-api refuses rather than ones
without the right; the audience comes back last. It leaves every other mapper
and every account as it is. It also turns off the
required action `VERIFY_PROFILE`, which would stop a person without an email
or a last name at sign-in to ask for them, and gives a realm without a
password policy the import's, `length(8) and notUsername and notEmail`.

**Deleting an account.** chino-api's `DELETE /api/v1/me` deletes the
signed-in person's data and asks portal-api to delete their account, with
`deletion-token` and the person's own bearer; an admin deleting someone on
the People page has portal-api ask chino-api for that person's data the same
way, with the admin's bearer. Both read the token from Secret
`zaentrum-people`, optionally.

With `secrets.external` (the demo) whoever makes the Secrets makes
`zaentrum-people` too, both keys random. With an external provider none of
this exists: the People page says people live in that provider.

### The admin console

Keycloak's admin console and admin API are not on the public host: the Routes
and the Ingress send only `/auth/realms` (login, account, device and OIDC
endpoints) and `/auth/resources` to Keycloak. Reach the console through a
port-forward, signed in as the bootstrap admin:

```sh
kubectl -n zaentrum port-forward svc/keycloak 8080:80
kubectl -n zaentrum get secret zaentrum-keycloak-admin -o jsonpath='{.data.username}' | base64 -d; echo
kubectl -n zaentrum get secret zaentrum-keycloak-admin -o jsonpath='{.data.password}' | base64 -d; echo
open http://localhost:8080/auth/admin/
```

In the master realm's console, the realm `zaentrum` — its users, its clients
— is one switch away; the realm's own console (`/auth/admin/zaentrum/console/`)
signs in on the public host and does not work through the port-forward. On
the all-in-one appliance, publish `127.0.0.1:8080:8080` and port-forward with
`--address 0.0.0.0` inside it (`deploy/allinone/README.md`).

The console and its sign-in live at `http://localhost:8080/auth` then:
`KC_HOSTNAME_ADMIN` points the console there, and the realm Job sets the master
realm's frontend URL to the same, so its sign-in pages stay on the
port-forward too. Use local port 8080. `spec.identity.exposeAdminConsole: true`
publishes `/auth` whole on the public host instead, as before, and the realm
Job unsets the master realm's frontend URL again.

## Addons (`ZaentrumAddon`)

A second, isolated reconciler installs a standard Helm chart next to the
platform, one namespaced `ZaentrumAddon` per addon (`internal/addon`,
`internal/controller/zaentrumaddon_controller.go`). The chart is fetched,
rendered in memory, checked against guardrails and applied with server-side
apply as field manager `zaentrum-addon`; an addon error never touches the
platform phase.

### Trust boundary

An addon chart is **untrusted input**. The operator, not the chart, decides what
may run:

- Only a small set of namespaced kinds; pods run non-root, no host namespaces,
  no privilege escalation, no control-plane placement, no escape-hatch security
  context, and no ServiceAccount token unless the chart opts in.
- A rendered object may only reference the platform Secrets/ConfigMaps the chart
  itself renders, plus the ones the platform hands the addon in the reserved
  `zaentrum` values (events TLS secret, image pull secrets). Secret `type`
  `kubernetes.io/service-account-token` and the `service-account.name/uid`
  annotations are refused, so a chart cannot mint a platform SA's token.
- `valuesFrom` may read only the addon's **own** values objects
  (`zaentrum-addon-<name>-*` labelled `zaentrum.io/addon=<name>`), so the
  operator's cluster-wide read access cannot be turned into a confused deputy.
  A chart may render nothing named `zaentrum-addon-*`, so it cannot squat any
  addon's values or generated Secret names.
- Render errors report only a location, never the chart-controlled message body,
  so a secret input cannot be echoed back through `status`.
- Chart fetch (https + OCI, redirects included) refuses loopback, link-local,
  the cloud-metadata addresses and the in-cluster API server (SSRF), checked at
  the dialer so DNS rebinding cannot bypass it.
- A chart renders no NetworkPolicy. The kill switch of the pods it assigns to
  the platform VPN is the operator's to render
  ([below](#the-platform-vpn-specvpn)).

The chart-rendered `portal-api` Role is granted `secrets` **create only**. Each
secret write creates a new immutable Secret (`generateName`
`zaentrum-addon-<addon>-values-`, labelled `zaentrum.io/addon=<addon>`) and
repoints the addon's `valuesFrom` at it; `portal-api` never reads, patches or
deletes a Secret. The operator collects values Secrets nothing references any
more (after a 10-minute grace for the create-then-update) and sweeps those of
addons that no longer exist (after an hour). `portal-api` still holds
`deployments` patch, so the namespace remains the trust boundary.

Removing an addon with the annotation `zaentrum.io/keep-values: "true"` keeps its
values and generated Secrets (the operator's `zaentrum.io/addon-values`
finalizer strips their owner references and labels them `zaentrum.io/keep=true`).
Keep relies on the default (background) deletion propagation. If the operator is
no longer running, that finalizer has to be removed by hand for a removal to
finish.

### The platform VPN (`spec.vpn`)

The platform's VPN is a service of its own, WireGuard gateways behind a SOCKS5
proxy Service, which addons use and no platform pod does. The Zaentrum names it:

```yaml
spec:
  vpn:
    proxy: socks5h://vpn.vpn.svc.cluster.local:1080   # socks5:// or socks5h://, a host and a port, nothing else
    clusterCIDRs: [10.42.0.0/16, 10.43.0.0/16]         # the pod and service networks, here k3s's
```

Without a `proxy` the platform has no VPN; with one, `clusterCIDRs` is
required. The CRD checks both, the pair with a CEL rule, and the addon
reconciler holds whatever served the Zaentrum to the same rules: a `spec.vpn`
it refuses fails every addon's plan, as a broken platform value does.
`clusterCIDRs` is all a pod in the VPN may reach directly, the cluster's DNS
included: its Service is in the service network, but a node-local DNS cache
answers on an address of its own, which then joins the list.

- **The value.** Every addon gets `zaentrum.vpn.proxy` in the reserved
  `zaentrum` block: the proxy, `""` without a VPN.
- **The label.** A chart assigns a pod to the VPN with `zaentrum.io/vpn: "true"`
  on the pod template of a Deployment or a Job (the gateways admit only such
  pods) and has its program use `zaentrum.vpn.proxy`. Any other value of the
  label is refused, and so is `"true"` on a platform without a VPN, where the
  pod would have no internet.
- **The kill switch.** For an addon that assigns any pod, the operator renders,
  applies and owns one NetworkPolicy, `zaentrum-addon-<addon>-vpn`. It selects
  the pods labelled `zaentrum.io/addon: <addon>` and `zaentrum.io/vpn: "true"`,
  that addon's pods in the VPN and no other, and, of policy type Egress alone,
  lets them connect to `clusterCIDRs` and nowhere else, on any port. With the
  VPN down such a pod has no internet rather than a way around it. The policy
  is applied before the workloads, so no pod assigned to the VPN starts
  without it, and none starts when it cannot be applied. Once no pod template
  carries the label it is no longer rendered and is pruned like the addon's
  other objects, after the last pod assigned to the VPN has stopped; removing
  the addon removes it with the rest.

A chart whose pods must never run outside the VPN can also require the proxy
in its `values.schema.json`:
`"zaentrum": {"required": ["vpn"], "properties": {"vpn": {"required": ["proxy"], "properties": {"proxy": {"type": "string", "minLength": 1}}}}}`.
An operator from before the VPN, which renders no kill switch, then refuses to
install it, and so does one on a platform without a VPN.

## Build / test

```sh
go build ./... && go vet ./... && go test ./...
helm lint platform/chart && helm lint platform/chart -f platform/chart/values-demo.yaml
../deploy/allinone/build.sh render   # must leave deploy/allinone/manifests unchanged
```

`internal/templates` renders the chart per profile — self-host, the demo's,
a shared-services install — through the operator and as `helm template` and
`helm install` would (a fake cluster answering the chart's lookups);
`internal/controller` runs the reconciler's flows on controller-runtime's fake
client; `install_bundles_test.go` holds the shipped CRD copies and
ClusterRoles to the canonical ones.

The tests read no network. Each package's `TestMain` runs its tests through
`internal/offline`: the published `releases.json`, which a reconciler without
a `ReleasesURL` reads, is answered with the stand-in kept there (stable v0.4.0
and edge latest, which a release does not change); a request for this
machine, the tests' httptest servers, goes through; any other is refused and
fails the run, which names the request and the test that made it.

The CRD is controller-gen v0.16.5 output (`controller-gen crd
paths=./api/... output:crd:dir=config/crd`, `controller-gen object
paths=./api/...`). A few descriptions of the committed copy are shortened by
hand, so a new field's block is spliced into it and copied to
`bundle/manifests`; `build.sh render` carries it into the appliance.
`deploy/operator-install.yaml`'s CRD changes only when it is re-pinned
(`sinceThePin`). Its ClusterRole gains a rule ahead of the re-pin where the
next operator would fail every pass without it, as the addons' NetworkPolicy
rule: the re-pin then needs no new rule.

## Layout

```
api/v1alpha1/            CRD types + deepcopy + scheme
platform/chart/          the platform's Helm chart, embedded (platform/embed.go)
internal/templates/      the chart's renderer (Helm's engine, client-side) + render tests
internal/controller/     the reconcilers: the platform's (server-side apply) and the addons'
internal/addon/          addon charts: fetch, render, guardrails
internal/digest/         image digest pinning
internal/updates/        release channels
internal/offline/        the tests' TestMain: a stand-in releases.json, no other request leaves
config/crd/              generated CRDs
config/rbac/             ServiceAccount + ClusterRole/Binding
config/manager/          operator Deployment + namespace
config/samples/          the example Zaentrum, which the appliance boots
bundle/                  the OLM bundle
Dockerfile               multi-stage, distroless → ghcr.io/zaentrum/operator
```

## Install

Once, as a cluster-admin, from an install manifest — the CRDs, the cluster
RBAC and the controller — then a Zaentrum. A release's (`operator:vX.Y.Z`,
rendered by `scripts/render-release.sh` and attached to the GitHub release)
goes with the `stable` channel; main's pinned one (`operator:sha-<commit>`)
with `edge`:

```sh
kubectl apply -f https://github.com/zaentrum/zaentrum-operator/releases/latest/download/operator-install.yaml
#   or main's: https://raw.githubusercontent.com/zaentrum/zaentrum-operator/main/deploy/operator-install.yaml
kubectl create namespace zaentrum
kubectl apply -f config/samples/zaentrum_v1alpha1_zaentrum.yaml   # or a Zaentrum of your own
kubectl -n zaentrum get zaentrum                                  # PHASE Ready once it is up
```

From a checkout, `kubectl apply -k config` installs the same, its image tag
pinned in `config/kustomization.yaml`; on OpenShift or any OLM cluster, the
bundle in [`bundle/`](bundle).

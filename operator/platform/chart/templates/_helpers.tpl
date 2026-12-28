{{/*
Shared conventions for the zaentrum platform chart. Every service template uses
these so image/issuer/hostAliases/pull-secrets/labels stay consistent.
*/}}

{{/* z.issuerScheme — the scheme the platform derives its URLs with: https
     with a certificate of its own (tls.enabled), else identity.issuerScheme. */}}
{{- define "z.issuerScheme" -}}
{{- if .Values.tls.enabled -}}https{{- else -}}{{ .Values.identity.issuerScheme }}{{- end -}}
{{- end -}}

{{/* z.issuer — the OIDC issuer URL (explicit override, else derived). */}}
{{- define "z.issuer" -}}
{{- if .Values.identity.issuer -}}
{{- .Values.identity.issuer -}}
{{- else -}}
{{- include "z.issuerScheme" . }}://{{ .Values.global.hostname }}/auth/realms/zaentrum
{{- end -}}
{{- end -}}

{{/* z.kcHostname — KC_HOSTNAME for the bundled Keycloak (scheme+host+/auth). */}}
{{- define "z.kcHostname" -}}
{{- include "z.issuerScheme" . }}://{{ .Values.global.hostname }}/auth
{{- end -}}

{{/* z.hostIsIPv4 — "true" where the platform's host is an IPv4 address, four
     numbers of 0 to 255 without leading zeros. Empty: it is a name. */}}
{{- define "z.hostIsIPv4" -}}
{{- if regexMatch "^((25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])\\.){3}(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])$" (toString .Values.global.hostname) -}}true{{- end -}}
{{- end -}}

{{/* z.tlsSecret — the Secret the platform's certificate is in. */}}
{{- define "z.tlsSecret" -}}
{{- .Values.tls.secretName | default "zaentrum-tls" -}}
{{- end -}}

{{/* z.tlsHosts — the hosts the certificate is for, as a JSON list: the
     platform's, and the chino host of subdomains routing. */}}
{{- define "z.tlsHosts" -}}
{{- $hosts := list .Values.global.hostname -}}
{{- if and (eq .Values.routing.mode "subdomains") .Values.routing.hosts.chino -}}
{{- $hosts = append $hosts .Values.routing.hosts.chino -}}
{{- end -}}
{{- toJson $hosts -}}
{{- end -}}

{{/* z.tlsPEM — one PEM of the platform's certificate for the Routes, which
     carry it inline: tls.<value> when the operator passed it, else the
     Secret's <key> (lookup, under helm install/upgrade). Empty without
     tls.enabled, or before the Secret is there: the router's own then.
     Use: (dict "root" $ "value" "certificate" "key" "tls.crt"). */}}
{{- define "z.tlsPEM" -}}
{{- if .root.Values.tls.enabled -}}
{{- $pem := index .root.Values.tls .value -}}
{{- if not $pem -}}
{{- $live := lookup "v1" "Secret" .root.Release.Namespace (include "z.tlsSecret" .root) -}}
{{- if and $live $live.data -}}{{- with index $live.data .key -}}{{- $pem = b64dec . -}}{{- end -}}{{- end -}}
{{- end -}}
{{- $pem -}}
{{- end -}}
{{- end -}}

{{/* z.routeTLS — a Route's tls: edge termination, http as policy says, and
     the platform's certificate when there is one (tls.enabled), else the
     router's. Place under spec: {{- include "z.routeTLS" (dict "root" $ "policy" "Allow") | nindent 2 }} */}}
{{- define "z.routeTLS" -}}
{{- $crt := include "z.tlsPEM" (dict "root" .root "value" "certificate" "key" "tls.crt") -}}
{{- $key := include "z.tlsPEM" (dict "root" .root "value" "key" "key" "tls.key") -}}
{{- if and $crt $key }}
tls:
  termination: edge
  insecureEdgeTerminationPolicy: {{ .policy }}
  certificate: {{ $crt | quote }}
  key: {{ $key | quote }}
{{- with include "z.tlsPEM" (dict "root" .root "value" "caCertificate" "key" "ca.crt") }}
  caCertificate: {{ . | quote }}
{{- end }}
{{- else }}
tls: { termination: edge, insecureEdgeTerminationPolicy: {{ .policy }} }
{{- end }}
{{- end -}}

{{/* z.publicURL — the origin users reach the platform at: https where the edge
     terminates TLS (OpenShift Routes always do; issuerScheme https says a proxy
     in front does), else http. The verification Job checks the platform from
     there, outside-in, the way a user meets it. */}}
{{- define "z.publicURL" -}}
{{- if or (eq (include "z.issuerScheme" .) "https") .Values.routing.provisionRoutes -}}https{{- else -}}http{{- end -}}://{{ .Values.global.hostname }}
{{- end -}}

{{/*
z.secretValue — a value for one key of a Secret the chart renders for a plain
Helm install: what the cluster's Secret already holds (lookup, so an upgrade
never rotates it), else .value, else .length (default 32) random alphanumerics.
Use: {{ include "z.secretValue" (dict "root" . "secret" "zaentrum-db" "key" "password") }}
*/}}
{{- define "z.secretValue" -}}
{{- $have := "" -}}
{{- $live := lookup "v1" "Secret" .root.Release.Namespace .secret -}}
{{- if and $live $live.data -}}
{{- with index $live.data .key -}}{{- $have = b64dec . -}}{{- end -}}
{{- end -}}
{{- if $have -}}{{ $have }}{{- else if .value -}}{{ .value }}{{- else -}}{{ randAlphaNum (.length | default 32) }}{{- end -}}
{{- end -}}

{{/* z.katalogBase / z.katalogManageBase — where the two katalog consoles are
     mounted (their BASE_PATH), which is also where they sign in from. */}}
{{- define "z.katalogBase" -}}/katalog/{{- end -}}
{{- define "z.katalogManageBase" -}}/katalog-manage/{{- end -}}

{{/*
z.mainOrigins — every origin the platform's own host answers on, as a JSON
list: the public URL, and plain http beside it where OpenShift Routes serve the
host (they allow http: insecureEdgeTerminationPolicy Allow, routes.yaml).
*/}}
{{- define "z.mainOrigins" -}}
{{- $origins := list (include "z.publicURL" .) -}}
{{- $http := printf "http://%s" .Values.global.hostname -}}
{{- if and .Values.routing.provisionRoutes (not (has $http $origins)) -}}
{{- $origins = append $origins $http -}}
{{- end -}}
{{- toJson $origins -}}
{{- end -}}

{{/*
z.realmClients — what the bundled realm's clients allow a sign-in to return to,
as JSON: for each client, its redirect URIs, web origins and post-logout
redirect URIs, exactly those of the platform's own origins and paths, and
nothing else. The realm import (keycloak-realm.yaml) writes them into a new
realm; the realm Job (realm.yaml) writes them into one that exists.

  zaentrum-web  the portal at /portal/ and the katalog consoles, which sign in
                as the portal client; each returns to <origin><base>auth/callback
                and, signed out, to <origin><base>
  chino-web     returns to the site root's /auth/callback (it builds it so,
                whatever its base, and the verification signs in the same
                way), on the main host and on the chino host of subdomains
                routing; signed out, to the bare origin
  chino-mobile  the phone and tablet apps' own redirect URIs (z.mobileRedirects)
  chino-tv      the device grant: no redirect at all
  zae           the command line's loopback redirects
"+" as a post-logout value means the client's redirect URIs — what Keycloak
gives a client that names none, and so what an import leaves.
*/}}
{{- define "z.realmClients" -}}
{{- $main := include "z.mainOrigins" . | fromJsonArray -}}
{{- $web := $main -}}
{{- if and (eq .Values.routing.mode "subdomains") .Values.routing.hosts.chino -}}
{{- $web = append $web (printf "https://%s" .Values.routing.hosts.chino) -}}
{{- end -}}
{{- $chinoBack := list -}}
{{- range $web -}}{{- $chinoBack = append $chinoBack (printf "%s/auth/callback" .) -}}{{- end -}}
{{- $portalBack := list -}}
{{- $portalOut := list -}}
{{- range $origin := $main -}}
{{- range $base := list "/portal/" (include "z.katalogBase" $) (include "z.katalogManageBase" $) -}}
{{- $portalBack = append $portalBack (printf "%s%sauth/callback" $origin $base) -}}
{{- $portalOut = append $portalOut (printf "%s%s" $origin $base) -}}
{{- end -}}
{{- end -}}
{{- dict
    "zaentrum-web" (dict "redirectUris" $portalBack "webOrigins" $main "attributes" (dict "post.logout.redirect.uris" (join "##" $portalOut)))
    "chino-web" (dict "redirectUris" $chinoBack "webOrigins" $web "attributes" (dict "post.logout.redirect.uris" (join "##" $web)))
    "chino-mobile" (dict "redirectUris" (include "z.mobileRedirects" . | fromJsonArray) "webOrigins" (list) "attributes" (dict "post.logout.redirect.uris" "+"))
    "chino-tv" (dict "redirectUris" (list) "webOrigins" (list) "attributes" (dict "post.logout.redirect.uris" "+"))
    "zae" (dict "redirectUris" (list "http://127.0.0.1/*" "http://localhost/*") "webOrigins" (list) "attributes" (dict "post.logout.redirect.uris" "+"))
  | toJson -}}
{{- end -}}

{{/*
z.realmImport — the bundled realm as a new one is imported, as JSON:
files/keycloak-realm.json with the redirects, web origins and post-logout
redirect URIs of z.realmClients filled in, and files/user-profile.json as the
realm's user profile. The import (keycloak-realm.yaml) writes it into a new
realm; the realm Job (realm.yaml) makes a client an existing realm lacks from
it, and sets what z.realmSettings, z.peopleClient and z.rights read from it.
*/}}
{{- define "z.realmImport" -}}
{{- $realm := .Files.Get "files/keycloak-realm.json" | fromJson }}
{{- $want := include "z.realmClients" . | fromJson }}
{{- range $client := $realm.clients }}
{{- with index $want $client.clientId }}
{{- $_ := set $client "redirectUris" .redirectUris }}
{{- $_ := set $client "webOrigins" .webOrigins }}
{{- if not $client.attributes }}{{ $_ := set $client "attributes" dict }}{{ end }}
{{- range $k, $v := .attributes }}{{ $_ := set $client.attributes $k $v }}{{ end }}
{{- end }}
{{- end }}
{{- /* Keycloak keeps a realm's user profile as a component whose config holds
       the profile as one JSON string; a new realm without one gets Keycloak's
       default, which keeps no attribute it does not declare. */}}
{{- $profile := dict "providerId" "declarative-user-profile" "subComponents" dict
      "config" (dict "kc.user.profile.config" (list (.Files.Get "files/user-profile.json" | fromJson | toJson))) }}
{{- $_ := set $realm "components" (dict "org.keycloak.userprofile.UserProfileProvider" (list $profile)) }}
{{- toJson $realm -}}
{{- end -}}

{{/*
z.peopleClient — the client portal-api manages the realm's people with (the
People page and its invites, server/internal/people in zaentrum-portal), as
JSON: its clientId, its representation in the realm import, the settings the
realm Job keeps (name=value, as z.realmSettings), and the realm-management
roles its service account holds — those three and nothing else. Pass the
realm import (z.realmImport, parsed).
*/}}
{{- define "z.peopleClient" -}}
{{- $import := . -}}
{{- $rep := dict -}}
{{- range $import.clients }}{{ if eq .clientId "zaentrum-people" }}{{ $rep = . }}{{ end }}{{ end -}}
{{- $roles := list -}}
{{- range $import.users }}{{ if eq (.serviceAccountClientId | default "") "zaentrum-people" }}{{ $roles = index .clientRoles "realm-management" }}{{ end }}{{ end -}}
{{- $settings := list -}}
{{- range $field := list "publicClient" "serviceAccountsEnabled" "standardFlowEnabled" "implicitFlowEnabled" "directAccessGrantsEnabled" -}}
{{- $settings = append $settings (printf "%s=%v" $field (index $rep $field)) -}}
{{- end -}}
{{- $settings = append $settings (printf "oauth2.device.authorization.grant.enabled=%s" (index $rep.attributes "oauth2.device.authorization.grant.enabled")) -}}
{{- dict "clientId" $rep.clientId "representation" $rep "settings" (join " " $settings) "roles" (join " " (sortAlpha $roles)) | toJson -}}
{{- end -}}

{{/*
z.importMapper — one protocol mapper of the realm import's clients, by name,
as the realm Job keeps it, as JSON: the clients that carry it (sorted, space-
separated), its representation there, and its config as the realm Job checks
it (name=value). Pass (dict "import" <the realm import, parsed> "name" <the
mapper's name>).
*/}}
{{- define "z.importMapper" -}}
{{- $clients := list -}}
{{- $mapper := dict -}}
{{- range $c := .import.clients -}}
{{- range $m := $c.protocolMappers | default list -}}
{{- if eq $m.name $.name -}}{{ $clients = append $clients $c.clientId }}{{ $mapper = $m }}{{- end -}}
{{- end -}}
{{- end -}}
{{- $config := list -}}
{{- range $k, $v := $mapper.config }}{{ $config = append $config (printf "%s=%s" $k $v) }}{{ end -}}
{{- dict "clients" (join " " (sortAlpha $clients)) "mapper" $mapper "config" (join " " $config) | toJson -}}
{{- end -}}

{{/*
z.rights — a person's rights, as the realm Job keeps them, as JSON. Pass the
realm import (z.realmImport, parsed).

  attributes  the user attributes that hold them — max_rating (an age),
              libraries (library ids), downloads (false), max_height (480,
              720, 1080 or 2160) and max_streams (1 to 10) — each as the
              realm's user profile declares it (files/user-profile.json):
              "attribute", its representation, and "check", the part of it
              the realm Job checks — who may see and change it, the values it
              takes, whether it is required, whether it takes several — in
              the order Keycloak answers a projection of it
  mappers     the protocol mappers that put them into the access tokens of
              every client whose tokens chino-api takes, as the claims of the
              same names, and with them the time of the sign-in, auth_time,
              from the sign-in's own session (AUTH_TIME, which a renewed token
              goes back to): each z.importMapper's — the clients of the realm
              import that carry it, its representation there, and its config
              as the realm Job checks it

No attribute, no claim: no limit. The realm Job reads a check and a mapper's
clients and config up to a "|", and compares a check with Keycloak's answer
taken out of its spaces: none of them holds either.
*/}}
{{- define "z.rights" -}}
{{- $import := . -}}
{{- $profile := index (index $import.components "org.keycloak.userprofile.UserProfileProvider") 0 -}}
{{- $declared := (index $profile.config "kc.user.profile.config" | first | fromJson).attributes -}}
{{- $attributes := list -}}
{{- range $name := list "max_rating" "libraries" "downloads" "max_height" "max_streams" -}}
{{- $attribute := dict -}}
{{- range $declared }}{{ if eq .name $name }}{{ $attribute = . }}{{ end }}{{ end -}}
{{- if not $attribute }}{{ fail (printf "files/user-profile.json declares no attribute %s" $name) }}{{ end -}}
{{- $check := printf "{\"name\":%s,\"validations\":%s,\"permissions\":{\"view\":%s,\"edit\":%s},\"multivalued\":%v}"
      (toJson $attribute.name) (toJson $attribute.validations) (toJson $attribute.permissions.view) (toJson $attribute.permissions.edit) $attribute.multivalued -}}
{{- if or (contains " " $check) (contains "|" $check) }}{{ fail (printf "the realm Job cannot check the user attribute %s: %s" $name $check) }}{{ end -}}
{{- $attributes = append $attributes (dict "attribute" $attribute "check" $check) -}}
{{- end -}}
{{- $mappers := list -}}
{{- range $name := list "max-rating" "libraries" "downloads" "max-height" "max-streams" "auth-time" -}}
{{- $m := include "z.importMapper" (dict "import" $import "name" $name) | fromJson -}}
{{- if not $m.clients }}{{ fail (printf "no client of the realm import carries the mapper %s" $name) }}{{ end -}}
{{- if contains "|" (printf "%s %s" $m.clients $m.config) }}{{ fail (printf "the realm Job cannot read the mapper %s: a | in its clients or its config" $name) }}{{ end -}}
{{- $mappers = append $mappers $m -}}
{{- end -}}
{{- dict "attributes" $attributes "mappers" $mappers | toJson -}}
{{- end -}}

{{/*
z.audienceMapper — the protocol mapper that makes a client's access tokens
ones chino-api takes, the audience chino (z.importMapper of audience-chino).
Every client that carries it carries a person's rights too (z.rights): a token
chino-api takes without the claims would not limit its person. Pass the realm
import (z.realmImport, parsed).
*/}}
{{- define "z.audienceMapper" -}}
{{- include "z.importMapper" (dict "import" . "name" "audience-chino") -}}
{{- end -}}

{{/*
z.audience — the audience every service takes a token for. With an external
provider it is identity.audience, what that realm's clients make their tokens
for (chino where nothing is said). The bundled realm makes its own for chino
(z.audienceMapper), so another value there would have every service refuse
every sign-in: the chart says so instead.
*/}}
{{- define "z.audience" -}}
{{- $audience := .Values.identity.audience | default "chino" -}}
{{- if and (ne .Values.identity.mode "external") (ne $audience "chino") -}}
{{- fail (printf "identity.audience is %q: the bundled realm makes its tokens for chino, and another audience is an external provider's (identity.mode: external)" $audience) -}}
{{- end -}}
{{- $audience -}}
{{- end -}}

{{/*
z.realmSettings — how a client of the realm import signs people in, as the
realm Job sets it: space-separated name=value, a client field or, with a dot
in its name, an attribute. Pass the client's representation. A public client
with no secret, the flows it allows and none other, and PKCE (S256) on them.
*/}}
{{- define "z.realmSettings" -}}
{{- $c := . -}}
{{- $a := .attributes | default dict -}}
{{- range $i, $field := list "publicClient" "standardFlowEnabled" "implicitFlowEnabled" "directAccessGrantsEnabled" -}}
{{- if $i }} {{ end }}{{ $field }}={{ required (printf "the realm import's client %s says nothing of %s" $c.clientId $field) (index $c $field) }}
{{- end }} oauth2.device.authorization.grant.enabled={{ index $a "oauth2.device.authorization.grant.enabled" | default "false" }} pkce.code.challenge.method={{ required (printf "the realm import's client %s has no PKCE method" $c.clientId) (index $a "pkce.code.challenge.method") }}
{{- end -}}

{{/*
z.tvClientId / z.mobileClientId — the public clients chino-api advertises in
/api/config for the TV apps and for the phone and tablet apps: identity.
tvClientId / mobileClientId, else, with bundled identity, the bundled realm's
own (chino-tv, chino-mobile). Empty with an external provider and nothing
set: chino-api's default applies.
*/}}
{{- define "z.tvClientId" -}}
{{- .Values.identity.tvClientId | default (ternary "chino-tv" "" (eq .Values.identity.mode "bundled")) -}}
{{- end -}}
{{- define "z.mobileClientId" -}}
{{- .Values.identity.mobileClientId | default (ternary "chino-mobile" "" (eq .Values.identity.mode "bundled")) -}}
{{- end -}}

{{/*
z.mobileRedirectsNamed — the redirect URIs of identity.mobileRedirectUris, as a
JSON list, each once and in its order. Each is an app's id and
":/oauth/callback": the realm Job reads its lists by spaces and bars, and a
wildcard or a web address would send a sign-in's code elsewhere, so anything
else is refused, as the CRD refuses it; and so are more than 8 of them, or one
longer than 255 characters, the CRD's limits.
*/}}
{{- define "z.mobileRedirectsNamed" -}}
{{- $named := list -}}
{{- $given := .Values.identity.mobileRedirectUris | default list -}}
{{- if gt (len $given) 8 -}}
{{- fail (printf "identity.mobileRedirectUris: at most 8 redirect URIs, and %d are given" (len $given)) -}}
{{- end -}}
{{- range $given -}}
{{- if gt (len (toString .)) 255 -}}
{{- fail (printf "identity.mobileRedirectUris: a redirect URI has at most 255 characters, and the one that starts %q has %d" (trunc 40 (toString .)) (len (toString .))) -}}
{{- end -}}
{{- if not (regexMatch "^[a-z][a-z0-9-]*(\\.[a-z0-9][a-z0-9-]*)+:/oauth/callback$" (toString .)) -}}
{{- fail (printf "identity.mobileRedirectUris: %q is not an app's id and :/oauth/callback, such as org.example.app:/oauth/callback" (toString .)) -}}
{{- end -}}
{{- $named = append $named (toString .) -}}
{{- end -}}
{{- $named | uniq | toJson -}}
{{- end -}}

{{/*
z.mobileRedirects — the redirect URIs of the bundled realm's chino-mobile, as a
JSON list: the published app's own, the one every build had before it (3.C21 of
the specification), and those of identity.mobileRedirectUris.
*/}}
{{- define "z.mobileRedirects" -}}
{{- concat (list "io.github.zaentrum.chino:/oauth/callback" "cloud.nalet.chino:/oauth/callback") (include "z.mobileRedirectsNamed" . | fromJsonArray) | uniq | toJson -}}
{{- end -}}

{{/*
z.mobileRedirectsAdvertised — what chino-api names in /api/config, as a JSON
list: the redirect URIs registered for the client it names for the phone apps.
For the bundled realm's chino-mobile those the platform registers. For a client
of the admin's, in the bundled realm or at an external provider, only those
identity.mobileRedirectUris names: what else is registered there the chart
can't know, and naming one that isn't ends a sign-in on the provider's error
page.
*/}}
{{- define "z.mobileRedirectsAdvertised" -}}
{{- if and (eq .Values.identity.mode "bundled") (eq (include "z.mobileClientId" .) "chino-mobile") -}}
{{- include "z.mobileRedirects" . -}}
{{- else -}}
{{- include "z.mobileRedirectsNamed" . -}}
{{- end -}}
{{- end -}}

{{/*
z.adminConsoleURL — where the bundled Keycloak's admin console signs in and is
served: the public host when identity.exposeAdminConsole, else only the
port-forward `kubectl port-forward svc/keycloak 8080:80` makes, so that neither
the console nor its sign-in needs a public route. Empty: the public host.
*/}}
{{- define "z.adminConsoleURL" -}}
{{- if not .Values.identity.exposeAdminConsole -}}http://localhost:8080/auth{{- end -}}
{{- end -}}

{{/* z.mailSetUp — "true" when the platform's mail is set up: a server
     (mail.host) and a sender (mail.from) are named. Empty: no mail is sent. */}}
{{- define "z.mailSetUp" -}}
{{- if and .Values.mail.host .Values.mail.from -}}true{{- end -}}
{{- end -}}

{{/* z.mailSecretAnnotations — the pod annotation with the version of the
     Secret of the mail server's password (mail.secretVersion, which the
     operator sets from the Secret it reads), while mail is set up and a Secret
     is named: so the Secret appearing, or a change of it, starts the pod anew,
     which reads the password at its start. The version, never the password.
     Empty: no annotation. */}}
{{- define "z.mailSecretAnnotations" -}}
{{- if and (include "z.mailSetUp" .) .Values.mail.secretName .Values.mail.secretVersion -}}
zaentrum.io/mail-secret: {{ .Values.mail.secretVersion | quote }}
{{- end -}}
{{- end -}}

{{/* z.mailPort — the SMTP server's port: mail.port, else the encryption's
     own, 465 with tls, 25 with none, 587 with starttls. */}}
{{- define "z.mailPort" -}}
{{- $encryption := .Values.mail.encryption | default "starttls" -}}
{{- $port := 587 -}}
{{- if eq $encryption "tls" -}}{{- $port = 465 -}}{{- else if eq $encryption "none" -}}{{- $port = 25 -}}{{- end -}}
{{- .Values.mail.port | default $port | int -}}
{{- end -}}

{{/* z.postgresClaim — the claim the bundled Postgres keeps its data on;
     z.postgresOwnClaim — the one the chart provisions for it. */}}
{{- define "z.postgresOwnClaim" -}}postgres-data{{- end -}}
{{- define "z.postgresClaim" -}}
{{- .Values.storage.postgres.claimName | default (include "z.postgresOwnClaim" .) -}}
{{- end -}}

{{/*
z.postgresVolume — where the running Postgres's data is this render: "emptyDir"
or a claim's name. storage.postgres.current when set (the operator always sets
it); else what the running Postgres Deployment mounts (lookup, under helm
install/upgrade), so that no upgrade moves a database by itself; else — a new
install, or `helm template` — the claim.
*/}}
{{- define "z.postgresVolume" -}}
{{- $volume := .Values.storage.postgres.current -}}
{{- if not $volume -}}
{{- $volume = include "z.postgresClaim" . -}}
{{- $live := lookup "apps/v1" "Deployment" .Release.Namespace "postgres" -}}
{{- range (dig "spec" "template" "spec" "volumes" (list) $live) -}}
{{- if eq .name "data" -}}
{{- if hasKey . "emptyDir" -}}{{- $volume = "emptyDir" -}}
{{- else if .persistentVolumeClaim -}}{{- $volume = .persistentVolumeClaim.claimName -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $volume -}}
{{- end -}}

{{/*
z.backupEnabled — "true" when the bundled Postgres is backed up:
backup.enabled, else wherever it keeps its data on a claim (z.postgresVolume)
— a new install — and not on an emptyDir. Empty with external databases.
*/}}
{{- define "z.backupEnabled" -}}
{{- if ne .Values.databases.mode "external" -}}
{{- $on := .Values.backup.enabled -}}
{{- if kindIs "invalid" $on -}}{{- $on = ne (include "z.postgresVolume" .) "emptyDir" -}}{{- end -}}
{{- if $on -}}true{{- end -}}
{{- end -}}
{{- end -}}

{{/* z.backupClaim — the claim the dumps are kept on; z.backupOwnClaim — the one
     the chart provisions for them. */}}
{{- define "z.backupOwnClaim" -}}backups{{- end -}}
{{- define "z.backupClaim" -}}
{{- .Values.backup.claimName | default (include "z.backupOwnClaim" .) -}}
{{- end -}}

{{/* z.restoring — the dump a restore restores the bundled Postgres from this
     render, or nothing. While it does, every client of the database is
     stopped (z.replicas "db") and no backup starts. */}}
{{- define "z.restoring" -}}
{{- if ne .Values.databases.mode "external" -}}{{ .Values.backup.restore }}{{- end -}}
{{- end -}}

{{/* z.platformDatabases — the platform's databases, a name a line, each
     whole: a name may hold a space. */}}
{{- define "z.platformDatabases" -}}
{{- with .Values.databases -}}{{ list .chino .katalog .keycloak .portal | join "\n" }}{{- end -}}
{{- end -}}

{{/* z.backupSecurity — the pod securityContext of the backup and restore
     Jobs: z.podSecurity, and off OpenShift the group 65532 owns what they
     write, for a volume whose root it would not be. */}}
{{- define "z.backupSecurity" -}}
securityContext:
  runAsNonRoot: true
{{- if not (.Capabilities.APIVersions.Has "security.openshift.io/v1") }}
  runAsUser: 65532
  fsGroup: 65532
{{- end }}
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{/* z.keySecurity — portal-api's pod securityContext: z.podSecurity, and off
     OpenShift the group 65532 owns its volumes, so that the pass key, mounted
     0440, is read by its user and by nobody else; on OpenShift the SCC gives
     the pod a group of the namespace's range, which owns them so. */}}
{{- define "z.keySecurity" -}}
securityContext:
  runAsNonRoot: true
{{- if not (.Capabilities.APIVersions.Has "security.openshift.io/v1") }}
  runAsUser: 65532
  fsGroup: 65532
{{- end }}
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{/* z.partOf — the app.kubernetes.io/part-of label value. */}}
{{- define "z.partOf" -}}{{ .Values.global.partOf }}{{- end -}}

{{/*
z.replicas — per-service replica count from .Values.services.<name>.replicas,
falling back to a default where it is not set. A count of 0 is a count: the
part is stopped. (Avoids Sprig `dig`, which rejects the typed
chartutil.Values, and `default`, which takes 0 for unset.) Use: replicas: {{ include "z.replicas" (dict "root" $ "name" "chino-api" "def" 1) }}
"db" true marks a service of the bundled Postgres's — one with a session in a
database, a reader as much as a writer, or one that writes through
katalog-manager-api: while a restore recreates the databases (z.restoring),
which no session may hold, it is 0.
*/}}
{{- define "z.replicas" -}}
{{- $r := .def -}}
{{- $svcs := .root.Values.services -}}
{{- if $svcs -}}
{{- $svc := index $svcs .name -}}
{{- if $svc -}}{{- $n := index $svc "replicas" -}}{{- if not (kindIs "invalid" $n) -}}{{- $r = $n -}}{{- end -}}{{- end -}}
{{- end -}}
{{- if and .db (include "z.restoring" .root) -}}{{- $r = 0 -}}{{- end -}}
{{- $r -}}
{{- end -}}

{{/*
z.hostAliases — split-horizon hostAliases so an OIDC validator resolves the
public issuer host to the router node. Emits nothing when unset. Place under
spec.template.spec:  {{- include "z.hostAliases" . | nindent 6 }}
*/}}
{{- define "z.hostAliases" -}}
{{- if .Values.network.issuerHostAliasIP }}
hostAliases:
  - ip: "{{ .Values.network.issuerHostAliasIP }}"
    hostnames: ["{{ .Values.global.hostname }}"]
{{- end }}
{{- end -}}

{{/*
z.podSecurity — the pod securityContext of every platform pod: never root, the
runtime's default seccomp profile. On OpenShift the SCC gives each pod a user
from the namespace's range, so the chart names none (a fixed one would fall
outside it). Anywhere else the kubelet must see a numeric user to verify
runAsNonRoot, and an image that names its user (distroless "nonroot") or none
(root, as postgres:16-alpine's init steps) would not start — so the pod runs as
65532, distroless's nonroot user, as OpenShift runs any image as an arbitrary
user. OpenShift is told by its security API in .Capabilities: plain Helm sees
the cluster's, and the operator passes what it discovered.
Place under spec.template.spec:  {{- include "z.podSecurity" . | nindent 6 }}
*/}}
{{- define "z.podSecurity" -}}
securityContext:
  runAsNonRoot: true
{{- if not (.Capabilities.APIVersions.Has "security.openshift.io/v1") }}
  runAsUser: 65532
{{- end }}
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{/*
z.imagePullSecrets — the pull-secrets block, or nothing. Place under
spec.template.spec:  {{- include "z.imagePullSecrets" . | nindent 6 }}
*/}}
{{- define "z.imagePullSecrets" -}}
{{- with .Values.global.imagePullSecrets }}
imagePullSecrets:
{{- range . }}
  - name: {{ . }}
{{- end }}
{{- end }}
{{- end -}}

{{/* z.kafkaBrokers — bootstrap servers: the bundled broker or the shared cluster. */}}
{{- define "z.kafkaBrokers" -}}
{{- if eq .Values.eventStreaming.mode "external" -}}{{ required "eventStreaming.bootstrap is required in external mode" .Values.eventStreaming.bootstrap }}{{- else -}}kafka:9092{{- end -}}
{{- end -}}

{{/* z.topicPrefix — per-tenant Kafka topic namespace. */}}
{{- define "z.topicPrefix" -}}{{ .Values.eventStreaming.topicPrefix | default "stube." }}{{- end -}}

{{/* z.kafkaGroup — a consumer group's name on the broker, quoted: the
     instance's eventStreaming.groupPrefix, then the group's own name, so
     instances that share a broker never share a group. An empty prefix leaves
     the name as it was. Call with (dict "root" $ "name" "<group>"). */}}
{{- define "z.kafkaGroup" -}}
{{- printf "%s%s" (.root.Values.eventStreaming.groupPrefix | default "") .name | quote -}}
{{- end -}}

{{/* z.kafkaCertSecret — the secret holding the shared cluster's mTLS material
     (user.crt/user.key/ca.crt), or empty: the bundled broker is plaintext. */}}
{{- define "z.kafkaCertSecret" -}}
{{- if eq .Values.eventStreaming.mode "external" -}}{{ .Values.eventStreaming.certSecret }}{{- end -}}
{{- end -}}

{{/* z.kafkaEnv — the common Kafka env block (brokers + prefix + cert dir). */}}
{{- define "z.kafkaEnv" -}}
- name: KAFKA_BROKERS
  value: {{ include "z.kafkaBrokers" . }}
- name: KAFKA_TOPIC_PREFIX
  value: {{ include "z.topicPrefix" . | quote }}
{{- if include "z.kafkaCertSecret" . }}
- name: KAFKA_CERT_DIR
  value: /etc/kafka-cert
{{- end }}
{{- end -}}

{{/* z.kafkaCertMount / z.kafkaCertVolume — mTLS material for the shared cluster.
     Emit bare list items (no leading newline); wrap call sites in `with` so
     bundled mode renders nothing (not even whitespace). */}}
{{- define "z.kafkaCertMount" -}}
{{- if include "z.kafkaCertSecret" . -}}
- { name: kafka-cert, mountPath: /etc/kafka-cert, readOnly: true }
{{- end -}}
{{- end -}}
{{- define "z.kafkaCertVolume" -}}
{{- with include "z.kafkaCertSecret" . -}}
- name: kafka-cert
  secret: { secretName: {{ . | quote }} }
{{- end -}}
{{- end -}}

{{/* z.mediaClaimName — the PVC holding the media library; every media consumer
     mounts it (addon charts read it as .Values.zaentrum.media.claimName, and the
     further volumes' claims as .Values.zaentrum.media.storages). */}}
{{- define "z.mediaClaimName" -}}media{{- end -}}

{{/*
z.platformClaims — every claim the platform keeps its own data on, as JSON, each
with what it holds: those the values name, and those the chart provisions, which
stay when another is named. No library's volume may be one of them. The
operator reads the same (templates.PlatformClaims).
*/}}
{{- define "z.platformClaims" -}}
{{- $claims := dict (include "z.mediaClaimName" .) "media library" -}}
{{- range list (include "z.postgresOwnClaim" .) (include "z.postgresClaim" .) (include "z.postgresVolume" .) -}}
{{- if ne . "emptyDir" -}}{{- $_ := set $claims . "database" -}}{{- end -}}
{{- end -}}
{{- range list (include "z.backupOwnClaim" .) (include "z.backupClaim" .) -}}
{{- $_ := set $claims . "backups" -}}
{{- end -}}
{{- with .Values.storage.kafkaPvc -}}{{- $_ := set $claims . "event broker" -}}{{- end -}}
{{- $claims | toJson -}}
{{- end -}}

{{/*
z.libraryVolumes — the further volumes of the libraries (storage.libraryVolumes)
as JSON, checked: a name is a folder of its own below /var/lib/katalog-volumes,
no claim is mounted twice in one pod, which the kubelet may never finish, and
none is the platform's own. The operator passes only claims a pod can mount.

z.libraryVolumeMounts, z.libraryVolumeSources — the mounts and the volumes of
every workload that mounts the media library. Called with (dict "root" $), and
"readOnly" true where that mount is read-only. Bare list items, nothing without
a further volume: wrap call sites in `with`, as z.kafkaCertMount's.

z.mediaPath, z.libraryVolumePath — where a workload has the media library, and
where a further volume, called with its name. Every mount and every setting that
names a volume's folder takes it from here.

z.libraryVolumePaths — LIBRARY_VOLUMES: each name and where it is mounted.

z.mediaVolumes — MEDIA_VOLUMES: every volume this workload mounts and where, the
media library's by the name media. A service makes a file's name (the volume and
the path on it) a path of its own by it.

z.mediaRoots — every folder an original may lie under, the media library first,
separated by a colon, as chino-stream and the live worker read them.

z.originalRoots — MEDIA_ROOTS of the pipeline's workers: the folders whose disk
a worker waits for while one is missing or empty. A file is judged by the
deepest root it lies under. The legacy layout's originals are under
/var/lib/katalog/media. The v2 layout's (the arrivals, .work/incoming, and the
versions under movies/ and series/) and those of a library's folder elsewhere
on the media volume are under /var/lib/katalog, which the layout, a setting of
the catalog's, leaves the chart no way to choose between. Neither the arrivals
nor movies/ or series/ is a root: each is empty where nothing is wrong.
*/}}
{{- define "z.libraryVolumes" -}}
{{- $volumes := .Values.storage.libraryVolumes | default list -}}
{{- if gt (len $volumes) 8 -}}{{- fail (printf "storage.libraryVolumes: %d volumes, and 8 is the most" (len $volumes)) -}}{{- end -}}
{{- $names := dict -}}
{{- $claims := dict -}}
{{- $own := dict -}}
{{- if $volumes -}}{{- $own = include "z.platformClaims" . | fromJson -}}{{- end -}}
{{- range $volumes -}}
{{- $name := toString .name -}}
{{- $claim := toString (.claimName | default "") -}}
{{- if or (eq $name "media") (not (regexMatch "\\A[a-z]([a-z0-9-]{0,28}[a-z0-9])?\\z" $name)) -}}{{- fail (printf "storage.libraryVolumes: %q is no volume's name: 1 to 30 lowercase letters, digits and hyphens, the first a letter, the last a letter or a digit, and not media" $name) -}}{{- end -}}
{{- if hasKey $names $name -}}{{- fail (printf "storage.libraryVolumes: the volume %s is listed twice" $name) -}}{{- end -}}
{{- if not $claim -}}{{- fail (printf "storage.libraryVolumes: the volume %s names no claim (claimName)" $name) -}}{{- end -}}
{{- if hasKey $own $claim -}}{{- fail (printf "storage.libraryVolumes: the volume %s: the claim %s is the platform's own (%s)" $name $claim (get $own $claim)) -}}{{- end -}}
{{- if hasKey $claims $claim -}}{{- fail (printf "storage.libraryVolumes: the volume %s: the claim %s is mounted already" $name $claim) -}}{{- end -}}
{{- $_ := set $names $name true -}}
{{- $_ := set $claims $claim true -}}
{{- end -}}
{{- $volumes | toJson -}}
{{- end -}}
{{- define "z.mediaPath" -}}/var/lib/katalog{{- end -}}
{{- define "z.libraryVolumePath" -}}/var/lib/katalog-volumes/{{ . }}{{- end -}}
{{- define "z.libraryVolumeMounts" -}}
{{- $readOnly := .readOnly -}}
{{- range $i, $v := include "z.libraryVolumes" .root | fromJsonArray -}}
{{- if $i }}
{{ end -}}
- { name: library-{{ $v.name }}-data, mountPath: {{ include "z.libraryVolumePath" $v.name }}{{ if $readOnly }}, readOnly: true{{ end }} }
{{- end -}}
{{- end -}}
{{- define "z.libraryVolumeSources" -}}
{{- $readOnly := .readOnly -}}
{{- range $i, $v := include "z.libraryVolumes" .root | fromJsonArray -}}
{{- if $i }}
{{ end -}}
- name: library-{{ $v.name }}-data
  persistentVolumeClaim: { claimName: {{ $v.claimName | quote }}{{ if $readOnly }}, readOnly: true{{ end }} }
{{- end -}}
{{- end -}}
{{- define "z.libraryVolumePaths" -}}
{{- $paths := list -}}
{{- range include "z.libraryVolumes" . | fromJsonArray -}}
{{- $paths = append $paths (printf "%s=%s" .name (include "z.libraryVolumePath" .name)) -}}
{{- end -}}
{{- join "," $paths -}}
{{- end -}}
{{- define "z.mediaVolumes" -}}
media={{ include "z.mediaPath" . }}
{{- with include "z.libraryVolumePaths" . -}},{{ . }}{{- end -}}
{{- end -}}
{{- define "z.mediaRoots" -}}
{{ include "z.mediaPath" . }}
{{- range include "z.libraryVolumes" . | fromJsonArray -}}:{{ include "z.libraryVolumePath" .name }}{{- end -}}
{{- end -}}
{{- define "z.originalRoots" -}}
{{ include "z.mediaPath" . }}/media:{{ include "z.mediaPath" . }}
{{- range include "z.libraryVolumes" . | fromJsonArray -}}:{{ include "z.libraryVolumePath" .name }}{{- end -}}
{{- end -}}

{{/* z.workerOIDCExternalEnv — pipeline-worker client-credentials against an
     EXTERNAL realm: token endpoint derived from the issuer; client id+secret
     from the CI-provided zaentrum-worker-oidc Secret (mirrors the katalog-oidc
     pattern prod stube already runs by hand). */}}
{{- define "z.workerOIDCExternalEnv" -}}
- name: OIDC_TOKEN_URL
  value: {{ include "z.issuer" . }}/protocol/openid-connect/token
- name: OIDC_CLIENT_ID
  valueFrom:
    secretKeyRef:
      key: client-id
      name: zaentrum-worker-oidc
- name: OIDC_CLIENT_SECRET
  valueFrom:
    secretKeyRef:
      key: client-secret
      name: zaentrum-worker-oidc
{{- end -}}

{{/* z.pgHostName and z.pgPort — the host, or the hosts separated by commas,
     and the port of the platform database (bundled or shared). z.pgHost —
     each host with the port after it, host1:port,host2:port: psql and the
     JDBC driver take a port for each host, pgx one for them all, so each part
     of the platform reaches the same servers on the same port. */}}
{{- define "z.pgHostName" -}}
{{- if eq .Values.databases.mode "external" -}}{{ required "databases.external.host is required in external mode" .Values.databases.external.host }}{{- else -}}postgres{{- end -}}
{{- end -}}
{{- define "z.pgPort" -}}
{{- if eq .Values.databases.mode "external" -}}{{ .Values.databases.external.port | default 5432 }}{{- else -}}5432{{- end -}}
{{- end -}}
{{- define "z.pgHost" -}}
{{- $port := include "z.pgPort" . -}}
{{- $hosts := list -}}
{{- range splitList "," (include "z.pgHostName" .) -}}{{- $hosts = append $hosts (printf "%s:%s" . $port) -}}{{- end -}}
{{- join "," $hosts -}}
{{- end -}}
{{/* z.pgKeycloakHost — the hosts as Keycloak's KC_DB_URL_HOST takes them: the
     port after every host but the last, which Keycloak follows with
     KC_DB_URL_PORT itself. */}}
{{- define "z.pgKeycloakHost" -}}
{{- $port := include "z.pgPort" . -}}
{{- $hosts := splitList "," (include "z.pgHostName" .) -}}
{{- $out := list -}}
{{- range $i, $h := $hosts -}}
{{- if lt (add1 $i) (len $hosts) -}}{{- $out = append $out (printf "%s:%s" $h $port) -}}{{- else -}}{{- $out = append $out $h -}}{{- end -}}
{{- end -}}
{{- join "," $out -}}
{{- end -}}

{{/* z.pgSSLMode — disable for the bundled plaintext postgres, configurable external. */}}
{{- define "z.pgSSLMode" -}}
{{- if eq .Values.databases.mode "external" -}}{{ .Values.databases.external.sslmode | default "require" }}{{- else -}}disable{{- end -}}
{{- end -}}

{{/* z.pgURL — a full DSN for one database: pass (dict "root" $ "db" <name>).
     Credentials stay $(DB_USER)/$(DB_PASSWORD) env expansion at the consumer.
     The database's name and the host are in it as written, and a consumer
     writes the whole as one quoted string: the schema's patterns and the
     operator's check take no name or host with a character a URL or the
     kubelet reads otherwise (no slash, ?, #, @, colon or dollar sign in a name;
     in a host, a colon only inside the brackets of an IPv6 address). Several
     hosts render host1,host2:port, the port after the last. */}}
{{- define "z.pgURL" -}}
postgres://$(DB_USER):$(DB_PASSWORD)@{{ include "z.pgHost" .root }}/{{ .db }}?sslmode={{ include "z.pgSSLMode" .root }}
{{- end -}}

{{/* z.chinoHost — the host serving the chino SPA (subdomains mode), else the
     global host. z.chinoBase — the SPA base path on that host. */}}
{{- define "z.chinoHost" -}}
{{- if and (eq .Values.routing.mode "subdomains") .Values.routing.hosts.chino -}}{{ .Values.routing.hosts.chino }}{{- else -}}{{ .Values.global.hostname }}{{- end -}}
{{- end -}}
{{- define "z.chinoBase" -}}
{{- if and (eq .Values.routing.mode "subdomains") .Values.routing.hosts.chino -}}/{{- else -}}/chino{{- end -}}
{{- end -}}

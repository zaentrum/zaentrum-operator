#!/bin/bash
# Backs up the bundled Postgres: every platform database, dumped into a
# directory of its own on the claim backups, with a checksum of every file. It
# runs as the backup CronJob's Job (templates/backup.yaml), from the image the
# Postgres runs, over the network, while the platform keeps serving: each
# database's dump is one consistent snapshot of it (pg_dump's own), the
# databases are dumped one after another.
#
# A dump is a directory named after the moment it began, in UTC — for instance
# 2026-10-04T00-00-05Z, the name a restore asks for — and holds
#   globals.sql   the roles and their memberships, but the superuser's
#                 (pg_dumpall --globals-only): what the databases' grants need
#   <db>.dump     each database in pg_dump's custom format, compressed, by
#                 the database's whole name: a name holds no slash, so each
#                 is a file of the set, and a dot in it stays in the file's
#                 name; the restore takes the names from DATABASES, never back
#                 from the files' names
#   backup.json   what made the set: platform, its first field (the resource's
#                 name and uid, the version that runs, the operator's), v (1),
#                 createdAt (when the run began), the databases with their
#                 tables and bytes, the resource's spec, the names of its
#                 Secrets and the addons. All but the time and the databases
#                 come from the ConfigMap zaentrum-backup, mounted at
#                 RECORD_DIR; without it the set has no backup.json, and the log
#                 says so
#   SHA256SUMS    the sha256 of each of those files
# It is written as .partial-<name> and renamed once whole, so a dump without
# the dot is complete. What a run that was stopped or died left behind goes
# before a run writes anything; one run at a time writes the claim (the
# CronJob's concurrencyPolicy, and the operator's hold on the schedule), so
# none is another's that still runs. Then this platform's newest RETENTION dumps
# stay, and its older ones go. A dump held back is not removed, however old:
#   OtherInstallation    its backup.json names another platform's uid
#   UnknownMaker         nothing says who made it: no backup.json that can be
#                        read, or no uid in it. Without PLATFORM_UID (plain
#                        Helm, whose dumps have no backup.json), one with a
#                        backup.json
#   BeforeVersionChange  this platform's newest dump before a change of the
#                        version that runs, for 30 days from when it was made
# One of the first two kinds does not count towards RETENTION. With KEEP_ALL, a
# restore that failed, no dump is removed.
#
# Secrets travel in the environment only (PGPASSWORD, from Secret
# zaentrum-db). On success the termination message is a summary in JSON — the
# dump, its size, the databases, the dumps kept and those held back — which the
# operator reads into status.backup; on failure it is the reason, and only the
# reason.
#
# Environment (set by the Job):
#   PGHOST, PGUSER, PGPASSWORD   the bundled Postgres and its superuser
#   DATABASES                    the platform's databases, a name a line
#   BACKUP_DIR                   where the claim is mounted
#   RETENTION                    how many dumps to keep
#   RECORD_DIR                   the ConfigMap zaentrum-backup: platform,
#                                resource, secrets, addons
#   PLATFORM_UID                 the platform's uid, under the operator
#   KEEP_ALL                     "true": remove no dump
set -Eeuo pipefail

termlog=${TERMINATION_LOG:-/dev/termination-log}
wait_seconds=${PG_WAIT_SECONDS:-300}
dir=${BACKUP_DIR:-/backups}
record=${RECORD_DIR:-/record}
partial=""

fail() {
	trap - ERR
	[ -z "$partial" ] || rm -rf "$partial"
	local why=$*
	# Nothing is removed to make room: a claim that fills up is said.
	if [ "${KEEP_ALL:-}" = true ]; then
		local free
		free=$(df -Pk "$dir" 2>/dev/null | awk 'NR == 2 { printf "%.0f", $4 * 1024 }' || true)
		why="$why; no dump is removed since a restore failed, and ${free:-?} bytes are free on the claim"
	fi
	printf '%s' "$why" >"$termlog" 2>/dev/null || true
	printf 'postgres-backup: %s\n' "$why" >&2
	exit 1
}
trap 'fail "the backup stopped at line $LINENO of postgres-backup.sh; the Job log says why"' ERR

say() { printf 'postgres-backup: %s\n' "$*"; }

# js quotes a value as a JSON string.
js() {
	local s=$1
	s=${s//\\/\\\\}
	s=${s//\"/\\\"}
	printf '"%s"' "$s"
}

[ -n "${PGUSER:-}" ] && [ -n "${PGPASSWORD:-}" ] || fail "Secret zaentrum-db holds no user and password"
# Each line of DATABASES is a database's name, whole.
databases=()
while IFS= read -r db; do
	[ -z "$db" ] || databases+=("$db")
done <<<"${DATABASES:-}"
[ ${#databases[@]} -gt 0 ] || fail "DATABASES names no database"
case ${RETENTION:-} in
'' | *[!0-9]* | 0) fail "RETENTION is not a number of dumps to keep: '${RETENTION:-}'" ;;
esac
[ -d "$dir" ] && [ -w "$dir" ] || fail "$dir is not a directory this backup can write"

deadline=$((SECONDS + wait_seconds))
until pg_isready -q; do
	[ "$SECONDS" -lt "$deadline" ] || fail "the Postgres at ${PGHOST:-localhost} does not answer"
	sleep 2
done
q() { psql -X -v ON_ERROR_STOP=1 -At "$@"; }

# What a run before left: one that was stopped, or died, before its rename.
find "$dir" -mindepth 1 -maxdepth 1 -name '.partial-*' -exec rm -rf {} + 2>/dev/null || true

name=$(date -u +%Y-%m-%dT%H-%M-%SZ)
[ ! -e "$dir/$name" ] || fail "a dump named $name is there already"
partial=$dir/.partial-$name
mkdir "$partial"

# The roles, but the superuser: its password is Secret zaentrum-db's, which a
# restore never changes.
pg_dumpall --globals-only --no-tablespaces |
	grep -v -E "^(CREATE|ALTER) ROLE \"?${PGUSER}\"?[ ;]" >"$partial/globals.sql" ||
	fail "cannot dump the roles"

dbs_json=""
files=(globals.sql)
for db in "${databases[@]}"; do
	# The name is a value, which psql quotes (:'db'); never text of the
	# statement, which psql reads from its input to put it in. The tools
	# connect to the database by its name in PGDATABASE, which they take as
	# the database's name alone, whatever it holds.
	[ -n "$(printf '%s\n' "SELECT 1 FROM pg_database WHERE datname = :'db';" | q -d postgres -v "db=$db")" ] ||
		fail "the Postgres has no database $db"
	PGDATABASE=$db pg_dump --format=custom --no-password -f "$partial/$db.dump" ||
		fail "cannot dump the database $db"
	tables=$(PGDATABASE=$db q -c "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'")
	size=$(wc -c <"$partial/$db.dump" | tr -d ' ')
	dbs_json+="${dbs_json:+,}$(js "$db"):{\"tables\":$tables,\"bytes\":$size}"
	files+=("$db.dump")
	say "dumped $db: $tables tables, $size bytes"
done

# What made the set: the record of the ConfigMap, platform first, with when the
# run began and the databases. Each part is JSON as the operator wrote it.
recorded() {
	local key
	for key in platform resource secrets addons; do
		[ -s "$record/$key" ] || return 1
	done
	case $(cat "$record/platform") in '{'*'}') ;; *) return 1 ;; esac
	case $(cat "$record/resource") in '{'*'}') ;; *) return 1 ;; esac
	case $(cat "$record/secrets") in '['*']') ;; *) return 1 ;; esac
	case $(cat "$record/addons") in '['*']' | null) ;; *) return 1 ;; esac
}
if recorded; then
	created="${name:0:13}:${name:14:2}:${name:17:2}Z"
	printf '{"platform":%s,"v":1,"createdAt":"%s","databases":{%s},"resource":%s,"secrets":%s,"addons":%s}\n' \
		"$(cat "$record/platform")" "$created" "$dbs_json" "$(cat "$record/resource")" \
		"$(cat "$record/secrets")" "$(cat "$record/addons")" >"$partial/backup.json" ||
		fail "cannot write backup.json"
	files+=(backup.json)
else
	say "the ConfigMap zaentrum-backup holds no record of the platform: the set is made without backup.json"
fi

(cd "$partial" && sha256sum -- "${files[@]}" >SHA256SUMS) || fail "cannot write the checksums"
sync -f "$partial" 2>/dev/null || sync
mv "$partial" "$dir/$name"
partial=""
bytes=$(du -sk "$dir/$name" | cut -f1)
say "wrote $name"

# field prints the value of a string field of a flat JSON object, or nothing.
field() { printf '%s' "$2" | sed -n "s/.*\"$1\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p"; }

# platform_of prints the platform of a dump's backup.json, its first field, or
# nothing: nothing further on in the file is read for it.
platform_of() {
	[ -f "$1" ] && [ -r "$1" ] || return 0
	head -c 4096 "$1" | tr -d '\n\r' |
		sed -n 's/^[[:space:]]*{[[:space:]]*"platform"[[:space:]]*:[[:space:]]*{\([^{}]*\)}.*$/\1/p'
}

# began is when the dump of that name began, in seconds since 1970, reckoned
# from the name: the image's date and others read a time each their own way.
began() {
	local y=$((10#${1:0:4})) m=$((10#${1:5:2})) d=$((10#${1:8:2})) yoe doy
	[ "$m" -gt 2 ] || y=$((y - 1))
	yoe=$((y % 400))
	doy=$(((153 * ((m + 9) % 12) + 2) / 5 + d - 1))
	printf '%s' $(((y / 400 * 146097 + yoe * 365 + yoe / 4 - yoe / 100 + doy - 719468) * 86400 +
		10#${1:11:2} * 3600 + 10#${1:14:2} * 60 + 10#${1:17:2}))
}

# Keep this platform's newest RETENTION dumps and those held back, newest first;
# remove the rest.
dumps=()
while IFS= read -r d; do
	dumps+=("$d")
done < <(cd "$dir" && find . -mindepth 1 -maxdepth 1 -type d -name '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]-[0-9][0-9]-[0-9][0-9]Z' |
	sed 's|^\./||' | LC_ALL=C sort -r)
now=$(date -u +%s)
kept=()
own=0 newer="" holds=0 held_json=""
for d in "${dumps[@]}"; do
	why="" version=""
	if [ -n "${PLATFORM_UID:-}" ]; then
		platform=$(platform_of "$dir/$d/backup.json")
		uid=$(field uid "$platform")
		case $uid in
		"$PLATFORM_UID") version=$(field version "$platform") ;;
		"") why=UnknownMaker ;;
		*) why=OtherInstallation ;;
		esac
	elif [ -e "$dir/$d/backup.json" ]; then
		why=UnknownMaker
	fi
	if [ -z "$why" ]; then
		own=$((own + 1))
		if [ -n "$version" ]; then
			# The next newer dump of this platform's names another version.
			if [ -n "$newer" ] && [ "$version" != "$newer" ] && [ $((now - $(began "$d"))) -lt $((30 * 86400)) ]; then
				why=BeforeVersionChange
			fi
			newer=$version
		fi
	fi
	if [ -z "$why" ] && [ "$own" -gt "$RETENTION" ] && [ "${KEEP_ALL:-}" != true ]; then
		rm -rf "${dir:?}/$d"
		say "removed $d, older than the newest $RETENTION"
		continue
	fi
	kept+=("$d")
	if [ -n "$why" ]; then
		holds=$((holds + 1))
		[ "$holds" -gt 25 ] || held_json+="${held_json:+,}[$(js "$d"),\"$why\"]"
		say "$d is held back: $why"
	fi
done

free=$(df -Pk "$dir" | awk 'NR == 2 { print $4 }')
kept_json=""
for d in "${kept[@]:0:50}"; do
	kept_json+="${kept_json:+,}$(js "$d")"
done
# The first 25 held back are named; holds counts them all.
[ "$holds" -eq 0 ] || held_json=",\"holds\":$holds,\"held\":[$held_json]"
summary="{\"v\":1,\"dump\":$(js "$name"),\"bytes\":$((bytes * 1024)),\"databases\":{$dbs_json},\"kept\":[$kept_json],\"free\":$((free * 1024))$held_json}"
say "$summary"
printf '%s' "$summary" >"$termlog" 2>/dev/null || true

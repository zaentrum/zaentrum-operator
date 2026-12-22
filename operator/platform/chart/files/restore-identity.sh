#!/bin/bash
# Brings the bundled identity provider in step with the install it runs in,
# after a restore. A set holds the provider's database and none of the
# platform's Secrets, so a set another install made brings that install's
# admin password and client secret along, and this install's jobs could not
# sign in. This runs as the second step of the restore Job
# (templates/postgres-restore.yaml), once files/postgres-restore.sh has
# recreated the databases, from the same Keycloak image the platform runs, and
# while the platform's Keycloak is stopped.
#
# The provider's own recovery (kc.sh bootstrap-admin) makes a temporary admin
# from the database's credentials alone. The provider then runs in here, on
# this pod's loopback alone, and with that admin
#
#   the provider's own admin — the account of the realm master that Secret
#   zaentrum-keycloak-admin names — gets the Secret's password, or is made
#   where the realm lacks it;
#   the client zaentrum-manager gets the secret of Secret zaentrum-keycloak;
#   an account of the realm whose password the platform keeps in a Secret gets
#   this install's: the self-test's, the demo user's and, while its one-time
#   password was never used, the first administrator's.
#
# The rest is done signed in as the provider's own admin, which shows that the
# operator's jobs can; then the temporary admin goes, and one an earlier run
# left behind. The one of a run that was killed goes with the realm Job, which
# runs after every restore (files/realm-config.sh). What is right already is
# not written, so a restore into the install that made the set changes nothing
# here, and a second run nothing more. Every other account keeps the password
# the set holds.
#
# A person's account may have the name of one of the platform's, and is not
# taken over. The platform's own are told by what the provider keeps of them:
#   - the provider's own admin has the mark is_temporary_admin, which the
#     provider sets on an admin it made at its first start or by its recovery,
#     and on no other. An account of that name without it, which this install's
#     password does not sign in to, ends the step: the restore has failed, and
#     says so.
#   - the realm import's accounts, admin and demo, have no creation time, as
#     every account made since has; and their password is still the platform's
#     while it dates from the provider's first start, or has the label this
#     step gives one it set, which a new password loses. The provider imports
#     the realm and then makes its own admin, in one transaction: a password
#     newer than that admin is one somebody chose, however soon.
#   - the self-test's has its address, in a domain that cannot exist.
# One of the last two kinds that is not the platform's, or whose password
# somebody changed, is left as it is, and the summary says so. So it does where
# a password of the set stays that this step would have changed: this install's
# Secret holds none, or the realm's password policy refuses it, as it would
# every time; and where the provider has admins of its own beside this
# install's.
#
# Secrets travel in the environment and on stdin only, never as an argument,
# and nothing here prints one. The termination message is the summary, or the
# reason the step failed. The databases are restored by then; restoring the
# same set again does it all again.
#
# Environment (set by the Job), besides the provider's own (KC_DB… and
# KC_HTTP…, as its Deployment has them, but for the loopback):
#   ADMIN_USERNAME, ADMIN_PASSWORD   from Secret zaentrum-keycloak-admin
#   MANAGER_SECRET                   from Secret zaentrum-keycloak
#   FIRST_ADMIN_PASSWORD  the first administrator's one-time password, from
#                         Secret zaentrum-keycloak-admin
#   DEMO_USER_PASSWORD    from Secret zaentrum-demo-user, when there is one
#   VERIFY_PASSWORD       from Secret zaentrum-verify, when there is one
#   VERIFY_EMAIL          the address of the self-test's account
set -euo pipefail
set -f

realm=${REALM:-zaentrum}
kcsh=${KC_SH:-/opt/keycloak/bin/kc.sh}
kcadm=${KCADM:-/opt/keycloak/bin/kcadm.sh}
termlog=${TERMINATION_LOG:-/dev/termination-log}
wait_seconds=${KC_WAIT_SECONDS:-300}
server=http://127.0.0.1:8080
manager=zaentrum-manager
prefix=zaentrum-restore-
# A temporary admin's name. The digits one by one: a range is the locale's.
temporary="^$prefix[0123456789abcdef]{16}\$"
keeps="keeps the password of the set"
# How long before the provider made its own admin a password of the import may
# date from: both come from one start, seconds apart.
first_start_ms=60000

tmp=$(mktemp -d)
cfg=$tmp/kcadm.config
err=$tmp/err
: >"$err"
temp="" temp_id="" pid="" ended=false

say() { printf 'restore-identity: %s\n' "$*"; }

# fail ends the step with its reason. The temporary admin goes first where the
# provider still answers; one that may stay is named. Never called in a command
# substitution, whose exit would not be the step's.
fail() {
	ended=true
	local reason=$*
	if [ -n "$temp" ] && { [ -z "$temp_id" ] || ! kc delete "users/$temp_id" -r master; }; then
		reason+="; the temporary admin $temp, whose password nobody holds, may be left in the realm master: the realm Job removes it once it can sign in"
	fi
	stop
	printf '%.3000s' "$reason" >"$termlog" 2>/dev/null || true
	printf 'restore-identity: %s\n' "$reason" >&2
	exit 1
}

# stop ends the provider that runs in here, and waits for it.
stop() {
	[ -n "$pid" ] || return 0
	kill "$pid" 2>/dev/null || true
	wait "$pid" 2>/dev/null || true
	pid=""
}

kc() { "$kcadm" "$@" --config "$cfg" 2>"$err"; }

# csv prints the fields $1 of what the rest asks for, a row a line.
csv() {
	local fields=$1
	shift
	kc get "$@" --fields "$fields" --format csv --noquotes
}

# js quotes a value as a JSON string.
js() {
	local s=$1 out="" c i
	s=${s//\\/\\\\}
	s=${s//\"/\\\"}
	for ((i = 0; i < ${#s}; i++)); do
		c=${s:i:1}
		if [[ $c == [[:cntrl:]] ]]; then
			printf -v c '\\u%04x' "'$c"
		fi
		out+=$c
	done
	printf '"%s"' "$out"
}

# why is kcadm's last line, the reason a call failed, with every secret this
# step holds taken out, as it is or as js writes it.
why() {
	local line secret quoted
	line=$(tail -n 1 "$err" 2>/dev/null || true)
	for secret in "${ADMIN_PASSWORD:-}" "${MANAGER_SECRET:-}" "${FIRST_ADMIN_PASSWORD:-}" "${DEMO_USER_PASSWORD:-}" \
		"${VERIFY_PASSWORD:-}" "${KC_DB_PASSWORD:-}" "${temp_password:-}"; do
		[ -n "$secret" ] || continue
		quoted=$(js "$secret")
		quoted=${quoted:1:${#quoted}-2}
		line=${line//"$quoted"/**********}
		line=${line//"$secret"/**********}
	done
	printf '%.240s' "${line:-no output}"
}

# signs_in says whether the account $2 of the realm $1 signs in with the
# password $3, and keeps the session in $4, which is a scratch file by default.
signs_in() {
	KC_CLI_PASSWORD=$3 "$kcadm" config credentials --server "$server" --realm "$1" --user "$2" --client admin-cli \
		--config "${4:-$tmp/probe.config}" >/dev/null 2>"$err"
}

# user_id prints the id of the account $2 of the realm $1, or nothing.
user_id() { csv id users -r "$1" -q "username=$2" -q exact=true; }

# set_password gives the account $2 (id $3) of the realm $1 the password $4;
# $5 is true for one that is asked to be changed at the next sign-in. It
# returns 1 where the realm's password policy refuses the password, which it
# would do every time: every message of a policy has a key invalidPassword….
set_password() {
	printf '{"type":"password","temporary":%s,"value":%s}' "${5:-false}" "$(js "$4")" |
		kc update "users/$3/reset-password" -r "$1" -f - -n && return 0
	grep -q '\[invalidPassword[A-Za-z]*\]' "$err" && return 1
	fail "cannot set the password of the account $2 of the realm $1: $(why)"
}

# unlock clears the failed sign-ins of the account $2 (id $3) of the realm $1,
# a probe's among them.
unlock() {
	kc delete "attack-detection/brute-force/users/$3" -r "$1" ||
		fail "cannot clear a sign-in lockout of the account $2 of the realm $1: $(why)"
}

# Whatever ends the step before its end is a failure that says so.
trap '$ended || fail "the step stopped before its end; the Job log says why"' EXIT

[ -n "${ADMIN_USERNAME:-}" ] && [ -n "${ADMIN_PASSWORD:-}" ] ||
	fail "Secret zaentrum-keycloak-admin holds no username and password of the provider's own admin"
[ -n "${MANAGER_SECRET:-}" ] ||
	fail "Secret zaentrum-keycloak holds no secret of the client $manager"

# ── the provider's own recovery, and the provider in here ───────────────────
random=$(head -c 40 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')
suffix=$(head -c 8 /dev/urandom | od -An -tx1 | tr -d ' \n')
temp_password=$random
[ "${#temp_password}" -ge 32 ] && [ "${#suffix}" -eq 16 ] || fail "cannot make a random password"
name=$prefix$suffix
say "the provider's recovery makes the temporary admin $name"
# From here on it may be there, whatever the recovery ends with.
temp=$name
RECOVERY_PASSWORD=$temp_password "$kcsh" bootstrap-admin user --username "$name" --password:env=RECOVERY_PASSWORD --no-prompt ||
	fail "the provider's own recovery failed; the Job log says why"

"$kcsh" start &
pid=$!
# The recovery's exit code does not say whether it made the admin: its sign-in
# does. A provider that is still starting is waited for; an admin it refuses
# is not there.
deadline=$((SECONDS + wait_seconds))
until signs_in master "$name" "$temp_password" "$cfg"; do
	if grep -q 'invalid_grant' "$err"; then
		temp=""
		fail "the provider's own recovery made no admin; the Job log says why"
	fi
	kill -0 "$pid" 2>/dev/null ||
		fail "the provider does not start over the restored database; the Job log says why"
	[ "$SECONDS" -lt "$deadline" ] ||
		fail "the provider did not answer within $wait_seconds seconds: $(why)"
	sleep 2
done
temp_id=$(user_id master "$temp") && [ -n "$temp_id" ] ||
	fail "cannot look up the temporary admin $temp: $(why)"

# When the provider first started: when it made the oldest of its own admins, a
# restore's temporary ones aside, this run's among them. One of another name
# than this install's keeps the password of the set.
done_=() left=() first_start=""
rows=$(csv createdTimestamp,username users -r master -q q=is_temporary_admin:true) ||
	fail "cannot look up the provider's own admins: $(why)"
while IFS=, read -r date name; do
	[[ $date =~ ^[0-9]+$ && ! $name =~ $temporary ]] || continue
	[ -n "$first_start" ] && [ "$date" -ge "$first_start" ] || first_start=$date
	# The provider keeps usernames in lower case.
	grep -qixF -- "$ADMIN_USERNAME" <<<"$name" || left+=("the realm master's admin $name, which $keeps")
done <<<"$rows"

# ── the provider's own admin ────────────────────────────────────────────────
id=$(user_id master "$ADMIN_USERNAME") ||
	fail "cannot look up the account $ADMIN_USERNAME of the realm master: $(why)"
if [ -z "$id" ]; then
	# The admin of the install that made the set had another name; that one
	# keeps its password. Made by the recovery too, which marks it. It is a
	# second provider beside the one that runs in here: with a small heap, both
	# fit the container's memory.
	RECOVERY_PASSWORD=$ADMIN_PASSWORD JAVA_OPTS_KC_HEAP="-Xms64m -Xmx256m" "$kcsh" bootstrap-admin user --username "$ADMIN_USERNAME" --password:env=RECOVERY_PASSWORD --no-prompt ||
		fail "the provider's own recovery could not make the admin $ADMIN_USERNAME of the realm master; the Job log says why"
	done_+=("made the realm master's admin $ADMIN_USERNAME")
	say "${done_[0]}"
elif ! signs_in master "$ADMIN_USERNAME" "$ADMIN_PASSWORD"; then
	# Looked for, not read by its id: only so does the provider show the mark.
	account=$(kc get users -r master -q "username=$ADMIN_USERNAME" -q exact=true) && actions=$(csv requiredActions "users/$id" -r master) ||
		fail "cannot read the account $ADMIN_USERNAME of the realm master: $(why)"
	grep -q '"is_temporary_admin" *: *\[ *"true" *\]' <<<"$account" ||
		fail "the realm master of the set holds an account $ADMIN_USERNAME that is not marked as the provider's own admin, and it was left as it is: name another username in Secret zaentrum-keycloak-admin"
	if ! grep -q '"enabled" *: *true' <<<"$account" || [ -n "$actions" ]; then
		kc update "users/$id" -r master -s enabled=true -s 'requiredActions=[]' ||
			fail "cannot enable the admin $ADMIN_USERNAME of the realm master: $(why)"
	fi
	set_password master "$ADMIN_USERNAME" "$id" "$ADMIN_PASSWORD" ||
		fail "the password policy of the realm master refuses the password of Secret zaentrum-keycloak-admin: $(why)"
	unlock master "$ADMIN_USERNAME" "$id"
	done_+=("set the password of the realm master's admin $ADMIN_USERNAME")
	say "${done_[0]}"
fi
# From here on as the provider's own admin, as the operator's jobs sign in.
signs_in master "$ADMIN_USERNAME" "$ADMIN_PASSWORD" "$tmp/admin.config" ||
	fail "the realm master's admin $ADMIN_USERNAME does not sign in with the password of Secret zaentrum-keycloak-admin: $(why)"

# ── the realm: the client, then the accounts ────────────────────────────────

# keep_account gives the account $1 the password $2, of Secret $3, where the
# account is the platform's own; $4 is how it is told (imported or address) and
# $5 whether the password is one-time.
keep_account() {
	local account=$1 password=$2 secret=$3 kind=$4 once=$5 id created actions rows row date label own=false
	id=$(user_id "$realm" "$account") ||
		fail "cannot look up the account $account of the realm $realm: $(why)"
	[ -n "$id" ] || return 0
	if [ "$kind" = address ]; then
		row=$(csv email "users/$id" -r "$realm") ||
			fail "cannot read the account $account of the realm $realm: $(why)"
		if [ -z "${VERIFY_EMAIL:-}" ] || [ "$row" != "$VERIFY_EMAIL" ]; then
			left+=("$account, not the platform's own")
			return 0
		fi
	else
		created=$(csv createdTimestamp "users/$id" -r "$realm") && actions=$(csv requiredActions "users/$id" -r "$realm") &&
			rows=$(csv type,createdDate,userLabel "users/$id/credentials" -r "$realm") ||
			fail "cannot read the account $account of the realm $realm: $(why)"
		if [ -n "$created" ]; then
			left+=("$account, not the platform's own")
			return 0
		fi
		# A one-time password is asked to be changed until somebody did: then
		# the account is a person's, as any other.
		if $once && [[ $actions != *UPDATE_PASSWORD* ]]; then
			return 0
		fi
		row=$(sed -n '/^password,/p' <<<"$rows" | sed -n 1p)
		row=${row#password,}
		date=${row%%,*} label=${row#*,}
		if [ "$label" = "$secret" ]; then
			own=true
		elif [ -z "$first_start" ]; then
			left+=("$account, whose password may be one somebody chose")
			return 0
		elif [[ $date =~ ^[0-9]+$ ]]; then
			((date > first_start || first_start - date > first_start_ms)) || own=true
		fi
		if ! $own; then
			left+=("$account, whose password was changed")
			return 0
		fi
	fi

	if [ -z "$password" ]; then
		left+=("$account, which $keeps: Secret $secret holds none here")
		return 0
	fi
	if signs_in "$realm" "$account" "$password"; then
		return 0
	fi
	# The right one-time password signs nobody in before it is changed.
	if ! { $once && grep -qi 'not fully set up' "$err"; }; then
		if ! set_password "$realm" "$account" "$id" "$password" "$once"; then
			left+=("$account, which $keeps: the realm's password policy refuses this install's: $(why)")
			unlock "$realm" "$account" "$id"
			return 0
		fi
		done_+=("set the password of $account")
		say "set the password of $account to the one of Secret $secret"
		if [ "$kind" = imported ]; then
			rows=$(csv id,type "users/$id/credentials" -r "$realm") ||
				fail "cannot read the account $account of the realm $realm: $(why)"
			row=$(sed -n 's/^\([^,]*\),password$/\1/p' <<<"$rows" | sed -n 1p)
			printf '%s' "$secret" |
				kc update "users/$id/credentials/$row/userLabel" -r "$realm" -f - -n -h Content-Type=text/plain ||
				fail "cannot label the password of the account $account of the realm $realm: $(why)"
		fi
	fi
	unlock "$realm" "$account" "$id"
}

cfg=$tmp/admin.config lacks=""
realms=$(csv realm realms) ||
	fail "the realm master's admin $ADMIN_USERNAME cannot read the realms: $(why)"
if ! grep -qxF "$realm" <<<"$realms"; then
	# The provider imports the realm, with this install's Secrets, at its start.
	lacks="; the set has no realm $realm: the provider imports it as it starts"
else
	client=$(csv id clients -r "$realm" -q "clientId=$manager") ||
		fail "cannot look up the client $manager in the realm $realm: $(why)"
	[ -n "$client" ] ||
		fail "the realm $realm of the set has no client $manager"
	have=$(csv value "clients/$client/client-secret" -r "$realm") ||
		fail "cannot read the secret of the client $manager: $(why)"
	if [ "$have" != "$MANAGER_SECRET" ]; then
		printf '{"secret":%s}' "$(js "$MANAGER_SECRET")" | kc update "clients/$client" -r "$realm" -f - -m ||
			fail "cannot set the secret of the client $manager: $(why)"
		have=$(csv value "clients/$client/client-secret" -r "$realm") ||
			fail "cannot read the secret of the client $manager: $(why)"
		[ "$have" = "$MANAGER_SECRET" ] ||
			fail "the client $manager did not take the secret of Secret zaentrum-keycloak"
		done_+=("set the secret of $manager")
		say "set the secret of $manager to the one of Secret zaentrum-keycloak"
	fi
	have=""
	keep_account zaentrum-verify "${VERIFY_PASSWORD:-}" zaentrum-verify address false
	keep_account demo "${DEMO_USER_PASSWORD:-}" zaentrum-demo-user imported false
	keep_account admin "${FIRST_ADMIN_PASSWORD:-}" zaentrum-keycloak-admin imported true
fi

# ── what the recovery made goes ─────────────────────────────────────────────
rows=$(csv id,username users -r master -q "username=$prefix") ||
	fail "cannot look up the temporary admins: $(why)"
while IFS=, read -r id name; do
	[[ $name =~ $temporary ]] || continue
	kc delete "users/$id" -r master ||
		fail "cannot remove the temporary admin $name: $(why)"
	[ "$name" != "$temp" ] || temp="" temp_id=""
	say "removed the temporary admin $name"
done <<<"$rows"
[ -z "$temp" ] || fail "the temporary admin was not found to be removed"
stop
ended=true

summary="the identity provider is in step"
if [ ${#done_[@]} -gt 0 ]; then
	list=$(printf '%s, ' "${done_[@]}")
	summary+=": ${list%, }"
fi
if [ ${#left[@]} -gt 0 ]; then
	list=$(printf '%s; ' "${left[@]}")
	summary+="; left as the set has it: ${list%; }"
fi
summary+=$lacks
say "$summary"
printf '%.3000s' "$summary" >"$termlog" 2>/dev/null || true

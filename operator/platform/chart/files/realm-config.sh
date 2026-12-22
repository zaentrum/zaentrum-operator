#!/bin/bash
# Brings what the platform decides about the bundled realm into the realm
# itself. The realm import writes it only when the realm is first made; an
# install whose realm is older still has whatever was imported then — redirect
# URIs that allowed any site, say. This runs as the realm Job
# (templates/realm.yaml), from the same Keycloak image the platform runs, after
# every install and upgrade that changes what it sets, and after every restore.
#
# First it removes from the realm master a temporary admin that a restore left
# there. Then, for each client in REALM_CLIENTS it sets exactly the redirect URIs, web
# origins and post-logout redirect URIs the chart derived from the platform's
# own origins (z.realmClients), and how the client signs people in as the realm
# import has it: a public client, the flows it allows — the TV apps' client the
# device grant, the phone apps' the authorization code — and none other, PKCE
# on them (z.realmSettings). Nothing else of the client: every other setting
# and attribute stays as it is. A client that already has them is left alone.
# One the realm lacks — a realm imported before the chart had it, or one
# deleted since — is made as the import makes it (REALM_CLIENT_JSON).
#
# Then the client portal-api manages the realm's people with (PEOPLE_CLIENT):
# made as the import makes it when the realm lacks it, signing in as the import
# says (PEOPLE_SETTINGS: confidential, the client credentials grant and no
# other), with the secret in Secret zaentrum-people when there is one, and its
# service account holding exactly the realm-management roles PEOPLE_ROLES
# (view-users, query-users, manage-users) — no other client role, no realm
# role but the realm's default roles. A role someone granted it by hand goes.
#
# Then a person's rights: the user attributes max_rating, libraries,
# downloads, max_height and max_streams, each declared in the realm's user
# profile as PROFILE_ATTRIBUTES says — Keycloak keeps no attribute its profile
# does not declare — so that only an admin sees or changes it. Of one the
# profile declares otherwise, the platform's part is set in its place — its
# validations, who may see and change it, whether it takes several, and that
# it is not required — and its name to show, annotations and group stay; every
# other attribute of the profile, one an admin declared among them, stays.
# Then each protocol mapper of TOKEN_MAPPERS on each of its clients: the ones
# that put those attributes into the access token as claims of the same names,
# and the one that puts the time of the sign-in there, auth_time, from the
# sign-in's session, so that a renewed token says when its person signed in,
# not when it was renewed. A mapper of that name whose config is not as the
# line says is set so in place. One of another kind is made anew, and the
# client loses the audience first, so that a make that fails leaves it with
# tokens chino-api refuses, never ones it takes without the right. Every other
# mapper of the client stays. Then, the same way, on each client of
# AUDIENCE_CLIENTS the mapper AUDIENCE_MAPPER_JSON that makes its access tokens
# ones chino-api takes (the audience chino) — after the rights, so that no run
# gives a client that audience before the rights, and back to a client that
# lost it above. The realm
# stops asking people at sign-in to complete their profile (the required action
# VERIFY_PROFILE): a person here may have no email, and a child no last name.
# And a realm without a password policy gets PASSWORD_POLICY.
#
# Then the realm's mail settings (smtpServer): the platform's mail server, as
# MAIL_HOST and the rest say — the server, the port, the encryption, the
# sender, the user and, from Secret MAIL_SECRET, the user's password — or none
# at all where the platform's mail is not set up. Keycloak shows a password it
# keeps only as **********, so a password cannot be compared: a run that signs
# in with one writes the settings, the password with them. Settings without a
# password that are so already are left alone. While Secret MAIL_SECRET holds
# no password, or a user has no Secret named, the realm's settings stay as they
# are. Each write is a merge, kcadm's own (-m, or -s): kcadm reads the realm,
# changes what the write names and puts the realm back whole, so every other
# setting keeps the value it had, one set in Keycloak's console among them; a
# body put on its own would set the device code, CIBA and PAR settings back to
# their defaults. The mail settings alone are the platform's: a write replaces
# them whole, deleting what of them it does not name.
#
# Then the realm's password reset, by its mail settings as they are now: on
# while they name a server, off while they name none, so that the sign-in page
# never offers a link nothing could send. Before it is switched on, a realm
# without an email theme gets EMAIL_THEME, the chart's, whose password reset
# mail has the platform's words; an email theme someone chose stays.
#
# Then the demo user. A realm imported without Secret zaentrum-demo-user gave it
# the password "${DEMO_USER_PASSWORD}" — Keycloak leaves a placeholder it cannot
# resolve as it is — the same on every such install. If it still signs in with
# that, it gets the Secret's password, or, without one, is disabled. A demo
# user with a password of its own is left alone; the probe costs it one failed
# sign-in.
#
# Then, last, where the admin console signs in: the master realm's frontend
# URL, MASTER_FRONTEND_URL — the port-forward's address while the console is
# not on the public host, so its sign-in pages stay on the port-forward with
# it, or unset when it is. Last, because Keycloak refuses every master token
# issued before that changes, this run's own included.
#
# Secrets travel in the environment only: kcadm reads the bootstrap admin's
# password from KC_CLI_PASSWORD. Nothing here prints one. On failure the
# reason, and only the reason, is the termination message, which the operator
# reports in the RealmConfigured condition; on success it is the summary.
#
# Environment (set by the Job):
#   KC_SERVER        the in-cluster admin API base, e.g. http://keycloak:80/auth
#   KC_ADMIN_USER    the master realm's bootstrap admin (zaentrum-keycloak-admin)
#   KC_CLI_PASSWORD  its password (read by kcadm itself)
#   REALM_CLIENTS    one line per client:
#                      <clientId>|<redirect URIs>|<web origins>|<post-logout URIs>|<settings>
#                    the URIs separated by spaces, the post-logout ones by ##
#                    (Keycloak's own separator), each list possibly empty; the
#                    settings space-separated name=value, a client field or,
#                    with a dot in its name, an attribute
#   REALM_CLIENT_JSON  one line per client: <clientId> <its representation, as
#                    the realm import has it>, for a client the realm lacks
#   PEOPLE_CLIENT    the people client's clientId; unset: no such client
#   PEOPLE_CLIENT_JSON  its representation, as the realm import has it
#   PEOPLE_SETTINGS  how it signs in, as REALM_CLIENTS' settings
#   PEOPLE_ROLES     its service account's realm-management roles, by name
#   PEOPLE_CLIENT_SECRET  from Secret zaentrum-people, when there is one
#   PROFILE_ATTRIBUTES  one line per user attribute of a person's rights:
#                      <check>|<the attribute, as the realm's user profile
#                      declares it>
#                    the check the part of it that must be so: a projection of
#                    the profile's attributes, as Keycloak answers it, without
#                    its spaces
#   TOKEN_MAPPERS    one line per protocol mapper that puts a right, or the
#                    time of the sign-in, into the access tokens:
#                      <clients>|<config>|<the mapper>
#                    the clients space-separated, the config space-separated
#                    name=value, the mapper its representation
#   AUDIENCE_CLIENTS the clients whose access tokens chino-api takes
#   AUDIENCE_MAPPER_JSON    the protocol mapper that gives them its audience
#   AUDIENCE_MAPPER_CONFIG  its config, space-separated name=value
#   PASSWORD_POLICY  the password policy of a realm that has none
#   EMAIL_THEME      the email theme of a realm that has none: the chart's
#   MAIL_HOST        the SMTP server the realm sends its mail through; not set
#                    at all: the platform's mail is not set up, and the realm's
#                    mail settings are cleared
#   MAIL_PORT        its port
#   MAIL_ENCRYPTION  starttls, tls or none
#   MAIL_FROM        the sender's address
#   MAIL_FROM_NAME   the sender's name, as a mail program shows it
#   MAIL_USERNAME    the name the realm signs in to the server with; unset or
#                    empty: it does not sign in
#   MAIL_SECRET      the Secret the user's password is in
#   MAIL_PASSWORD    from Secret MAIL_SECRET, when it holds one
#   MASTER_FRONTEND_URL  the master realm's frontend URL; empty unsets it.
#                    Not set at all: left as it is.
#   DEMO_USER_PASSWORD   from Secret zaentrum-demo-user, when there is one
set -euo pipefail
# The lists are split into words below; a pattern such as zae's
# http://localhost/* must stay a word, never a file name.
set -f

realm=${REALM:-zaentrum}
kcadm=${KCADM:-/opt/keycloak/bin/kcadm.sh}
termlog=${TERMINATION_LOG:-/dev/termination-log}
# Keycloak may still be starting; how long to keep asking it.
wait_seconds=${KC_WAIT_SECONDS:-300}

tmp=$(mktemp -d)
cfg=$tmp/kcadm.config
err=$tmp/err
: >"$err"

fail() {
	printf '%s' "$*" >"$termlog" 2>/dev/null || true
	printf 'realm-config: %s\n' "$*" >&2
	exit 1
}

kc() { "$kcadm" "$@" --config "$cfg" 2>"$err"; }

# why is kcadm's last line, the reason a call failed, cut to 240 characters.
# Should it hold the mail server's password, as it is or as js() writes it,
# the password is taken out before the line is printed.
why() {
	local line pw
	line=$(tail -n 1 "$err" 2>/dev/null || true)
	if [ -n "${MAIL_PASSWORD:-}" ]; then
		line=${line//"$MAIL_PASSWORD"/**********}
		pw=$(js "$MAIL_PASSWORD")
		pw=${pw#\"}
		pw=${pw%\"}
		line=${line//"$pw"/**********}
	fi
	printf '%.240s' "${line:-no output}"
}

# js quotes a value as a JSON string: the backslash, the quote and every
# control character escaped, so that any value makes valid JSON.
js() {
	local s=$1 out="" c i
	s=${s//\\/\\\\}
	s=${s//\"/\\\"}
	s=${s//$'\t'/\\t}
	s=${s//$'\r'/\\r}
	s=${s//$'\n'/\\n}
	if [[ $s == *[[:cntrl:]]* ]]; then
		for ((i = 0; i < ${#s}; i++)); do
			c=${s:i:1}
			if [[ $c == [[:cntrl:]] ]]; then
				printf -v c '\\u%04x' "'$c"
			fi
			out+=$c
		done
		s=$out
	fi
	printf '"%s"' "$s"
}

# jsarr makes a JSON array of the words it is given.
jsarr() {
	local out="" w
	for w in "$@"; do
		out+="${out:+,}$(js "$w")"
	done
	printf '[%s]' "$out"
}

# sorted splits $1 on the separator $2 and prints the parts sorted, one a line.
sorted() {
	local list=$1 sep=$2
	[ -n "$list" ] || return 0
	printf '%s\n' "${list//$sep/$'\n'}" | sed '/^$/d' | LC_ALL=C sort
}

[ -n "${REALM_CLIENTS:-}" ] ||
	fail "REALM_CLIENTS names no client"
[ -n "${KC_ADMIN_USER:-}" ] && [ -n "${KC_CLI_PASSWORD:-}" ] ||
	fail "Secret zaentrum-keycloak-admin holds no bootstrap admin username and password"

# Keycloak that is still starting is waited for; credentials it refuses are
# not, since asking again would not change its answer.
deadline=$((SECONDS + wait_seconds))
until kc config credentials --server "$KC_SERVER" --realm master --user "$KC_ADMIN_USER" >/dev/null; do
	if [ "$SECONDS" -ge "$deadline" ] || grep -q 'invalid_grant' "$err"; then
		fail "cannot sign in to the Keycloak admin API at $KC_SERVER as the bootstrap admin: $(why)"
	fi
	sleep 5
done

# What a restore's recovery made. The restore Job's second step
# (files/restore-identity.sh) makes a temporary admin in the realm master and
# removes it; a step that was killed could not. First of all, so that nothing
# that fails below keeps such an admin. The accounts of exactly that name go
# and no other: zaentrum-restore- and 16 hexadecimal digits, which stand one by
# one here as a range is the locale's.
recovered="" removed=()
temporary='^zaentrum-restore-[0123456789abcdef]{16}$'
rows=$(kc get users -r master -q username=zaentrum-restore- --fields id,username --format csv --noquotes) ||
	fail "cannot look up a restore's temporary admins in the realm master: $(why)"
while IFS=, read -r id name; do
	[[ $name =~ $temporary ]] || continue
	kc delete "users/$id" -r master ||
		fail "cannot remove the temporary admin $name of the realm master: $(why)"
	removed+=("$name")
	echo "realm-config: removed the temporary admin $name, which a restore left in the realm master"
done <<<"$rows"
[ ${#removed[@]} -eq 0 ] || recovered="removed the temporary admins a restore left: ${removed[*]}"

# keep_settings makes the client $1 (id $2) sign people in as the settings $3
# say: space-separated name=value, a client field or, with a dot in its name,
# an attribute. A field reads as true or false; an attribute the client does
# not have reads as empty, which for a switch means off. What differs is set
# with one merge — what is named changes, nothing else — and said in
# $changed, which is empty when the client was so already.
keep_settings() {
	local client=$1 id=$2 settings=$3 setting name value have fields="" attrs="" body
	changed=""
	for setting in $settings; do
		name=${setting%%=*} value=${setting#*=}
		case $name in
		*.*) have=$(kc get "clients/$id" -r "$realm" --fields "attributes($name)" --format csv --noquotes) ;;
		*) have=$(kc get "clients/$id" -r "$realm" --fields "$name" --format csv --noquotes) ;;
		esac || fail "cannot read the client $client: $(why)"
		if [ "$have" = "$value" ] || { [ -z "$have" ] && [ "$value" = false ]; }; then
			continue
		fi
		case $name in
		*.*) attrs+="${attrs:+,}$(js "$name"):$(js "$value")" ;;
		*) fields+="${fields:+,}$(js "$name"):$value" ;;
		esac
		changed+="${changed:+; }$name ${have:-unset} -> $value"
	done
	if [ -n "$changed" ]; then
		body="{${fields}${fields:+${attrs:+,}}${attrs:+\"attributes\":{$attrs}}}"
		printf '%s' "$body" | kc update "clients/$id" -r "$realm" -f - -m ||
			fail "cannot set how the client $client signs in: $(why)"
	fi
}

# client_id prints the id of the client $1 in the realm, or nothing when the
# realm has none of that clientId.
client_id() {
	kc get clients -r "$realm" -q "clientId=$1" --fields id --format csv --noquotes ||
		fail "cannot look up the client $1 in realm $realm: $(why)"
}

# keep_mapper gives each client of $3 the protocol mapper $1 — its
# representation, as the realm import has it — and sets one of that name whose
# config is not $2 (space-separated name=value) to $1 in place, its id kept; a
# mapper that is so already is left alone. One of that name and another kind
# cannot be set so: it is removed and made anew, and where $6 names a mapper —
# the one that makes the client's tokens ones chino-api takes — the client
# loses that one first, so that a make that fails leaves tokens chino-api
# refuses rather than ones it takes without this mapper's claim; the audience
# step gives it back. $4 says what the mapper does, for the log, and $5 names
# where $1 came from. The clients it gave the mapper are left in $mapped,
# those the realm lacks in $unmapped.
keep_mapper() {
	local json=$1 config=$2 clients=$3 what=$4 from=$5 guard=${6:-} mapper kind client id models mid gid have same_kind as_wanted pair
	mapped=() unmapped=()
	[[ $json =~ \"name\":\"([^\"]+)\" ]] ||
		fail "$from names no mapper"
	mapper=${BASH_REMATCH[1]}
	[[ $json =~ \"protocolMapper\":\"([^\"]+)\" ]] ||
		fail "$from names no kind of mapper"
	kind=${BASH_REMATCH[1]}
	for client in $clients; do
		id=$(client_id "$client")
		if [ -z "$id" ]; then
			unmapped+=("$client")
			continue
		fi
		models=$(kc get "clients/$id/protocol-mappers/models" -r "$realm" --fields id,name --format csv --noquotes) ||
			fail "cannot read the protocol mappers of the client $client: $(why)"
		mid=$(printf '%s\n' "$models" | sed -n "s/^\([^,]*\),$mapper\$/\1/p" | head -n 1)
		if [ -n "$mid" ]; then
			have=$(kc get "clients/$id/protocol-mappers/models/$mid" -r "$realm") ||
				fail "cannot read the mapper $mapper of the client $client: $(why)"
			same_kind=true
			grep -qF "\"protocolMapper\" : \"$kind\"" <<<"$have" || same_kind=false
			as_wanted=$same_kind
			for pair in $config; do
				grep -qF "\"${pair%%=*}\" : \"${pair#*=}\"" <<<"$have" || as_wanted=false
			done
			if $as_wanted; then
				continue
			fi
			if $same_kind; then
				# Set in place: Keycloak takes the whole representation, with
				# the mapper's id, and the client never goes without it.
				printf '{"id":%s,%s' "$(js "$mid")" "${json#\{}" |
					kc update "clients/$id/protocol-mappers/models/$mid" -r "$realm" -f - ||
					fail "cannot set the mapper $mapper of the client $client: $(why)"
				echo "realm-config: $client: the mapper $mapper $what, set in place"
				mapped+=("$client")
				continue
			fi
			if [ -n "$guard" ]; then
				gid=$(printf '%s\n' "$models" | sed -n "s/^\([^,]*\),$guard\$/\1/p" | head -n 1)
				if [ -n "$gid" ]; then
					kc delete "clients/$id/protocol-mappers/models/$gid" -r "$realm" ||
						fail "cannot remove the mapper $guard of the client $client: $(why)"
					echo "realm-config: $client: the mapper $guard removed while $mapper is made anew"
				fi
			fi
			kc delete "clients/$id/protocol-mappers/models/$mid" -r "$realm" ||
				fail "cannot remove the mapper $mapper of the client $client: $(why)"
		fi
		printf '%s' "$json" | kc create "clients/$id/protocol-mappers/models" -r "$realm" -f - >/dev/null ||
			fail "cannot give the client $client the mapper $mapper: $(why)"
		echo "realm-config: $client: the mapper $mapper $what"
		mapped+=("$client")
	done
}

# imported prints the realm import's representation of a client, or fails.
imported() {
	local want=$1 name rep
	while read -r name rep; do
		if [ "$name" = "$want" ] && [ -n "$rep" ]; then
			printf '%s' "$rep"
			return 0
		fi
	done <<<"${REALM_CLIENT_JSON:-}"
	return 1
}

set_clients=() set_flows=() made=() same=() missing=()
while IFS='|' read -r client redirects origins logout settings; do
	[ -n "$client" ] || continue
	id=$(kc get clients -r "$realm" -q "clientId=$client" --fields id --format csv --noquotes) ||
		fail "cannot look up the client $client in realm $realm: $(why)"
	if [ -z "$id" ]; then
		# The import's representation carries the redirects and settings
		# above already: made so, it is in step.
		if ! rep=$(imported "$client"); then
			missing+=("$client")
			continue
		fi
		printf '%s' "$rep" | kc create clients -r "$realm" -f - >/dev/null ||
			fail "cannot make the client $client: $(why)"
		echo "realm-config: $client: made, as the realm import makes it"
		made+=("$client")
		continue
	fi

	# How the client signs people in.
	keep_settings "$client" "$id" "$settings"
	flows=$changed
	if [ -n "$flows" ]; then
		echo "realm-config: $client: $flows"
		set_flows+=("$client")
	fi

	want="$(sorted "$redirects" ' ')
--
$(sorted "$origins" ' ')
--
$(sorted "$logout" '##')"
	have_redirects=$(kc get "clients/$id" -r "$realm" --fields redirectUris --format csv --noquotes) ||
		fail "cannot read the client $client: $(why)"
	have_origins=$(kc get "clients/$id" -r "$realm" --fields webOrigins --format csv --noquotes) ||
		fail "cannot read the client $client: $(why)"
	have_logout=$(kc get "clients/$id" -r "$realm" --fields 'attributes(post.logout.redirect.uris)' --format csv --noquotes) ||
		fail "cannot read the client $client: $(why)"
	have="$(sorted "$have_redirects" ',')
--
$(sorted "$have_origins" ',')
--
$(sorted "$have_logout" '##')"
	if [ "$want" = "$have" ]; then
		[ -n "$flows" ] || same+=("$client")
		continue
	fi

	# A merge: the lists are replaced, every other setting and attribute of
	# the client is kept. An empty post-logout value removes the attribute.
	# shellcheck disable=SC2086 # the lists are space-separated words
	body="{\"redirectUris\":$(jsarr $redirects),\"webOrigins\":$(jsarr $origins),\"attributes\":{\"post.logout.redirect.uris\":$(js "$logout")}}"
	printf '%s' "$body" | kc update "clients/$id" -r "$realm" -f - -m ||
		fail "cannot set the redirects of the client $client: $(why)"
	echo "realm-config: $client: redirect URIs [${have_redirects}] -> [${redirects// /,}]; web origins [${have_origins}] -> [${origins// /,}]; post-logout [${have_logout}] -> [${logout}]"
	set_clients+=("$client")
done <<<"$REALM_CLIENTS"

# The people client: portal-api manages the realm's people with it, and with
# nothing more than that.
people=() people_secret=""
if [ -n "${PEOPLE_CLIENT:-}" ]; then
	client=$PEOPLE_CLIENT
	id=$(client_id "$client")
	if [ -z "$id" ]; then
		[ -n "${PEOPLE_CLIENT_JSON:-}" ] || fail "PEOPLE_CLIENT_JSON holds no representation of the client $client"
		printf '%s' "$PEOPLE_CLIENT_JSON" | kc create clients -r "$realm" -f - >/dev/null ||
			fail "cannot make the client $client: $(why)"
		id=$(client_id "$client")
		[ -n "$id" ] || fail "the client $client was made, and cannot be found"
		echo "realm-config: $client: made, as the realm import makes it"
		people+=("made")
	fi

	keep_settings "$client" "$id" "${PEOPLE_SETTINGS:-}"
	if [ -n "$changed" ]; then
		echo "realm-config: $client: $changed"
		people+=("set how it signs in")
	fi

	# The secret portal-api signs in with. Read and compared here, never
	# printed; it reaches Keycloak as a JSON body on stdin, written by shell
	# builtins. Without the Secret the client keeps a secret nobody holds,
	# and the People page answers that it is not set up.
	if [ -n "${PEOPLE_CLIENT_SECRET:-}" ]; then
		have=$(kc get "clients/$id/client-secret" -r "$realm" --fields value --format csv --noquotes) ||
			fail "cannot read the secret of the client $client: $(why)"
		if [ "$have" != "$PEOPLE_CLIENT_SECRET" ]; then
			printf '{"secret":%s}' "$(js "$PEOPLE_CLIENT_SECRET")" | kc update "clients/$id" -r "$realm" -f - -m ||
				fail "cannot set the secret of the client $client: $(why)"
			echo "realm-config: $client: its secret is the one in Secret zaentrum-people now"
			people+=("set its secret")
		fi
		have=""
	else
		people_secret="no Secret zaentrum-people holds the secret of $client"
		echo "realm-config: $client: $people_secret"
	fi

	# Its service account: PEOPLE_ROLES of realm-management, no other client
	# role, and no realm role but the realm's default roles.
	sa=$(kc get "clients/$id/service-account-user" -r "$realm" --fields id --format csv --noquotes) ||
		fail "cannot read the service account of the client $client: $(why)"
	[ -n "$sa" ] || fail "the client $client has no service account"
	granted=$(kc get-roles -r "$realm" --uid "$sa" --cclientid realm-management --fields name --format csv --noquotes) ||
		fail "cannot read the realm-management roles of the client $client: $(why)"
	add=() drop=() roles_changed=""
	for role in ${PEOPLE_ROLES:-}; do
		if ! grep -qxF -- "$role" <<<"$granted"; then
			add+=(--rolename "$role")
			roles_changed+="${roles_changed:+, }+$role"
		fi
	done
	while IFS= read -r role; do
		[ -n "$role" ] || continue
		case " ${PEOPLE_ROLES:-} " in
		*" $role "*) ;;
		*)
			drop+=(--rolename "$role")
			roles_changed+="${roles_changed:+, }-$role"
			;;
		esac
	done <<<"$granted"
	if [ ${#add[@]} -gt 0 ]; then
		kc add-roles -r "$realm" --uid "$sa" --cclientid realm-management "${add[@]}" ||
			fail "cannot grant the client $client its realm-management roles: $(why)"
	fi
	if [ ${#drop[@]} -gt 0 ]; then
		kc remove-roles -r "$realm" --uid "$sa" --cclientid realm-management "${drop[@]}" ||
			fail "cannot remove the extra realm-management roles of the client $client: $(why)"
	fi
	realm_roles=$(kc get-roles -r "$realm" --uid "$sa" --fields name --format csv --noquotes) ||
		fail "cannot read the realm roles of the client $client: $(why)"
	drop=()
	while IFS= read -r role; do
		case $role in
		"" | "default-roles-$realm") ;;
		*)
			drop+=(--rolename "$role")
			roles_changed+="${roles_changed:+, }-$role"
			;;
		esac
	done <<<"$realm_roles"
	if [ ${#drop[@]} -gt 0 ]; then
		kc remove-roles -r "$realm" --uid "$sa" "${drop[@]}" ||
			fail "cannot remove the realm roles of the client $client: $(why)"
	fi
	mappings=$(kc get "users/$sa/role-mappings" -r "$realm") ||
		fail "cannot read the role mappings of the client $client: $(why)"
	others=$(printf '%s\n' "$mappings" | grep -o '"client" *: *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' || true)
	while IFS= read -r other; do
		[ -n "$other" ] && [ "$other" != realm-management ] || continue
		names=$(kc get-roles -r "$realm" --uid "$sa" --cclientid "$other" --fields name --format csv --noquotes) ||
			fail "cannot read the $other roles of the client $client: $(why)"
		drop=()
		while IFS= read -r role; do
			if [ -n "$role" ]; then
				drop+=(--rolename "$role")
				roles_changed+="${roles_changed:+, }-$other/$role"
			fi
		done <<<"$names"
		if [ ${#drop[@]} -gt 0 ]; then
			kc remove-roles -r "$realm" --uid "$sa" --cclientid "$other" "${drop[@]}" ||
				fail "cannot remove the $other roles of the client $client: $(why)"
		fi
	done <<<"$others"
	if [ -n "$roles_changed" ]; then
		echo "realm-config: $client: its service account's roles: $roles_changed"
		people+=("set its roles ($roles_changed)")
	fi
fi

# A person's rights. First the user attributes: Keycloak keeps no attribute
# the realm's user profile does not declare, and one a person could change
# would limit nothing. The profile is read once; an attribute whose check is
# not in it is declared at the end of the list, or, where the profile has one
# of its name, the part the check holds is set in its place: its validations,
# who may see and change it, whether it takes several, and that it is not
# required. Its name to show, annotations and group stay, as every other
# attribute does.
check_form='^[{]"name":"[^"]*","validations":(.*),"permissions":(.*),"multivalued":(true|false)[}]$'
profile="" declared=() redeclared=()
if [ -n "${PROFILE_ATTRIBUTES:-}" ]; then
	have=$(kc get users/profile -r "$realm" \
		--fields 'attributes(name,validations(integer(min,max),options(options),pattern(pattern)),required(roles,scopes),permissions(view,edit),multivalued)') ||
		fail "cannot read the user profile of realm $realm: $(why)"
	have=$(printf '%s' "$have" | tr -d '\n' | sed 's/ //g')
	while IFS='|' read -r check declaration; do
		[ -n "$check" ] || continue
		[[ $declaration =~ \"name\":\"([^\"]+)\" ]] ||
			fail "PROFILE_ATTRIBUTES names no attribute: $check"
		attribute=${BASH_REMATCH[1]}
		if [[ $have == *"$check"* ]]; then
			continue
		fi
		names=$(kc get users/profile -r "$realm" --fields 'attributes(name)' --format csv --noquotes) ||
			fail "cannot read the user profile of realm $realm: $(why)"
		at=-1 i=0
		IFS=, read -ra listed <<<"$names"
		for name in "${listed[@]}"; do
			[ "$name" != "$attribute" ] || at=$i
			i=$((i + 1))
		done
		if [ "$at" -lt 0 ]; then
			kc update users/profile -r "$realm" -s "attributes+=$declaration" ||
				fail "cannot declare the user attribute $attribute: $(why)"
			declared+=("$attribute")
			echo "realm-config: declared the user attribute $attribute"
		else
			[[ $check =~ $check_form ]] ||
				fail "PROFILE_ATTRIBUTES: the check of $attribute is not of the form the Job reads: $check"
			validations=${BASH_REMATCH[1]} permissions=${BASH_REMATCH[2]} multivalued=${BASH_REMATCH[3]}
			kc update users/profile -r "$realm" -s "attributes[$at].validations=$validations" \
				-s "attributes[$at].permissions=$permissions" -s "attributes[$at].multivalued=$multivalued" \
				-d "attributes[$at].required" ||
				fail "cannot set the user attribute $attribute: $(why)"
			redeclared+=("$attribute")
			echo "realm-config: set the user attribute $attribute as declared"
		fi
	done <<<"$PROFILE_ATTRIBUTES"
	[ ${#declared[@]} -eq 0 ] || profile="declared the user attributes ${declared[*]}"
	[ ${#redeclared[@]} -eq 0 ] || profile+="${profile:+; }set the user attributes ${redeclared[*]} as declared"
fi

# Then the mappers, on each client whose tokens chino-api takes: the clients
# people watch through, the portal's and the CLI's. A client the realm lacks
# was made above, mappers and all, or is not the import's. A mapper that has
# to be made anew takes the audience off its client first (keep_mapper's
# guard); the audience step below gives it back.
rights=() unrighted="" guard=""
if [[ ${AUDIENCE_MAPPER_JSON:-} =~ \"name\":\"([^\"]+)\" ]]; then
	guard=${BASH_REMATCH[1]}
fi
while IFS='|' read -r clients config mapper; do
	[ -n "$mapper" ] || continue
	[[ $mapper =~ \"claim\.name\":\"([^\"]+)\" ]] ||
		fail "TOKEN_MAPPERS: a mapper names no claim: $clients"
	claim=${BASH_REMATCH[1]}
	keep_mapper "$mapper" "$config" "$clients" "puts the claim $claim into its access tokens" TOKEN_MAPPERS "$guard"
	[ ${#mapped[@]} -eq 0 ] || rights+=("$claim for ${mapped[*]}")
	for client in ${unmapped[@]+"${unmapped[@]}"}; do
		case " $unrighted " in
		*" $client "*) ;;
		*) unrighted+="${unrighted:+ }$client" ;;
		esac
	done
done <<<"${TOKEN_MAPPERS:-}"

# Then the audience that makes those clients' tokens ones chino-api takes —
# after the rights, never before them: chino-api limits a person by the claims
# alone, and a token it takes without them would limit nobody. A run that
# failed above has stopped before it gave a client the audience; a client that
# lost it while a mapper was made anew gets it back here.
audience="" audienced=() unaudienced=()
if [ -n "${AUDIENCE_MAPPER_JSON:-}" ]; then
	[[ " ${AUDIENCE_MAPPER_CONFIG:-} " =~ \ included\.custom\.audience=([^ ]+)\  ]] ||
		fail "AUDIENCE_MAPPER_CONFIG names no audience"
	audience=${BASH_REMATCH[1]}
	keep_mapper "$AUDIENCE_MAPPER_JSON" "${AUDIENCE_MAPPER_CONFIG:-}" "${AUDIENCE_CLIENTS:-}" \
		"makes its access tokens for the audience $audience" AUDIENCE_MAPPER_JSON
	audienced=(${mapped[@]+"${mapped[@]}"}) unaudienced=(${unmapped[@]+"${unmapped[@]}"})
fi

# A person here may have no email and a child no last name: the realm does
# not stop them at sign-in to ask for either.
verify=""
have=$(kc get authentication/required-actions/VERIFY_PROFILE -r "$realm" --fields enabled --format csv --noquotes) ||
	fail "cannot read the required action VERIFY_PROFILE of realm $realm: $(why)"
if [ "$have" = true ]; then
	kc update authentication/required-actions/VERIFY_PROFILE -r "$realm" -s enabled=false ||
		fail "cannot turn off the required action VERIFY_PROFILE: $(why)"
	verify="sign-in no longer asks to complete a profile (VERIFY_PROFILE off)"
	echo "realm-config: $verify"
fi

# A realm without a password policy gets the platform's.
policy=""
if [ -n "${PASSWORD_POLICY:-}" ]; then
	have=$(kc get "realms/$realm" --fields passwordPolicy --format csv --noquotes) ||
		fail "cannot read realm $realm: $(why)"
	if [ -z "$have" ]; then
		kc update "realms/$realm" -s "passwordPolicy=$PASSWORD_POLICY" ||
			fail "cannot set the password policy of realm $realm: $(why)"
		policy="the password policy is $PASSWORD_POLICY"
		echo "realm-config: $policy"
	fi
fi

# The realm's mail settings: the platform's mail server, or none. kcadm
# answers each setting on a line of its own, "name" : "value" — asked for
# smtpServer(*): asked for smtpServer alone, it answers the map without one.
# The password reaches Keycloak as a JSON body on stdin, written by shell
# builtins, and is never printed. Each write is kcadm's merge, so every other
# setting of the realm keeps its value; the mail settings are replaced whole:
# what the realm holds of them and the write does not name is deleted (-d).
mail=""
have=$(kc get "realms/$realm" --fields 'smtpServer(*)') ||
	fail "cannot read the mail settings of realm $realm: $(why)"
have_settings=$(grep -c '"[^"]*" *: *"' <<<"$have" || true)
if [ -z "${MAIL_HOST:-}" ]; then
	if [ "$have_settings" -gt 0 ]; then
		kc update "realms/$realm" -s 'smtpServer={}' ||
			fail "cannot clear the mail settings of realm $realm: $(why)"
		mail="the realm sends no mail now"
		echo "realm-config: $mail"
	fi
elif [ -n "${MAIL_USERNAME:-}" ] && [ -z "${MAIL_SECRET:-}" ]; then
	mail="the realm's mail settings stay as they were until spec.mail names a Secret for the password of $MAIL_USERNAME"
	echo "realm-config: $mail"
elif [ -n "${MAIL_SECRET:-}" ] && [ -z "${MAIL_PASSWORD+set}" ]; then
	mail="the realm's mail settings stay as they were until Secret $MAIL_SECRET holds the password"
	echo "realm-config: $mail"
else
	ssl=false starttls=false auth=false secret=false
	case ${MAIL_ENCRYPTION:-starttls} in
	starttls) starttls=true ;;
	tls) ssl=true ;;
	none) ;;
	*) fail "mail.encryption is ${MAIL_ENCRYPTION}: use starttls, tls or none" ;;
	esac
	[ -z "${MAIL_USERNAME:-}" ] || auth=true
	settings=(host "$MAIL_HOST" port "${MAIL_PORT:-}" from "${MAIL_FROM:-}" fromDisplayName "${MAIL_FROM_NAME:-}"
		ssl "$ssl" starttls "$starttls" auth "$auth")
	if $auth; then
		settings+=(user "$MAIL_USERNAME")
		[ -z "${MAIL_SECRET:-}" ] || secret=true
	fi
	body="" in_step=true
	for ((i = 0; i < ${#settings[@]}; i += 2)); do
		body+="${body:+,}$(js "${settings[i]}"):$(js "${settings[i + 1]}")"
		grep -qF "$(js "${settings[i]}") : $(js "${settings[i + 1]}")" <<<"$have" || in_step=false
	done
	# The user's password is one more setting Keycloak shows.
	want_settings=$((${#settings[@]} / 2))
	if $secret; then
		want_settings=$((want_settings + 1))
		body+=",\"password\":$(js "${MAIL_PASSWORD:-}")"
	fi
	[ "$have_settings" -eq "$want_settings" ] || in_step=false
	# What the realm holds of the mail settings and these do not name goes.
	drop=()
	for name in $(sed -n 's/^ *"\([A-Za-z0-9_]*\)" *: *".*/\1/p' <<<"$have"); do
		keep=false
		for ((i = 0; i < ${#settings[@]}; i += 2)); do
			if [ "$name" = "${settings[i]}" ]; then keep=true; fi
		done
		if [ "$name" = password ] && $secret; then keep=true; fi
		$keep || drop+=(-d "smtpServer.$name")
	done
	if ! $in_step || $secret; then
		printf '{"smtpServer":{%s}}' "$body" | kc update "realms/$realm" -f - -m ${drop[@]+"${drop[@]}"} ||
			fail "cannot set the mail settings of realm $realm: $(why)"
	fi
	body=""
	mail="the realm sends mail through $MAIL_HOST:${MAIL_PORT:-}"
	if ! $in_step; then
		mail+=" now"
		echo "realm-config: $mail"
	fi
fi

# The realm's password reset follows its mail settings as they are now,
# written, cleared or left waiting for their Secret above: on while they name
# a server, off while they name none. kcadm prints a server as
# "host" : "smtp.example.org" — asked for smtpServer(*), as above. The reset
# mail's words are the email theme's, which a realm without one gets first.
# Each is written as kcadm's merge (-s), as the mail settings are, so every
# other setting of the realm keeps the value it had. On a realm whose client
# session timeouts and organizationsEnabled are not written yet, the merge
# writes them at their defaults, which changes no value.
theme="" reset=""
have=$(kc get "realms/$realm" --fields 'smtpServer(*),resetPasswordAllowed,emailTheme') ||
	fail "cannot read realm $realm: $(why)"
if [ -n "${EMAIL_THEME:-}" ] && ! grep -q '"emailTheme" *: *"[^"]' <<<"$have"; then
	kc update "realms/$realm" -s "emailTheme=$EMAIL_THEME" ||
		fail "cannot set the email theme of realm $realm: $(why)"
	theme="the realm's email theme is $EMAIL_THEME now"
	echo "realm-config: $theme"
fi
reset_want=false reset_have=false
grep -q '"host" *: *"[^"]' <<<"$have" && reset_want=true
grep -q '"resetPasswordAllowed" *: *true' <<<"$have" && reset_have=true
if [ "$reset_have" != "$reset_want" ]; then
	kc update "realms/$realm" -s "resetPasswordAllowed=$reset_want" ||
		fail "cannot switch the password reset of realm $realm: $(why)"
	if $reset_want; then
		reset="the sign-in page offers a password reset now"
	else
		reset="the sign-in page offers no password reset now: the realm sends no mail"
	fi
	echo "realm-config: $reset"
fi

demo=""
placeholder='${DEMO_USER_PASSWORD}'
demo_id=$(kc get users -r "$realm" -q username=demo -q exact=true --fields id --format csv --noquotes) ||
	fail "cannot look up the demo user in realm $realm: $(why)"
if [ -n "$demo_id" ] && KC_CLI_PASSWORD=$placeholder "$kcadm" config credentials --server "$KC_SERVER" --realm "$realm" \
	--user demo --client admin-cli --config "$tmp/probe.config" >/dev/null 2>&1; then
	if [ -n "${DEMO_USER_PASSWORD:-}" ] && [ "$DEMO_USER_PASSWORD" != "$placeholder" ]; then
		printf '{"type":"password","temporary":false,"value":%s}' "$(js "$DEMO_USER_PASSWORD")" |
			kc update "users/$demo_id/reset-password" -r "$realm" -f - -n ||
			fail "cannot set the password of the demo user: $(why)"
		demo="the demo user no longer signs in with the placeholder password: it has the one in Secret zaentrum-demo-user"
	else
		kc update "users/$demo_id" -r "$realm" -s enabled=false ||
			fail "cannot disable the demo user: $(why)"
		demo="the demo user signed in with the placeholder password and no Secret zaentrum-demo-user gives it another: disabled"
	fi
	echo "realm-config: $demo"
fi

console=""
if [ -n "${MASTER_FRONTEND_URL+set}" ]; then
	have=$(kc get realms/master --fields 'attributes(frontendUrl)' --format csv --noquotes) ||
		fail "cannot read the master realm: $(why)"
	where="the admin console signs in on the public host"
	[ -z "$MASTER_FRONTEND_URL" ] || where="the admin console signs in at $MASTER_FRONTEND_URL only"
	if [ "$have" != "$MASTER_FRONTEND_URL" ]; then
		kc update realms/master -s "attributes.frontendUrl=$MASTER_FRONTEND_URL" ||
			fail "cannot set where the admin console signs in: $(why)"
		echo "realm-config: master realm frontend URL [${have}] -> [${MASTER_FRONTEND_URL}]"
		console="now $where"
	else
		console=$where
	fi
fi

summary=""
[ ${#made[@]} -eq 0 ] || summary+="made ${made[*]}"
[ ${#set_clients[@]} -eq 0 ] || summary+="${summary:+; }set the redirects of ${set_clients[*]}"
[ ${#set_flows[@]} -eq 0 ] || summary+="${summary:+; }set the sign-in flows of ${set_flows[*]}"
[ ${#same[@]} -eq 0 ] || summary+="${summary:+; }already so: ${same[*]}"
[ ${#missing[@]} -eq 0 ] || summary+="${summary:+; }not in realm $realm: ${missing[*]}"
if [ ${#people[@]} -gt 0 ]; then
	list=$(printf '%s, ' "${people[@]}")
	summary+="${summary:+; }${PEOPLE_CLIENT}: ${list%, }"
fi
[ -z "$people_secret" ] || summary+="${summary:+; }$people_secret"
[ -z "$profile" ] || summary+="${summary:+; }$profile"
for right in ${rights[@]+"${rights[@]}"}; do
	summary+="${summary:+; }mapped the claim $right"
done
[ -z "$unrighted" ] || summary+="${summary:+; }no client to map the claims for: $unrighted"
[ ${#audienced[@]} -eq 0 ] || summary+="${summary:+; }mapped the audience $audience for ${audienced[*]}"
[ ${#unaudienced[@]} -eq 0 ] || summary+="${summary:+; }no client to map the audience $audience for: ${unaudienced[*]}"
[ -z "$verify" ] || summary+="${summary:+; }$verify"
[ -z "$policy" ] || summary+="${summary:+; }$policy"
[ -z "$mail" ] || summary+="${summary:+; }$mail"
[ -z "$theme" ] || summary+="${summary:+; }$theme"
[ -z "$reset" ] || summary+="${summary:+; }$reset"
[ -z "$demo" ] || summary+="${summary:+; }$demo"
[ -z "$console" ] || summary+="${summary:+; }$console"
[ -z "$recovered" ] || summary+="${summary:+; }$recovered"
echo "realm-config: $summary"
printf '%s' "$summary" >"$termlog" 2>/dev/null || true

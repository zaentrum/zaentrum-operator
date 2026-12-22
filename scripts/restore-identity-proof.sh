#!/bin/bash
# The proof ADR-0020 asks for before R.C13 is built: two installs of the bundled
# identity provider with different Secrets, the database of the first restored
# into the second, and the provider's own recovery run against it while the
# provider is stopped. Containers with names of its own, removed at the end;
# every account and password is made up here.
#
# Usage: scripts/restore-identity-proof.sh   (Docker, helm, yq)
set -uo pipefail
cd "$(dirname "$0")/.."

run=rc13-$$
image=$(yq -r .keycloak.image operator/platform/chart/values.yaml)
pg=postgres:16-alpine
work=$(mktemp -d)
chmod 755 "$work"
failed=0
kcadm=/opt/keycloak/bin/kcadm.sh

cleanup() {
	docker ps -aq --filter "name=$run-" | xargs -r docker rm -f >/dev/null
	docker network rm "$run" >/dev/null
	rm -rf "$work"
}
trap cleanup EXIT

say() { printf '\n== %s (%ss)\n' "$*" "$SECONDS"; }
expect() { # <what> <wanted exit: 0 or not0> <command…>
	local what=$1 want=$2 got=0
	shift 2
	"$@" >"$work/out" 2>&1 || got=$?
	if { [ "$want" = 0 ] && [ "$got" = 0 ]; } || { [ "$want" != 0 ] && [ "$got" != 0 ]; }; then
		echo "ok: $what"
	else
		echo "NOT OK: $what (exit $got)"
		tail -n 5 "$work/out"
		failed=1
	fi
}

helm template z operator/platform/chart -s templates/keycloak-realm.yaml |
	yq -r '.data["zaentrum-realm.json"]' >"$work/zaentrum-realm.json"
chmod 644 "$work/zaentrum-realm.json"
docker network create "$run" >/dev/null

# keycloak <a|b> <admin password> <manager secret> <first admin password> <demo password>
keycloak() {
	docker run -d --name "$run-kc-$1" --network "$run" --user 65532:0 \
		-v "$work/zaentrum-realm.json:/opt/keycloak/data/import/zaentrum-realm.json:ro" \
		-e KC_DB=postgres -e KC_DB_URL_HOST="$run-pg-$1" -e KC_DB_URL_DATABASE=keycloak \
		-e KC_DB_USERNAME=zaentrum -e KC_DB_PASSWORD="db-$1" \
		-e KC_HTTP_ENABLED=true -e KC_HTTP_RELATIVE_PATH=/auth -e KC_HOSTNAME=http://media.example.org -e KC_HOSTNAME_STRICT=false \
		-e KC_HEALTH_ENABLED=true -e KEYCLOAK_ADMIN=admin -e KEYCLOAK_ADMIN_PASSWORD="$2" \
		-e ZAENTRUM_MANAGER_SECRET="$3" -e ZAENTRUM_ADMIN_PASSWORD="$4" -e DEMO_USER_PASSWORD="$5" \
		"$image" start --import-realm >/dev/null
}
ready() { # <container>
	local i
	for ((i = 0; i < 90; i++)); do
		if docker logs "$1" 2>&1 | grep -q 'Listening on'; then return 0; fi
		sleep 2
	done
	docker logs "$1" 2>&1 | tail -n 40
	return 1
}
kc() { docker exec -e HOME=/tmp "$c" "$kcadm" "$@" --config /tmp/k.config; }
signin() { # <container> <realm> <user> <password>
	docker exec -e HOME=/tmp -e KC_CLI_PASSWORD="$4" "$1" "$kcadm" config credentials --server http://127.0.0.1:8080/auth \
		--realm "$2" --user "$3" --client admin-cli --config "/tmp/${5:-probe}.config"
}
client() { # <container> <secret>
	docker run --rm --network "$run" curlimages/curl:8.10.1 -sf -o /dev/null -d grant_type=client_credentials \
		-d client_id=zaentrum-manager -d "client_secret=$2" "http://$1:8080/auth/realms/zaentrum/protocol/openid-connect/token"
}

for i in a b; do
	docker run -d --name "$run-pg-$i" --network "$run" -e POSTGRES_USER=zaentrum -e POSTGRES_PASSWORD="db-$i" -e POSTGRES_DB=zaentrum "$pg" >/dev/null
done
for i in a b; do
	until docker exec "$run-pg-$i" psql -h 127.0.0.1 -U zaentrum -c 'SELECT 1' >/dev/null 2>&1; do sleep 1; done
	docker exec "$run-pg-$i" psql -q -U zaentrum -c 'CREATE DATABASE keycloak'
done

say "the first install: $image"
keycloak a Admin-of-A-1 manager-of-a First-of-A-1 Demo-of-A-1
c=$run-kc-a
ready "$c" || exit 1
signin "$c" master admin Admin-of-A-1 k || exit 1
printf '{"username":"alice","enabled":true,"email":"alice@example.org","firstName":"Alice","lastName":"Example","requiredActions":[]}' |
	docker exec -i -e HOME=/tmp "$c" "$kcadm" create users -r zaentrum -f - --config /tmp/k.config
kc set-password -r zaentrum --username alice --new-password Alice-chose-1
say "FACTS: the admin of the realm master"
kc get users -r master -q username=admin
kc get-roles -r master --uusername admin --effective --fields name --format csv --noquotes
say "FACTS: the import's accounts, one made by hand, and their credentials"
for u in admin demo alice service-account-zaentrum-manager; do
	id=$(kc get users -r zaentrum -q "username=$u" -q exact=true --fields id --format csv --noquotes)
	echo "-- $u [$id]"
	[ -n "$id" ] || continue
	kc get "users/$id" -r zaentrum --fields 'username,createdTimestamp,requiredActions,attributes,email'
	kc get "users/$id/credentials" -r zaentrum | grep -v credentialData
	kc get "users/$id/credentials" -r zaentrum --fields type,createdDate,userLabel --format csv --noquotes
done
say "FACTS: a credential's label, and what a new password does to it"
id=$(kc get users -r zaentrum -q username=demo -q exact=true --fields id --format csv --noquotes)
cid=$(kc get "users/$id/credentials" -r zaentrum --fields id --format csv --noquotes)
printf 'zaentrum-demo-user' | docker exec -i -e HOME=/tmp "$c" "$kcadm" update "users/$id/credentials/$cid/userLabel" -r zaentrum -f - -n -h Content-Type=text/plain --config /tmp/k.config
echo "label write: exit $?"
kc get "users/$id/credentials" -r zaentrum --fields type,createdDate,userLabel --format csv --noquotes
kc set-password -r zaentrum --username alice --new-password Alice-chose-2
aid=$(kc get users -r zaentrum -q username=alice -q exact=true --fields id --format csv --noquotes)
acid=$(kc get "users/$aid/credentials" -r zaentrum --fields id --format csv --noquotes)
printf 'mark' | docker exec -i -e HOME=/tmp "$c" "$kcadm" update "users/$aid/credentials/$acid/userLabel" -r zaentrum -f - -n -h Content-Type=text/plain --config /tmp/k.config
kc get "users/$aid/credentials" -r zaentrum --fields type,createdDate,userLabel --format csv --noquotes
kc set-password -r zaentrum --username alice --new-password Alice-chose-1
kc get "users/$aid/credentials" -r zaentrum --fields type,createdDate,userLabel --format csv --noquotes
expect "alice signs in to the first install" 0 signin "$c" zaentrum alice Alice-chose-1

say "FACTS: the mark of the provider's own admin, on an account made by hand and over an edit"
printf '{"username":"ops","enabled":true,"attributes":{"is_temporary_admin":["true"]}}' |
	docker exec -i -e HOME=/tmp "$c" "$kcadm" create users -r master -f - -i --config /tmp/k.config
echo "made with the mark: exit $?"
kc get users -r master -q username=ops -q exact=true --fields 'username,attributes(*)'
kc add-roles -r master --uusername ops --rolename admin
echo "the role admin: exit $?"
kc get-roles -r master --uusername ops --fields name --format csv --noquotes
id=$(kc get users -r master -q username=admin -q exact=true --fields id --format csv --noquotes)
kc get "users/$id" -r master --fields 'attributes(is_temporary_admin)' --format csv --noquotes
kc get "users/$id" -r master --fields createdTimestamp --format csv --noquotes
kc update "users/$id" -r master -s enabled=true -s 'requiredActions=[]'
echo "the admin edited by a merge: exit $?"
kc get "users/$id" -r master --fields 'username,attributes(*)'
kc update "users/$id" -r master -b '{"username":"admin","enabled":true,"firstName":"Ada","lastName":"Example","email":"ada@example.org"}'
echo "the admin edited by a body without the mark: exit $?"
kc get "users/$id" -r master --fields 'username,email,attributes(*)'
kc get realms/none --fields realm
echo "a realm that is not there: exit $?"
id=$(kc get users -r zaentrum -q username=admin -q exact=true --fields id --format csv --noquotes)
kc get "users/$id" -r zaentrum --fields createdTimestamp --format csv --noquotes
echo "no creation time: exit $?"
kc get "users/$id" -r zaentrum --fields requiredActions --format csv --noquotes
signin "$c" zaentrum admin First-of-A-1
echo "a one-time password that is right: exit $?"
signin "$c" zaentrum admin Wrong-1
echo "a one-time password that is wrong: exit $?"

say "the second install, and the first one's database put into it"
keycloak b Admin-of-B-1 manager-of-b First-of-B-1 Demo-of-B-1
c=$run-kc-b
ready "$c" || exit 1
expect "the second install's admin signs in before" 0 signin "$c" master admin Admin-of-B-1
docker stop "$run-kc-a" "$run-kc-b" >/dev/null
docker rm "$run-kc-b" >/dev/null
docker exec "$run-pg-a" pg_dump -U zaentrum -Fc keycloak >"$work/keycloak.dump"
docker exec -i "$run-pg-b" pg_restore -U zaentrum --clean --if-exists --create --exit-on-error -d postgres <"$work/keycloak.dump"
echo "pg_restore: exit $?"

say "without the step: whose Secrets work"
keycloak b Admin-of-B-1 manager-of-b First-of-B-1 Demo-of-B-1
ready "$c" || exit 1
expect "the second install's admin password is refused" not0 signin "$c" master admin Admin-of-B-1
expect "the first install's admin password works" 0 signin "$c" master admin Admin-of-A-1
expect "the second install's client secret is refused" not0 client "$c" manager-of-b
expect "the first install's client secret works" 0 client "$c" manager-of-a
docker stop "$c" >/dev/null
docker rm "$c" >/dev/null

say "the recovery, with the provider stopped, in one container of the same image"
docker run -d --name "$run-rec" --network "$run" --user 65532:0 --cap-drop ALL --security-opt no-new-privileges --memory 1536m \
	-e KC_DB=postgres -e KC_DB_URL_HOST="$run-pg-b" -e KC_DB_URL_DATABASE=keycloak -e KC_DB_USERNAME=zaentrum -e KC_DB_PASSWORD=db-b \
	-e KC_CACHE=local -e KC_HTTP_ENABLED=true -e KC_HTTP_HOST=127.0.0.1 -e KC_HTTP_RELATIVE_PATH=/auth -e KC_HOSTNAME_STRICT=false \
	-e TMP_PASSWORD=Temporary-1 -e HOME=/tmp --entrypoint /bin/bash "$image" -c 'sleep 1800' >/dev/null
c=$run-rec
docker exec "$c" /opt/keycloak/bin/kc.sh bootstrap-admin user --help | head -n 40
t=$SECONDS
docker exec "$c" /opt/keycloak/bin/kc.sh bootstrap-admin user --username zaentrum-restore-1 --password:env=TMP_PASSWORD --no-prompt
echo "bootstrap-admin: exit $? in $((SECONDS - t))s"
t=$SECONDS
docker exec "$c" /opt/keycloak/bin/kc.sh bootstrap-admin user --username zaentrum-restore-1 --password:env=TMP_PASSWORD --no-prompt
echo "the same name again: exit $? in $((SECONDS - t))s"
docker exec -d "$c" /bin/bash -c '/opt/keycloak/bin/kc.sh start >/tmp/server.log 2>&1 & echo $! >/tmp/server.pid; wait'
t=$SECONDS
until signin "$c" master zaentrum-restore-1 Temporary-1 k >/dev/null 2>&1 || [ $((SECONDS - t)) -gt 180 ]; do sleep 2; done
echo "the server answers after $((SECONDS - t))s"
docker exec "$c" /bin/bash -c 'cat /tmp/server.log'
expect "the temporary admin signs in" 0 signin "$c" master zaentrum-restore-1 Temporary-1 k
say "FACTS: the temporary admin"
kc get users -r master -q username=zaentrum-restore-1
kc get users -r master -q username=zaentrum-restore- --fields id,username --format csv --noquotes
docker stats --no-stream "$c"

id=$(kc get users -r master -q username=admin -q exact=true --fields id --format csv --noquotes)
printf '{"type":"password","temporary":false,"value":"Admin-of-B-1"}' |
	docker exec -i -e HOME=/tmp "$c" "$kcadm" update "users/$id/reset-password" -r master -f - -n --config /tmp/k.config
echo "the admin's password: exit $?"
mid=$(kc get clients -r zaentrum -q clientId=zaentrum-manager --fields id --format csv --noquotes)
printf '{"secret":"manager-of-b"}' |
	docker exec -i -e HOME=/tmp "$c" "$kcadm" update "clients/$mid" -r zaentrum -f - -m --config /tmp/k.config
echo "the client's secret: exit $?"
expect "the admin signs in with the second install's password" 0 signin "$c" master admin Admin-of-B-1 k
tid=$(kc get users -r master -q username=zaentrum-restore-1 -q exact=true --fields id --format csv --noquotes)
kc delete "users/$tid" -r master
echo "the temporary admin removed: exit $?"
kc get users -r master --fields username --format csv --noquotes
docker exec "$c" /bin/bash -c 'kill "$(cat /tmp/server.pid)"; sleep 8; tail -n 3 /tmp/server.log'
docker rm -f "$c" >/dev/null

say "after the step: whose Secrets work"
keycloak b Admin-of-B-1 manager-of-b First-of-B-1 Demo-of-B-1
c=$run-kc-b
ready "$c" || exit 1
expect "the second install's admin password works" 0 signin "$c" master admin Admin-of-B-1
expect "the first install's admin password is refused" not0 signin "$c" master admin Admin-of-A-1
expect "the second install's client secret works" 0 client "$c" manager-of-b
expect "the first install's client secret is refused" not0 client "$c" manager-of-a
expect "the temporary admin is gone" not0 signin "$c" master zaentrum-restore-1 Temporary-1
expect "alice signs in with the password they had" 0 signin "$c" zaentrum alice Alice-chose-1
say "end: failed=$failed"
exit "$failed"

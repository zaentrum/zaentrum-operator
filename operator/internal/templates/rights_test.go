package templates

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// P.C1: a person's rights are values on the account and claims in the token
// (spec/portal/people.md, On the account and in the token). The realm's user
// profile declares each right's user attribute for admins alone, every client
// whose tokens chino-api takes maps each into the access token as a claim of
// the same name, and the time of the sign-in, auth_time, besides; a new realm
// gets them from the import, and one that exists from the realm Job, before
// the audience, without losing what an admin set.

// pc1Rights are the rights as the spec's table has them: the user attribute,
// how the realm's user profile declares it, the mapper on each client whose
// tokens chino-api takes, and the claim's type as Keycloak names it — a list
// of strings for the libraries, being several values of String.
var pc1Rights = []struct {
	attribute   string
	multivalued bool
	validations map[string]any
	mapper      string
	jsonType    string
}{
	{"max_rating", false, map[string]any{"integer": map[string]any{"min": float64(0), "max": float64(21)}}, "max-rating", "int"},
	{"libraries", true, map[string]any{"pattern": map[string]any{"pattern": "^[a-z][a-z0-9-]{0,31}$"}}, "libraries", "String"},
	{"downloads", false, map[string]any{"options": map[string]any{"options": []any{"false"}}}, "downloads", "boolean"},
	{"max_height", false, map[string]any{"options": map[string]any{"options": []any{"480", "720", "1080", "2160"}}}, "max-height", "int"},
	{"max_streams", false, map[string]any{"integer": map[string]any{"min": float64(1), "max": float64(10)}}, "max-streams", "int"},
}

// jobAttribute is one line of the realm Job's PROFILE_ATTRIBUTES.
type jobAttribute struct {
	Check     string
	Attribute map[string]any
}

func jobAttributes(t *testing.T, env map[string]corev1.EnvVar) []jobAttribute {
	t.Helper()
	var out []jobAttribute
	for _, line := range strings.Split(strings.TrimSpace(env["PROFILE_ATTRIBUTES"].Value), "\n") {
		if line == "" {
			continue
		}
		check, rep, ok := strings.Cut(line, "|")
		require.True(t, ok, "a PROFILE_ATTRIBUTES line is <check>|<attribute>: %q", line)
		var a map[string]any
		require.NoError(t, json.Unmarshal([]byte(rep), &a), line)
		out = append(out, jobAttribute{check, a})
	}
	return out
}

// jobMapper is one line of the realm Job's TOKEN_MAPPERS.
type jobMapper struct {
	Clients []string
	Config  map[string]string
	Mapper  map[string]any
}

func jobMappers(t *testing.T, env map[string]corev1.EnvVar) []jobMapper {
	t.Helper()
	var out []jobMapper
	for _, line := range strings.Split(strings.TrimSpace(env["TOKEN_MAPPERS"].Value), "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "|", 3)
		require.Len(t, f, 3, "a TOKEN_MAPPERS line is <clients>|<config>|<mapper>: %q", line)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(f[2]), &m), line)
		out = append(out, jobMapper{strings.Fields(f[0]), settingsOf(t, f[1]), m})
	}
	return out
}

// pc1Renders are the bundled realm as the operator renders it and as a plain
// Helm install does.
func pc1Renders(t *testing.T) map[string][]*unstructured.Unstructured {
	return map[string][]*unstructured.Unstructured{
		"operator":     renderCR(t, base("zaentrum")),
		"helm install": helmRender(t, nil),
	}
}

// P.C1: the realm's user profile declares max_rating as built and the four
// new attributes, each with its validation, seen and changed by an admin
// alone, none required; and the realm Job declares the same five.
func TestPC1TheUserProfileDeclaresEveryRight(t *testing.T) {
	for name, objs := range pc1Renders(t) {
		realm := realmImport(t, objs)
		for _, r := range pc1Rights {
			attr := profileAttribute(t, realm, r.attribute)
			assert.Equal(t, r.validations, attr["validations"], "%s: %s", name, r.attribute)
			assert.Equal(t, r.multivalued, attr["multivalued"], "%s: %s", name, r.attribute)
			perms := attr["permissions"].(map[string]any)
			assert.Equal(t, []string{"admin"}, strs(perms["view"]), "%s: %s: a person does not see it on the identity provider's page", name, r.attribute)
			assert.Equal(t, []string{"admin"}, strs(perms["edit"]), "%s: %s: nor change it", name, r.attribute)
			assert.NotContains(t, attr, "required", "%s: %s: without it there is no limit", name, r.attribute)
		}
		for _, own := range []string{"username", "email", "firstName", "lastName"} {
			profileAttribute(t, realm, own) // Keycloak's own, kept
		}

		// A library id, as the catalog gives one (spec/catalog/library.md): 1 to
		// 32 lowercase letters, digits and hyphens, starting with a letter.
		pattern := profileAttribute(t, realm, "libraries")["validations"].(map[string]any)["pattern"].(map[string]any)["pattern"].(string)
		id := regexp.MustCompile(pattern)
		for _, ok := range []string{"kids-movies", "movies", "shows-2", "a", "a-", strings.Repeat("a", 32), "k" + strings.Repeat("9", 31)} {
			assert.True(t, id.MatchString(ok), "%s: %q is a library id", name, ok)
		}
		for _, bad := range []string{"", strings.Repeat("a", 33), "Kids", "kids_movies", "kids movies", "kids,shows", "kïds",
			"2kids", "-kids", "9", "-"} {
			assert.False(t, id.MatchString(bad), "%s: %q is no library id", name, bad)
		}
	}

	env := envByName(realmJob(t, base("zaentrum")).Spec.Template.Spec.Containers[0])
	var declared []string
	for _, a := range jobAttributes(t, env) {
		declared = append(declared, a.Attribute["name"].(string))
	}
	var want []string
	for _, r := range pc1Rights {
		want = append(want, r.attribute)
	}
	assert.Equal(t, want, declared, "the realm Job declares every right in a realm that exists")
}

// P.C1: each of the five clients whose tokens chino-api takes, and no other,
// puts every right into the access token as a claim of the attribute's name
// and the Target's type, and the time of the sign-in as auth_time: a number
// of seconds, the sign-in session's own (the note AUTH_TIME Keycloak sets
// when the person signs in), so that a renewed token carries the time of the
// sign-in it goes back to — in the access token alone, never in the ID token.
// The realm Job keeps the same mappers on the same clients.
func TestPC1TheTokensChinoAPITakesCarryEveryRightAndTheSignIn(t *testing.T) {
	for name, objs := range pc1Renders(t) {
		realm := realmImport(t, objs)
		seen := map[string]map[string]any{}
		var withRights []string
		for _, c := range realm["clients"].([]any) {
			cm := c.(map[string]any)
			id := cm["clientId"].(string)
			if !contains(chinoClients, id) {
				for _, r := range pc1Rights {
					assert.Empty(t, mappersNamed(cm, r.mapper), "%s: %s: no token chino-api takes", name, id)
				}
				assert.Empty(t, mappersNamed(cm, "auth-time"), "%s: %s", name, id)
				continue
			}
			withRights = append(withRights, id)
			for _, r := range pc1Rights {
				found := mappersNamed(cm, r.mapper)
				require.Len(t, found, 1, "%s: %s: %s", name, id, r.mapper)
				m := found[0]
				assert.Equal(t, "oidc-usermodel-attribute-mapper", m["protocolMapper"], "%s: %s: %s", name, id, r.mapper)
				config := m["config"].(map[string]any)
				assert.Equal(t, r.attribute, config["user.attribute"], "%s: %s: %s", name, id, r.mapper)
				assert.Equal(t, r.attribute, config["claim.name"], "%s: %s: %s: the claim chino-api reads", name, id, r.mapper)
				assert.Equal(t, r.jsonType, config["jsonType.label"], "%s: %s: %s", name, id, r.mapper)
				assert.Equal(t, map[bool]string{true: "true", false: "false"}[r.multivalued], config["multivalued"],
					"%s: %s: %s: a list only for the libraries", name, id, r.mapper)
				assert.Equal(t, "false", config["aggregate.attrs"], "%s: %s: %s", name, id, r.mapper)
				assert.Equal(t, "true", config["access.token.claim"], "%s: %s: %s: chino-api reads the access token", name, id, r.mapper)
				if seen[r.mapper] != nil {
					assert.Equal(t, seen[r.mapper], m, "%s: %s: %s is everyone's", name, id, r.mapper)
				}
				seen[r.mapper] = m
			}

			found := mappersNamed(cm, "auth-time")
			require.Len(t, found, 1, "%s: %s: auth-time", name, id)
			m := found[0]
			assert.Equal(t, "oidc-usersessionmodel-note-mapper", m["protocolMapper"], "%s: %s: from the sign-in's session", name, id)
			assert.Equal(t, map[string]any{
				"user.session.note": "AUTH_TIME", "claim.name": "auth_time", "jsonType.label": "long",
				"access.token.claim": "true", "id.token.claim": "false", "introspection.token.claim": "true",
				"userinfo.token.claim": "false",
			}, m["config"], "%s: %s: seconds since 1970, in the access token chino-api reads", name, id)
			// Never in the ID token: the web apps' OIDC library compares a renewed
			// ID token's auth_time with the one it stored, and throws where they
			// differ — every open session at the upgrade, and the other apps of a
			// browser after a fresh sign-in in one of them.
			config := m["config"].(map[string]any)
			assert.Equal(t, "false", config["id.token.claim"], "%s: %s: auth_time stays out of the ID token", name, id)
			assert.Equal(t, "false", config["userinfo.token.claim"], "%s: %s: and out of the userinfo answer", name, id)
			if seen["auth-time"] != nil {
				assert.Equal(t, seen["auth-time"], m, "%s: %s: auth-time is everyone's", name, id)
			}
			seen["auth-time"] = m
		}
		sort.Strings(withRights)
		assert.Equal(t, chinoClients, withRights, name)
	}

	env := envByName(realmJob(t, base("zaentrum")).Spec.Template.Spec.Containers[0])
	var kept []string
	for _, m := range jobMappers(t, env) {
		kept = append(kept, m.Mapper["name"].(string))
		assert.Equal(t, chinoClients, m.Clients, "%s on the five clients", m.Mapper["name"])
	}
	assert.Equal(t, []string{"max-rating", "libraries", "downloads", "max-height", "max-streams", "auth-time"}, kept,
		"the realm Job keeps every right's mapper, and the sign-in's")
}

// pc1Job is what the realm Job's rights and audience steps are given.
func pc1Job(t *testing.T) map[string]string {
	t.Helper()
	env := envByName(realmJob(t, base("zaentrum")).Spec.Template.Spec.Containers[0])
	out := map[string]string{}
	for _, k := range []string{"PROFILE_ATTRIBUTES", "TOKEN_MAPPERS", "AUDIENCE_CLIENTS", "AUDIENCE_MAPPER_JSON", "AUDIENCE_MAPPER_CONFIG"} {
		require.NotEmpty(t, env[k].Value, k)
		out[k] = env[k].Value
	}
	return out
}

// pc1Realm is the realm as Keycloak keeps it: its clients, each mapper with an
// id, and its user profile — as the import of today makes it, with the
// mappers and attributes keep names, or, with keep nil, the import's whole.
func pc1Realm(t *testing.T, keep []string) ([]*fakeClient, map[string]any) {
	t.Helper()
	realm := realmImport(t, renderCR(t, base("zaentrum")))
	var clients []*fakeClient
	for _, c := range realm["clients"].([]any) {
		cm := c.(map[string]any)
		fc := &fakeClient{ID: "id-" + cm["clientId"].(string), ClientID: cm["clientId"].(string), ProtocolMappers: []map[string]any{}}
		mappers, _ := cm["protocolMappers"].([]any)
		for _, m := range mappers {
			mm := deepCopy(m).(map[string]any)
			if keep != nil && !contains(keep, mm["name"].(string)) {
				continue
			}
			mm["id"] = fc.ClientID + "-" + mm["name"].(string)
			fc.ProtocolMappers = append(fc.ProtocolMappers, mm)
		}
		clients = append(clients, fc)
	}
	var profile map[string]any
	require.NoError(t, json.Unmarshal([]byte(userProfile(t, realm)), &profile))
	if keep != nil {
		var attrs []any
		for _, a := range profile["attributes"].([]any) {
			if n := a.(map[string]any)["name"].(string); contains(keep, n) {
				attrs = append(attrs, a)
			}
		}
		profile["attributes"] = attrs
	}
	return clients, profile
}

// today is what a realm made before P.C1 holds: Keycloak's own attributes and
// the rating cap, the audience and the cap's mapper.
var today = []string{"username", "email", "firstName", "lastName", "max_rating", "audience-chino", "max-rating"}

// attributeNames are the names of a profile's attributes, in its order.
func attributeNames(profile map[string]any) []string {
	var out []string
	for _, a := range profile["attributes"].([]any) {
		out = append(out, a.(map[string]any)["name"].(string))
	}
	return out
}

// withoutID is a mapper as the import has it: without the id Keycloak gave it.
func withoutID(m map[string]any) map[string]any {
	out := deepCopy(m).(map[string]any)
	delete(out, "id")
	return out
}

func mapperOf(c *fakeClient, name string) map[string]any {
	for _, m := range c.ProtocolMappers {
		if m["name"] == name {
			return m
		}
	}
	return nil
}

func rightsRun(r *realmRun, env map[string]string) stepRun {
	r.t.Helper()
	return r.run([]string{"rights", "audience"}, []string{"profile", "unrighted"}, env)
}

// P.C1: the realm Job's rights step, and the audience's after it, run with
// bash against the stand-in kcadm: a realm made before P.C1 gets the four
// attributes and the five mappers at its next upgrade, and keeps what an
// admin set; a run over a realm at the target writes nothing; what is
// declared or mapped otherwise is set so in its place; and a run that stops
// on a right has given no client the audience.
func TestPC1TheRightsStepRuns(t *testing.T) {
	job := pc1Job(t)
	wantClients, want := pc1Realm(t, nil)
	wantMappers := map[string]map[string]any{}
	for _, c := range wantClients {
		if c.ClientID == "zae" {
			for _, m := range c.ProtocolMappers {
				wantMappers[m["name"].(string)] = withoutID(m)
			}
		}
	}
	declaration := func(name string) map[string]any {
		for _, a := range want["attributes"].([]any) {
			if a.(map[string]any)["name"] == name {
				return a.(map[string]any)
			}
		}
		t.Fatalf("the import declares no %s", name)
		return nil
	}
	newMappers := []string{"libraries", "downloads", "max-height", "max-streams", "auth-time"}

	t.Run("P.C1 a realm of today is brought to the target, and keeps what an admin set", func(t *testing.T) {
		clients, profile := pc1Realm(t, today)
		// What an admin set: an attribute of their own, a name of their own for
		// the cap, a mapper of their own.
		attrs := profile["attributes"].([]any)
		attrs[4].(map[string]any)["displayName"] = "Age limit"
		phone := map[string]any{"name": "phone", "displayName": "Phone", "multivalued": false,
			"permissions": map[string]any{"view": []any{"admin", "user"}, "edit": []any{"admin", "user"}},
			"validations": map[string]any{"length": map[string]any{"max": float64(32)}}}
		profile["attributes"] = append(attrs, phone)
		groups := map[string]any{"id": "chino-web-groups", "name": "groups", "protocol": "openid-connect",
			"protocolMapper": "oidc-group-membership-mapper", "consentRequired": false,
			"config": map[string]any{"claim.name": "groups", "full.path": "false", "access.token.claim": "true"}}
		for _, c := range clients {
			if c.ClientID == "chino-web" {
				c.ProtocolMappers = append(c.ProtocolMappers, groups)
			}
		}
		before := deepCopy(profile).(map[string]any)
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)

		out := rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Equal(t, "declared the user attributes libraries downloads max_height max_streams", out.said["profile"])
		assert.Empty(t, out.said["unrighted"])

		got := r.profile()
		assert.Equal(t, []string{"username", "email", "firstName", "lastName", "max_rating", "phone",
			"libraries", "downloads", "max_height", "max_streams"}, attributeNames(got), "the new ones at the end, every other in its place")
		for i, a := range before["attributes"].([]any) {
			assert.Equal(t, a, got["attributes"].([]any)[i], "%s stays as it was", a.(map[string]any)["name"])
		}
		for i, name := range []string{"libraries", "downloads", "max_height", "max_streams"} {
			assert.Equal(t, declaration(name), got["attributes"].([]any)[6+i], name)
		}
		assert.Equal(t, before["groups"], got["groups"])

		after := r.clients()
		for _, c := range clients {
			now := after[c.ClientID]
			if !contains(chinoClients, c.ClientID) {
				assert.Equal(t, c, now, "%s: not a client of chino-api's tokens", c.ClientID)
				continue
			}
			for _, m := range c.ProtocolMappers {
				assert.Equal(t, m, mapperOf(now, m["name"].(string)), "%s: %s stays, with its id", c.ClientID, m["name"])
			}
			for _, name := range newMappers {
				m := mapperOf(now, name)
				require.NotNil(t, m, "%s: %s", c.ClientID, name)
				assert.Equal(t, wantMappers[name], withoutID(m), "%s: %s, as the import makes it", c.ClientID, name)
			}
			assert.Len(t, now.ProtocolMappers, len(c.ProtocolMappers)+len(newMappers), c.ClientID)
		}
		assert.Contains(t, out.stdout, "realm-config: zae: the mapper auth-time puts the claim auth_time into its access tokens")

		var wantWrites []string
		for _, name := range []string{"libraries", "downloads", "max_height", "max_streams"} {
			wantWrites = append(wantWrites, "profile + "+name)
		}
		for _, name := range newMappers {
			for _, c := range chinoClients {
				wantWrites = append(wantWrites, "mapper create "+c+" "+name)
			}
		}
		assert.Equal(t, wantWrites, r.writes(), "it declares and maps what is missing, and deletes nothing")
		for _, call := range r.lines("calls.log") {
			if strings.Contains(call, "users") {
				assert.Contains(t, call, "users/profile", "no account is read or changed: what an admin set on one stays")
			}
		}

		// And the next run, of the same Job, finds it so.
		r.set(r.realm())
		again := rightsRun(r, job)
		require.Zero(t, again.exit, again.stderr)
		assert.Empty(t, r.writes(), "a realm at the target is left alone")
		assert.Empty(t, again.said["profile"])
	})

	t.Run("P.C1 a new realm, as the import makes it, is at the target already", func(t *testing.T) {
		clients, profile := pc1Realm(t, nil)
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)
		out := rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Empty(t, r.writes(), "the Job's checks are what the import makes")
	})

	t.Run("P.C1 an attribute declared otherwise is set so in its place, keeping an admin's name, annotations and group", func(t *testing.T) {
		clients, profile := pc1Realm(t, nil)
		attrs := profile["attributes"].([]any)
		require.Equal(t, "libraries", attrs[5].(map[string]any)["name"])
		attrs[5] = map[string]any{"name": "libraries", "multivalued": false, "displayName": "Shelves",
			"annotations": map[string]any{"inputType": "multiselect"}, "group": "user-metadata",
			"required":    map[string]any{"roles": []any{"user"}},
			"permissions": map[string]any{"view": []any{"admin", "user"}, "edit": []any{"admin", "user"}}}
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)
		out := rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Equal(t, "set the user attributes libraries as declared", out.said["profile"])
		assert.Equal(t, []string{"profile [5] libraries: validations permissions multivalued -required"}, r.writes())
		want := deepCopy(declaration("libraries")).(map[string]any)
		want["displayName"] = "Shelves"
		want["annotations"] = map[string]any{"inputType": "multiselect"}
		want["group"] = "user-metadata"
		assert.Equal(t, want, r.profile()["attributes"].([]any)[5], "in its place: the platform's part as declared, the admin's kept")

		r.set(r.realm())
		again := rightsRun(r, job)
		require.Zero(t, again.exit, again.stderr)
		assert.Empty(t, r.writes(), "and so the next run finds it")
	})

	t.Run("P.C1 a mapper made otherwise is set so in place, the client never without it", func(t *testing.T) {
		clients, profile := pc1Realm(t, nil)
		var id any
		for _, c := range clients {
			if c.ClientID == "chino-tv" {
				m := mapperOf(c, "downloads")
				m["config"].(map[string]any)["jsonType.label"] = "String"
				id = m["id"]
			}
		}
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)
		out := rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Equal(t, []string{"mapper update chino-tv downloads"}, r.writes(), "no delete: the client is never without it")
		m := mapperOf(r.clients()["chino-tv"], "downloads")
		assert.Equal(t, id, m["id"], "the same mapper")
		assert.Equal(t, wantMappers["downloads"], withoutID(m))
		assert.Contains(t, out.stdout, "realm-config: chino-tv: the mapper downloads puts the claim downloads into its access tokens, set in place")
	})

	// A max-rating of another kind — a hardcoded claim someone put in its
	// place, say — cannot be set in place.
	otherKind := func(clients []*fakeClient) {
		for _, c := range clients {
			if c.ClientID == "chino-tv" {
				m := mapperOf(c, "max-rating")
				m["protocolMapper"] = "oidc-hardcoded-claim-mapper"
				m["config"] = map[string]any{"claim.name": "max_rating", "claim.value": "21", "jsonType.label": "int", "access.token.claim": "true"}
			}
		}
	}

	t.Run("P.C1 a mapper of another kind is made anew, its client without the audience until the audience step", func(t *testing.T) {
		clients, profile := pc1Realm(t, nil)
		otherKind(clients)
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)
		out := rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Equal(t, []string{
			"mapper delete chino-tv audience-chino", "mapper delete chino-tv max-rating", "mapper create chino-tv max-rating",
			"mapper create chino-tv audience-chino",
		}, r.writes(), "the audience off first, the mapper made anew, the audience back last")
		tv := r.clients()["chino-tv"]
		assert.Equal(t, wantMappers["max-rating"], withoutID(mapperOf(tv, "max-rating")))
		assert.Equal(t, wantMappers["audience-chino"], withoutID(mapperOf(tv, "audience-chino")))
	})

	t.Run("P.C1 a make that fails after a mapper of another kind leaves the client without the audience", func(t *testing.T) {
		clients, profile := pc1Realm(t, nil)
		otherKind(clients)
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)
		env := map[string]string{kcadmFail: `"name":"max-rating"`}
		for k, v := range job {
			env[k] = v
		}
		out := rightsRun(r, env)
		assert.Equal(t, 1, out.exit)
		assert.Equal(t, "cannot give the client chino-tv the mapper max-rating: HTTP error 500", out.termination)
		tv := r.clients()["chino-tv"]
		assert.Nil(t, mapperOf(tv, "max-rating"))
		assert.Nil(t, mapperOf(tv, "audience-chino"), "chino-api takes none of its tokens: no uncapped person")
		for _, other := range []string{"chino-mobile", "chino-web", "zae", "zaentrum-web"} {
			assert.NotNil(t, mapperOf(r.clients()[other], "audience-chino"), "%s keeps its audience", other)
		}

		r.set(r.realm())
		out = rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Equal(t, []string{"mapper create chino-tv max-rating", "mapper create chino-tv audience-chino"}, r.writes(),
			"the next run makes the cap, then gives the audience back")
	})

	t.Run("P.C1 a run that stops on a right gives no client the audience", func(t *testing.T) {
		clients, profile := pc1Realm(t, today)
		for _, c := range clients {
			if c.ClientID == "zae" {
				c.ProtocolMappers = []map[string]any{mapperOf(c, "max-rating")}
			}
		}
		r := newRealmRun(t, anImportedRealm())
		r.setClients(clients)
		r.setProfile(profile)
		env := map[string]string{kcadmFail: `"name":"max-streams"`}
		for k, v := range job {
			env[k] = v
		}
		out := rightsRun(r, env)
		assert.Equal(t, 1, out.exit)
		assert.Equal(t, "cannot give the client chino-mobile the mapper max-streams: HTTP error 500", out.termination)
		assert.Nil(t, mapperOf(r.clients()["zae"], "audience-chino"), "zae's tokens are not chino-api's yet")

		r.set(r.realm())
		out = rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		writes := r.writes()
		require.NotEmpty(t, writes)
		assert.Equal(t, "mapper create zae audience-chino", writes[len(writes)-1], "the audience last, after every right")
		for _, name := range append([]string{"max-rating"}, newMappers...) {
			assert.NotNil(t, mapperOf(r.clients()["zae"], name), name)
		}
	})

	t.Run("P.C1 a client the realm lacks is said, and the rest are mapped", func(t *testing.T) {
		clients, profile := pc1Realm(t, nil)
		var others []*fakeClient
		for _, c := range clients {
			if c.ClientID != "zae" {
				others = append(others, c)
			}
		}
		r := newRealmRun(t, anImportedRealm())
		r.setClients(others)
		r.setProfile(profile)
		out := rightsRun(r, job)
		require.Zero(t, out.exit, out.stderr)
		assert.Equal(t, "zae", out.said["unrighted"])
		assert.Empty(t, r.writes())
	})
}

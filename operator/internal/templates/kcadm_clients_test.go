package templates

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/stretchr/testify/require"
)

// The stand-in kcadm (kcadm_test.go) answers, besides the realm's settings,
// what the realm Job's steps ask of the realm's clients, their protocol
// mappers and the realm's user profile, in the form the steps read from the
// kcadm of Keycloak 26.0.7 — JSON pretty-printed as "name" : value, csv rows
// — which, unlike the realm's settings, was not measured here against a
// running Keycloak:
//
//   - get clients -q clientId=<clientId> --fields id --format csv --noquotes:
//     the id of the client of that clientId, or nothing.
//   - get clients/<id>/protocol-mappers/models --fields id,name --format csv
//     --noquotes: a line id,name for each of its mappers.
//   - get clients/<id>/protocol-mappers/models/<mapper id>: the mapper.
//   - create clients/<id>/protocol-mappers/models -f -: the mapper given,
//     with an id of its own; one of a name the client has already is refused,
//     as Keycloak refuses it.
//   - delete clients/<id>/protocol-mappers/models/<mapper id>.
//   - get users/profile --fields <spec>: the profile projected on the spec,
//     an attribute's fields in the order of Keycloak's representation of one
//     (name, displayName, validations, annotations, required, permissions —
//     view, edit — selector, group, multivalued), every other map's keys in
//     the order they were written, which is the chart's, sorted; with
//     --format csv --noquotes, the values of the one field asked for, joined
//     by commas.
//   - update users/profile -s attributes+=<attribute> or
//     -s attributes[<i>]=<attribute>: the attribute appended, or put in the
//     place of the i-th.
//
// It keeps the clients in <dir>/clients.json and the profile in
// <dir>/profile.json, and logs each write to writes.log: "mapper create" or
// "mapper delete" with the clientId and the mapper's name, or "profile +" or
// "profile [<i>]" with the attribute's name.

// fakeClient is a client as the stand-in keeps it.
type fakeClient struct {
	ID              string           `json:"id"`
	ClientID        string           `json:"clientId"`
	ProtocolMappers []map[string]any `json:"protocolMappers"`
}

func loadJSON(dir, name string, v any) {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		panic(err)
	}
}

func saveJSON(dir, name string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		panic(err)
	}
}

func fakeKcadmInRealm(dir string, args []string, body []byte, stdout, stderr io.Writer) int {
	unanswered := func() int {
		fmt.Fprintf(stderr, "the stand-in kcadm does not answer %q\n", args)
		return 2
	}
	if args[1] == "users/profile" {
		return fakeProfile(dir, args, stdout, stderr)
	}
	var clients []*fakeClient
	loadJSON(dir, "clients.json", &clients)
	csv := value(args, "--format") == "csv" && has(args, "--noquotes")
	if args[0] == "get" && args[1] == "clients" {
		want, ok := strings.CutPrefix(value(args, "-q"), "clientId=")
		if !ok || value(args, "--fields") != "id" || !csv {
			return unanswered()
		}
		for _, c := range clients {
			if c.ClientID == want {
				fmt.Fprintln(stdout, c.ID)
			}
		}
		return 0
	}
	path := strings.Split(args[1], "/")
	if len(path) < 4 || len(path) > 5 || path[2] != "protocol-mappers" || path[3] != "models" {
		return unanswered()
	}
	var c *fakeClient
	for _, cc := range clients {
		if cc.ID == path[1] {
			c = cc
		}
	}
	if c == nil {
		fmt.Fprintln(stderr, "Resource not found for url: clients/"+path[1])
		return 1
	}
	at := -1
	if len(path) == 5 {
		for i, m := range c.ProtocolMappers {
			if m["id"] == path[4] {
				at = i
			}
		}
		if at < 0 {
			fmt.Fprintln(stderr, "Resource not found for url: "+args[1])
			return 1
		}
	}
	switch {
	case args[0] == "get" && len(path) == 4:
		if value(args, "--fields") != "id,name" || !csv {
			return unanswered()
		}
		for _, m := range c.ProtocolMappers {
			fmt.Fprintf(stdout, "%s,%s\n", m["id"], m["name"])
		}
		return 0
	case args[0] == "get":
		if has(args, "--fields") {
			return unanswered()
		}
		fmt.Fprintln(stdout, pretty(c.ProtocolMappers[at], ""))
		return 0
	case args[0] == "create" && len(path) == 4:
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			fmt.Fprintf(stderr, "Failed to parse JSON: %v\n", err)
			return 1
		}
		for _, have := range c.ProtocolMappers {
			if have["name"] == m["name"] {
				fmt.Fprintln(stderr, "Conflict: Protocol mapper exists with same name")
				return 1
			}
		}
		var made int
		loadJSON(dir, "made.json", &made)
		made++
		saveJSON(dir, "made.json", made)
		m["id"] = c.ClientID + "-mapper-" + strconv.Itoa(made)
		c.ProtocolMappers = append(c.ProtocolMappers, m)
		saveJSON(dir, "clients.json", clients)
		appendLine(dir, "writes.log", fmt.Sprintf("mapper create %s %s", c.ClientID, m["name"]))
		return 0
	case args[0] == "delete" && len(path) == 5:
		name := c.ProtocolMappers[at]["name"]
		c.ProtocolMappers = append(c.ProtocolMappers[:at], c.ProtocolMappers[at+1:]...)
		saveJSON(dir, "clients.json", clients)
		appendLine(dir, "writes.log", fmt.Sprintf("mapper delete %s %s", c.ClientID, name))
		return 0
	}
	return unanswered()
}

func fakeProfile(dir string, args []string, stdout, stderr io.Writer) int {
	var profile map[string]any
	loadJSON(dir, "profile.json", &profile)
	switch args[0] {
	case "get":
		spec := value(args, "--fields")
		if spec == "" {
			fmt.Fprintln(stderr, "the stand-in kcadm answers fields alone")
			return 2
		}
		projected := project(profile, parseFieldSpec(spec)).(map[string]any)
		if value(args, "--format") != "csv" {
			fmt.Fprintln(stdout, inKeycloaksOrder(projected, "", ""))
			return 0
		}
		// One field of each attribute, as kcadm's csv has it: on one line.
		var cells []string
		attrs, _ := projected["attributes"].([]any)
		for _, a := range attrs {
			for _, v := range a.(map[string]any) {
				cells = append(cells, fmt.Sprint(v))
			}
		}
		fmt.Fprintln(stdout, strings.Join(cells, ","))
		return 0
	case "update":
		sets := values(args, "-s")
		if len(sets) == 0 || has(args, "-f") {
			fmt.Fprintf(stderr, "the stand-in kcadm does not answer %q\n", args)
			return 2
		}
		attrs, _ := profile["attributes"].([]any)
		for _, s := range sets {
			name, v, _ := strings.Cut(s, "=")
			var a map[string]any
			if err := json.Unmarshal([]byte(v), &a); err != nil {
				fmt.Fprintf(stderr, "Failed to parse JSON: %v\n", err)
				return 1
			}
			switch {
			case name == "attributes+":
				attrs = append(attrs, a)
				appendLine(dir, "writes.log", fmt.Sprintf("profile + %s", a["name"]))
			case strings.HasPrefix(name, "attributes[") && strings.HasSuffix(name, "]"):
				i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "attributes["), "]"))
				if err != nil || i < 0 || i >= len(attrs) {
					fmt.Fprintf(stderr, "Index out of bounds: %s\n", name)
					return 1
				}
				attrs[i] = a
				appendLine(dir, "writes.log", fmt.Sprintf("profile [%d] %s", i, a["name"]))
			default:
				fmt.Fprintf(stderr, "the stand-in kcadm does not answer %q\n", args)
				return 2
			}
		}
		profile["attributes"] = attrs
		saveJSON(dir, "profile.json", profile)
		return 0
	}
	fmt.Fprintf(stderr, "the stand-in kcadm does not answer %q\n", args)
	return 2
}

// fieldSpec is kcadm's --fields: each name, and what of it is asked for; nil
// for all of it.
type fieldSpec map[string]fieldSpec

func parseFieldSpec(s string) fieldSpec {
	spec, rest := parseFields(s)
	if rest != "" {
		panic("a field spec that does not close: " + s)
	}
	return spec
}

func parseFields(s string) (fieldSpec, string) {
	out := fieldSpec{}
	for s != "" {
		end := strings.IndexAny(s, ",()")
		if end < 0 {
			out[s] = nil
			return out, ""
		}
		name := s[:end]
		switch s[end] {
		case ',':
			out[name] = nil
			s = s[end+1:]
		case ')':
			if name != "" {
				out[name] = nil
			}
			return out, s[end:]
		case '(':
			sub, rest := parseFields(s[end+1:])
			if !strings.HasPrefix(rest, ")") {
				panic("a field spec that does not close: " + s)
			}
			out[name] = sub
			s = strings.TrimPrefix(rest[1:], ",")
		}
	}
	return out, ""
}

// project is v with only what spec asks for.
func project(v any, spec fieldSpec) any {
	if spec == nil {
		return deepCopy(v)
	}
	if _, all := spec["*"]; all {
		return deepCopy(v)
	}
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for name, sub := range spec {
			if val, ok := t[name]; ok && val != nil {
				out[name] = project(val, sub)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = project(e, spec)
		}
		return out
	}
	return v
}

// inKeycloaksOrder prints a user profile, or a projection of one, as kcadm
// prints it: an attribute's fields in the order of Keycloak's representation,
// every other map's keys sorted, a list on one line.
func inKeycloaksOrder(v any, where, indent string) string {
	switch t := v.(type) {
	case map[string]any:
		var order []string
		switch where {
		case "attribute":
			order = []string{"name", "displayName", "validations", "annotations", "required", "permissions", "selector", "group", "multivalued"}
		case "permissions":
			order = []string{"view", "edit"}
		case "required":
			order = []string{"roles", "scopes"}
		}
		var keys []string
		for _, k := range order {
			if _, ok := t[k]; ok {
				keys = append(keys, k)
			}
		}
		var rest []string
		for k := range t {
			if !contains(order, k) {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		keys = append(keys, rest...)
		if len(keys) == 0 {
			return "{ }"
		}
		var parts []string
		for _, k := range keys {
			inner := "other"
			switch {
			case where == "" && k == "attributes":
				inner = "attribute"
			case where == "attribute" && (k == "permissions" || k == "required"):
				inner = k
			}
			parts = append(parts, indent+"  "+quote(k)+" : "+inKeycloaksOrder(t[k], inner, indent+"  "))
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n" + indent + "}"
	case []any:
		var parts []string
		for _, e := range t {
			parts = append(parts, inKeycloaksOrder(e, where, indent))
		}
		return "[ " + strings.Join(parts, ", ") + " ]"
	case string:
		return quote(t)
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

// setClients gives the realm these clients, each with its id.
func (r *realmRun) setClients(clients []*fakeClient) {
	r.t.Helper()
	saveJSON(r.dir, "clients.json", clients)
}

// clients are the realm's clients, by clientId.
func (r *realmRun) clients() map[string]*fakeClient {
	r.t.Helper()
	var list []*fakeClient
	loadJSON(r.dir, "clients.json", &list)
	out := map[string]*fakeClient{}
	for _, c := range list {
		out[c.ClientID] = c
	}
	return out
}

// setProfile gives the realm this user profile.
func (r *realmRun) setProfile(profile map[string]any) {
	r.t.Helper()
	require.NotNil(r.t, profile)
	saveJSON(r.dir, "profile.json", profile)
}

// profile is the realm's user profile.
func (r *realmRun) profile() map[string]any {
	r.t.Helper()
	var profile map[string]any
	loadJSON(r.dir, "profile.json", &profile)
	return profile
}

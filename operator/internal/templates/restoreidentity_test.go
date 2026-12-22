package templates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// files/restore-identity.sh is run here, whole, as the chart ships it, with
// bash, against stand-ins for the provider's kc.sh and kcadm.sh. The stand-ins
// are this test binary itself: run with idpDir set, it is the tool its name
// says, over the provider's database kept in <dir>/idp.json, and answers as
// Keycloak 26.0.7 did over the chart's realm (TestRC13AgainstARealProvider
// runs the script against the real one):
//
//   - kc.sh bootstrap-admin makes an admin of the realm master with the mark
//     is_temporary_admin, and ends with 0 also where the name is taken and it
//     made none;
//   - kc.sh start runs until it is told to stop; kcadm reaches the provider
//     only while it does;
//   - a sign-in with a wrong password, or with a right one that has to be
//     changed first, is refused with the provider's words, and a wrong one is
//     counted;
//   - a password the realm's policy refuses is answered with the policy's
//     message and its key;
//   - the mark is shown of accounts that are looked for, and not of one read by
//     its id;
//   - an account the realm import made has no creation time; a new password
//     has a new date and no label.
//
// Each call's arguments go to calls.log, each write to writes.log, and the heap
// a recovery is given beside a provider that runs to beside.log. idpFail has
// the calls that hold its text fail, saying idpWhy; with idpDies the recovery
// fails once it has made its admin.
const (
	idpDir  = "ZAENTRUM_TEST_IDENTITY"
	idpFail = "ZAENTRUM_TEST_IDENTITY_FAIL"
	idpWhy  = "ZAENTRUM_TEST_IDENTITY_WHY"
	idpDies = "ZAENTRUM_TEST_IDENTITY_DIES"

	idpFirstStart = int64(1_700_000_000_000)
	idpNow        = int64(1_800_000_000_000)
)

func init() {
	if dir := os.Getenv(idpDir); dir != "" {
		if filepath.Base(os.Args[0]) == "kc.sh" {
			os.Exit(fakeProvider(dir, os.Args[1:], os.Stdout, os.Stderr))
		}
		os.Exit(fakeProviderAdmin(dir, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
}

type idpUser struct {
	ID, Realm, Username, Email, Password string
	Created, PasswordDate                int64
	Label                                string
	Disabled, Marked, Admin              bool
	Actions                              []string
	Failures                             int
}

type idpState struct {
	Users   []*idpUser
	Realms  []string
	Clients map[string]string // the secret of each client of the realm zaentrum
	// MinLength is the password policy of the realm zaentrum.
	MinLength int
}

func (s *idpState) user(realm, name string) *idpUser {
	for _, u := range s.Users {
		if u.Realm == realm && u.Username == name {
			return u
		}
	}
	return nil
}

func (s *idpState) byID(realm, id string) *idpUser {
	for _, u := range s.Users {
		if u.Realm == realm && u.ID == id {
			return u
		}
	}
	return nil
}

func fakeProvider(dir string, args []string, stdout, stderr io.Writer) int {
	appendLine(dir, "calls.log", "kc.sh "+strings.Join(args, " "))
	if f := os.Getenv(idpFail); f != "" && strings.Contains("kc.sh "+strings.Join(args, " "), f) {
		fmt.Fprintln(stderr, os.Getenv(idpWhy))
		return 1
	}
	switch args[0] {
	case "bootstrap-admin":
		name := value(args, "--username")
		password := ""
		for _, a := range args {
			if env, ok := strings.CutPrefix(a, "--password:env="); ok {
				password = os.Getenv(env)
			}
		}
		if args[1] != "user" || name == "" || password == "" || !has(args, "--no-prompt") {
			fmt.Fprintf(stderr, "the stand-in kc.sh does not take %q\n", args)
			return 2
		}
		if _, err := os.Stat(filepath.Join(dir, "running")); err == nil {
			appendLine(dir, "beside.log", "heap "+os.Getenv("JAVA_OPTS_KC_HEAP"))
		}
		var s idpState
		loadJSON(dir, "idp.json", &s)
		if s.user("master", name) != nil || os.Getenv("ZAENTRUM_TEST_IDENTITY_NONE") != "" {
			fmt.Fprintf(stdout, "KC-SERVICES0010: Failed to add user '%s' to realm 'master': user with username exists\n", name)
			return 0
		}
		s.Users = append(s.Users, &idpUser{ID: "id-" + name, Realm: "master", Username: name, Password: password,
			Created: idpNow, PasswordDate: idpNow, Marked: true, Admin: true})
		saveJSON(dir, "idp.json", s)
		appendLine(dir, "writes.log", "recovery "+name)
		if os.Getenv(idpDies) != "" {
			return 137
		}
		return 0
	case "start":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		saveJSON(dir, "running", os.Getpid())
		select {
		case <-stop:
		case <-time.After(time.Minute):
		}
		_ = os.Remove(filepath.Join(dir, "running"))
		appendLine(dir, "calls.log", "kc.sh stopped")
		return 143
	}
	fmt.Fprintf(stderr, "the stand-in kc.sh does not take %q\n", args)
	return 2
}

func fakeProviderAdmin(dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	line := strings.Join(args, " ")
	appendLine(dir, "calls.log", "kcadm "+line)
	if _, err := os.Stat(filepath.Join(dir, "running")); err != nil {
		fmt.Fprintln(stderr, "Connect to http://127.0.0.1:8080 failed: Connection refused")
		return 1
	}
	var body []byte
	if has(args, "-f") {
		body, _ = io.ReadAll(stdin)
	}
	var s idpState
	loadJSON(dir, "idp.json", &s)
	save := func(write string) int {
		saveJSON(dir, "idp.json", s)
		appendLine(dir, "writes.log", write)
		return 0
	}
	refuse := func(why string) int {
		fmt.Fprintln(stderr, why)
		return 1
	}
	if f := os.Getenv(idpFail); f != "" && strings.Contains("kcadm "+line, f) {
		return refuse(strings.ReplaceAll(os.Getenv(idpWhy), "{body}", string(body)))
	}
	config := value(args, "--config")
	if args[0] == "config" {
		realm, name := value(args, "--realm"), value(args, "--user")
		u := s.user(realm, name)
		switch {
		case value(args, "--server") != "http://127.0.0.1:8080":
			return refuse("not the provider in here")
		case u == nil:
			return refuse("Invalid user credentials [invalid_grant]")
		case u.Password != os.Getenv("KC_CLI_PASSWORD"):
			u.Failures++
			saveJSON(dir, "idp.json", s)
			return refuse("Invalid user credentials [invalid_grant]")
		case u.Disabled:
			return refuse("Account disabled [invalid_grant]")
		case len(u.Actions) > 0:
			return refuse("Account is not fully set up [invalid_grant]")
		}
		if err := os.WriteFile(config, []byte(realm+"/"+name), 0o600); err != nil {
			return refuse(err.Error())
		}
		return 0
	}
	session, _ := os.ReadFile(config)
	realm, name, _ := strings.Cut(string(session), "/")
	if u := s.user(realm, name); u == nil || realm != "master" || !u.Admin {
		return refuse("HTTP error - 401 Unauthorized")
	}

	realm = value(args, "-r")
	path := strings.Split(args[1], "/")
	fields := value(args, "--fields")
	csv := value(args, "--format") == "csv" && has(args, "--noquotes")
	num := func(n int64) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(n, 10)
	}
	var u *idpUser
	if path[0] == "users" && len(path) > 1 {
		if u = s.byID(realm, path[1]); u == nil {
			return refuse("Resource not found for url: " + args[1])
		}
	}
	switch what := args[0] + " " + path[0]; {
	case what == "get realms" && fields == "realm" && csv:
		fmt.Fprintln(stdout, strings.Join(s.Realms, "\n"))
		return 0
	case what == "get users" && len(path) == 1 && (csv || fields == ""):
		for _, u := range s.Users {
			ok := u.Realm == realm
			for _, q := range values(args, "-q") {
				switch k, v, _ := strings.Cut(q, "="); k {
				case "username":
					ok = ok && (u.Username == v || !has(args, "exact=true") && strings.Contains(u.Username, v))
				case "q":
					ok = ok && v == "is_temporary_admin:true" && u.Marked
				}
			}
			if ok && fields == "" {
				attributes := ""
				if u.Marked {
					attributes = "\n  \"attributes\" : {\n    \"is_temporary_admin\" : [ \"true\" ]\n  },"
				}
				fmt.Fprintf(stdout, "[ {\n  \"id\" : %q,\n  \"username\" : %q,%s\n  \"enabled\" : %v\n} ]", u.ID, u.Username, attributes, !u.Disabled)
			} else if ok {
				fmt.Fprintln(stdout, map[string]string{"id": u.ID, "id,username": u.ID + "," + u.Username, "createdTimestamp": num(u.Created),
					"createdTimestamp,username": num(u.Created) + "," + u.Username}[fields])
			}
		}
		return 0
	case what == "get users" && len(path) == 2 && fields == "":
		fmt.Fprintf(stdout, "{\n  \"id\" : %q,\n  \"username\" : %q,\n  \"enabled\" : %v\n}\n", u.ID, u.Username, !u.Disabled)
		return 0
	case what == "get users" && len(path) == 2 && csv:
		fmt.Fprintln(stdout, map[string]string{"email": u.Email, "createdTimestamp": num(u.Created), "requiredActions": strings.Join(u.Actions, ",")}[fields])
		return 0
	case what == "get users" && len(path) == 3 && path[2] == "credentials" && csv:
		fmt.Fprintln(stdout, map[string]string{"type,createdDate,userLabel": "otp,1,\npassword," + num(u.PasswordDate) + "," + u.Label,
			"id,type": "otp-" + u.ID + ",otp\ncredential-" + u.ID + ",password"}[fields])
		return 0
	case what == "update users" && len(path) == 2:
		u.Disabled, u.Actions = false, nil
		return save("enable " + u.Username)
	case what == "update users" && len(path) == 3 && path[2] == "reset-password":
		var c struct {
			Type, Value string
			Temporary   bool
		}
		if err := json.Unmarshal(body, &c); err != nil || c.Type != "password" {
			return refuse("Failed to parse JSON")
		}
		if realm == "zaentrum" && len(c.Value) < s.MinLength {
			return refuse(fmt.Sprintf("Invalid password: minimum length %d. [invalidPasswordMinLengthMessage]", s.MinLength))
		}
		u.Password, u.PasswordDate, u.Label = c.Value, idpNow, ""
		if c.Temporary {
			u.Actions = []string{"UPDATE_PASSWORD"}
		}
		return save("password " + realm + " " + u.Username)
	case what == "update users" && len(path) == 5 && path[3] == "credential-"+u.ID && path[4] == "userLabel":
		if value(args, "-h") != "Content-Type=text/plain" {
			return refuse("HTTP error - 415 Unsupported Media Type")
		}
		u.Label = string(body)
		return save("label " + u.Username)
	case what == "delete users" && len(path) == 2:
		var kept []*idpUser
		for _, other := range s.Users {
			if other != u {
				kept = append(kept, other)
			}
		}
		s.Users = kept
		return save("delete " + u.Username)
	case what == "delete attack-detection" && len(path) == 4:
		if u := s.byID(realm, path[3]); u != nil {
			u.Failures = 0
		}
		saveJSON(dir, "idp.json", s)
		return 0
	case what == "get clients" && len(path) == 1 && fields == "id" && csv:
		id := strings.TrimPrefix(value(args, "-q"), "clientId=")
		if _, ok := s.Clients[id]; ok {
			fmt.Fprintln(stdout, id)
		}
		return 0
	case what == "get clients" && len(path) == 3 && path[2] == "client-secret" && fields == "value" && csv:
		fmt.Fprintln(stdout, s.Clients[path[1]])
		return 0
	case what == "update clients" && len(path) == 2 && has(args, "-m"):
		var c struct{ Secret string }
		if err := json.Unmarshal(body, &c); err != nil {
			return refuse("Failed to parse JSON")
		}
		s.Clients[path[1]] = c.Secret
		return save("secret " + path[1])
	}
	fmt.Fprintf(stderr, "the stand-in kcadm does not answer %q\n", args)
	return 2
}

// idpRun is the provider's database the stand-ins keep, and the script run
// over it with this install's Secrets.
type idpRun struct {
	t   *testing.T
	dir string
	env map[string]string

	exit    int
	out     string
	termlog string
}

// Secrets that need quoting in JSON, in a shell and in a pattern.
var idpSecrets = map[string]string{
	"ADMIN_USERNAME": "admin", "ADMIN_PASSWORD": `this "install's" \ $(admin) *`, "MANAGER_SECRET": "this-manager's\"secret",
	"FIRST_ADMIN_PASSWORD": "this-first-password", "DEMO_USER_PASSWORD": "this-demo-password", "VERIFY_PASSWORD": "this-verify-password",
	"VERIFY_EMAIL": "zaentrum-verify@zaentrum.invalid", "KC_DB_PASSWORD": "this-database-password",
}

// anotherInstalls is the provider's database of a set another install made:
// its accounts as its first start and its first administrator left them, the
// self-test's, a person's, and a person's in the realm master.
func anotherInstalls() idpState {
	return idpState{
		Realms:  []string{"master", "zaentrum"},
		Clients: map[string]string{"zaentrum-manager": "that-manager-secret", "zaentrum-people": "that-people-secret"},
		Users: []*idpUser{
			{ID: "m1", Realm: "master", Username: "admin", Password: "that-admin", Created: idpFirstStart, PasswordDate: idpFirstStart, Marked: true, Admin: true},
			{ID: "m2", Realm: "master", Username: "nora", Password: "nora's", Created: idpFirstStart + 9e9, PasswordDate: idpFirstStart + 9e9, Admin: true},
			{ID: "z1", Realm: "zaentrum", Username: "admin", Password: "that-first", PasswordDate: idpFirstStart - 400, Actions: []string{"UPDATE_PASSWORD"}},
			{ID: "z2", Realm: "zaentrum", Username: "demo", Password: "that-demo", PasswordDate: idpFirstStart - 400},
			{ID: "z3", Realm: "zaentrum", Username: "zaentrum-verify", Email: "zaentrum-verify@zaentrum.invalid", Password: "that-verify",
				Created: idpFirstStart + 9e5, PasswordDate: idpFirstStart + 9e8},
			{ID: "z4", Realm: "zaentrum", Username: "alice", Email: "alice@example.org", Password: "alice's", Created: idpFirstStart + 9e8, PasswordDate: idpFirstStart + 9e8},
		},
	}
}

func newIdpRun(t *testing.T, s idpState) *idpRun {
	t.Helper()
	r := &idpRun{t: t, dir: t.TempDir(), env: map[string]string{}}
	for k, v := range idpSecrets {
		r.env[k] = v
	}
	self, err := os.Executable()
	require.NoError(t, err)
	for _, tool := range []string{"kc.sh", "kcadm.sh"} {
		require.NoError(t, os.Symlink(self, filepath.Join(r.dir, tool)))
	}
	saveJSON(r.dir, "idp.json", s)
	return r
}

func (r *idpRun) state() idpState {
	var s idpState
	loadJSON(r.dir, "idp.json", &s)
	return s
}

func (r *idpRun) change(f func(*idpState)) {
	s := r.state()
	f(&s)
	saveJSON(r.dir, "idp.json", s)
}

// run runs the script to its end. Whatever the run did, no secret is in an
// argument, in what it printed or in its termination message, the provider it
// started has stopped, and a run that ended well left no temporary admin.
func (r *idpRun) run(env ...string) *idpRun {
	r.t.Helper()
	for _, log := range []string{"calls.log", "writes.log", "beside.log", "termlog"} {
		_ = os.Remove(filepath.Join(r.dir, log))
	}
	cmd := exec.Command("bash", "-c", chartFile(r.t, "files/restore-identity.sh"))
	cmd.Env = append(os.Environ(), idpDir+"="+r.dir, "KC_SH="+filepath.Join(r.dir, "kc.sh"), "KCADM="+filepath.Join(r.dir, "kcadm.sh"),
		"TERMINATION_LOG="+filepath.Join(r.dir, "termlog"), "KC_WAIT_SECONDS=20", "TMPDIR="+r.t.TempDir())
	for k, v := range r.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env, env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	r.exit = cmd.ProcessState.ExitCode()
	if err != nil && r.exit < 0 {
		r.t.Fatalf("the script did not end: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(r.dir, "termlog"))
	r.out, r.termlog = out.String(), string(raw)

	calls := strings.Join(r.lines("calls.log"), "\n")
	for name, secret := range r.env {
		if name == "ADMIN_USERNAME" || name == "VERIFY_EMAIL" || secret == "" {
			continue
		}
		quoted := strings.Trim(quote(secret), `"`)
		for where, text := range map[string]string{"an argument": calls, "the log": r.out, "the message": r.termlog} {
			assert.NotContains(r.t, text, secret, "%s is in %s", name, where)
			assert.NotContains(r.t, text, quoted, "%s is in %s", name, where)
		}
	}
	assert.NoFileExists(r.t, filepath.Join(r.dir, "running"), "the provider in here has stopped")
	if r.exit == 0 {
		assert.Empty(r.t, r.temporary(), "nothing the recovery made is left")
	}
	return r
}

func (r *idpRun) lines(name string) []string {
	return (&realmRun{t: r.t, dir: r.dir}).lines(name)
}

// writes are the writes of the last run, but those of its temporary admin.
func (r *idpRun) writes() []string {
	var out []string
	for _, w := range r.lines("writes.log") {
		if !strings.Contains(w, " zaentrum-restore-") {
			out = append(out, w)
		}
	}
	return out
}

func (r *idpRun) temporary() []string {
	var out []string
	for _, u := range r.state().Users {
		if strings.HasPrefix(u.Username, "zaentrum-restore-") {
			out = append(out, u.Username)
		}
	}
	return out
}

func (r *idpRun) password(realm, name string) string {
	r.t.Helper()
	s := r.state()
	u := s.user(realm, name)
	require.NotNil(r.t, u, "%s of the realm %s", name, realm)
	return u.Password
}

// R.C13: after a set another install made, the provider's own admin, the
// client zaentrum-manager and the accounts whose password the platform keeps
// in a Secret have this install's; every person keeps their password; what the
// recovery made is gone, an earlier run's too.
func TestRC13AnotherInstallsSetGetsThisInstallsSecrets(t *testing.T) {
	s := anotherInstalls()
	s.Users = append(s.Users, &idpUser{ID: "m9", Realm: "master", Username: "zaentrum-restore-0123456789abcdef", Password: "lost", Marked: true, Admin: true, Created: idpFirstStart + 9e9})
	r := newIdpRun(t, s).run()
	require.Zero(t, r.exit, r.out)

	assert.Equal(t, idpSecrets["ADMIN_PASSWORD"], r.password("master", "admin"))
	assert.Equal(t, idpSecrets["MANAGER_SECRET"], r.state().Clients["zaentrum-manager"])
	assert.Equal(t, idpSecrets["VERIFY_PASSWORD"], r.password("zaentrum", "zaentrum-verify"))
	assert.Equal(t, idpSecrets["DEMO_USER_PASSWORD"], r.password("zaentrum", "demo"))
	assert.Equal(t, idpSecrets["FIRST_ADMIN_PASSWORD"], r.password("zaentrum", "admin"))
	after := r.state()
	assert.Equal(t, []string{"UPDATE_PASSWORD"}, after.user("zaentrum", "admin").Actions, "the one-time password is still asked to be changed")

	assert.Equal(t, "alice's", r.password("zaentrum", "alice"))
	assert.Equal(t, "nora's", r.password("master", "nora"))
	assert.Equal(t, "that-people-secret", after.Clients["zaentrum-people"], "the realm Job's")
	for _, u := range after.Users {
		assert.Zero(t, u.Failures, "no failed sign-in is left to lock %s out", u.Username)
	}
	assert.Equal(t, "the identity provider is in step: set the password of the realm master's admin admin, set the secret of zaentrum-manager, "+
		"set the password of zaentrum-verify, set the password of demo, set the password of admin", r.termlog)

	// The recovery comes before the provider starts, and the provider stops
	// last.
	calls := r.lines("calls.log")
	assert.True(t, strings.HasPrefix(calls[0], "kc.sh bootstrap-admin user --username zaentrum-restore-"), calls[0])
	assert.Contains(t, calls[1]+calls[2], "kc.sh start")
	assert.Equal(t, "kc.sh stopped", calls[len(calls)-1])

	// Once more: nothing is written.
	r.run()
	require.Zero(t, r.exit, r.out)
	assert.Empty(t, r.writes())
	assert.Equal(t, "the identity provider is in step", r.termlog)

	// Into a third install: what this step set is still the platform's.
	r.env["DEMO_USER_PASSWORD"], r.env["FIRST_ADMIN_PASSWORD"], r.env["ADMIN_PASSWORD"] = "third-demo", "third-first", "third-admin"
	r.run()
	require.Zero(t, r.exit, r.out)
	assert.Equal(t, "third-demo", r.password("zaentrum", "demo"))
	assert.Equal(t, "third-first", r.password("zaentrum", "admin"))
	assert.Equal(t, "third-admin", r.password("master", "admin"))
}

// R.C13: a person's account that has the name of one of the platform's is not
// taken over, nor is a password somebody chose; what is left is said.
func TestRC13APersonsAccountIsNotTakenOver(t *testing.T) {
	t.Run("the provider's admin, by a name a person has", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.env["ADMIN_USERNAME"] = "nora"
		r.run()
		assert.Equal(t, 1, r.exit)
		assert.Equal(t, "the realm master of the set holds an account nora that is not marked as the provider's own admin, and it was left as it is: "+
			"name another username in Secret zaentrum-keycloak-admin", r.termlog)
		assert.Equal(t, "nora's", r.password("master", "nora"))
		assert.Empty(t, r.writes())
		assert.Empty(t, r.temporary(), "the temporary admin goes with a failure too")
	})
	t.Run("one this install's password signs in to is its admin", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.env["ADMIN_USERNAME"] = "nora"
		r.env["ADMIN_PASSWORD"] = "nora's"
		r.run()
		require.Zero(t, r.exit, r.out)
	})
	for name, c := range map[string]struct {
		change func(*idpUser)
		left   string
	}{
		"made by a person":           {func(u *idpUser) { u.Created = idpFirstStart + 5 }, "demo, not the platform's own"},
		"whose password was changed": {func(u *idpUser) { u.PasswordDate = idpFirstStart + 9e8 }, "demo, whose password was changed"},
		"whose password was changed five minutes after the first start": {
			func(u *idpUser) { u.PasswordDate = idpFirstStart + 5*60_000 }, "demo, whose password was changed"},
		"whose password is more than a minute older than the first start": {
			func(u *idpUser) { u.PasswordDate = idpFirstStart - 60_001 }, "demo, whose password was changed"},
		"whose password has another label":  {func(u *idpUser) { u.PasswordDate, u.Label = idpFirstStart+9e8, "mine" }, "demo, whose password was changed"},
		"whose password has no date at all": {func(u *idpUser) { u.PasswordDate = 0 }, "demo, whose password was changed"},
	} {
		t.Run("a demo user "+name, func(t *testing.T) {
			r := newIdpRun(t, anotherInstalls())
			r.change(func(s *idpState) { c.change(s.user("zaentrum", "demo")) })
			r.run()
			require.Zero(t, r.exit, r.out)
			assert.Equal(t, "that-demo", r.password("zaentrum", "demo"))
			assert.True(t, strings.HasSuffix(r.termlog, "; left as the set has it: "+c.left), r.termlog)
			after := r.state()
			assert.Zero(t, after.user("zaentrum", "demo").Failures, "nor is it tried")
		})
	}
	t.Run("a first administrator who chose a password", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.change(func(s *idpState) { s.user("zaentrum", "admin").Actions = nil })
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "that-first", r.password("zaentrum", "admin"))
	})
	t.Run("a first administrator given a password five minutes after the first start", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.change(func(s *idpState) { s.user("zaentrum", "admin").PasswordDate = idpFirstStart + 5*60_000 })
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "that-first", r.password("zaentrum", "admin"))
		assert.True(t, strings.HasSuffix(r.termlog, "; left as the set has it: admin, whose password was changed"), r.termlog)
	})
	// Without the provider's first admin nothing says when it first started,
	// least of all the temporary admins, this run's or one left behind.
	t.Run("a password chosen just before the backup, in a set whose first admin is gone", func(t *testing.T) {
		s := anotherInstalls()
		s.Users = append(s.Users[1:], &idpUser{ID: "m9", Realm: "master", Username: "zaentrum-restore-0123456789abcdef", Password: "lost", Marked: true, Admin: true, Created: idpNow - 5})
		s.user("zaentrum", "demo").PasswordDate = idpNow - 60_000
		r := newIdpRun(t, s).run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "that-demo", r.password("zaentrum", "demo"))
		assert.Contains(t, r.termlog, "; left as the set has it: demo, whose password may be one somebody chose")
	})
	t.Run("an account of the self-test's name with an address", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.change(func(s *idpState) { s.user("zaentrum", "zaentrum-verify").Email = "somebody@example.org" })
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "that-verify", r.password("zaentrum", "zaentrum-verify"))
		assert.Contains(t, r.termlog, "left as the set has it: zaentrum-verify, not the platform's own")
	})
}

// R.C13: what a set may lack, or have otherwise.
func TestRC13SetsThatDiffer(t *testing.T) {
	t.Run("an admin of another name", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.env["ADMIN_USERNAME"] = "ops"
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, idpSecrets["ADMIN_PASSWORD"], r.password("master", "ops"))
		assert.Equal(t, "that-admin", r.password("master", "admin"), "the set's keeps its password")
		assert.Equal(t, []string{"heap -Xms64m -Xmx256m"}, r.lines("beside.log"), "beside the provider the recovery has a small heap")
		assert.Contains(t, r.termlog, "made the realm master's admin ops, ")
		assert.True(t, strings.HasSuffix(r.termlog, "; left as the set has it: the realm master's admin admin, which keeps the password of the set"), r.termlog)

		// Once more, the admin of this install's name there: it is still said.
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "the identity provider is in step; left as the set has it: the realm master's admin admin, which keeps the password of the set", r.termlog)
	})
	t.Run("an admin that is disabled", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.change(func(s *idpState) {
			u := s.user("master", "admin")
			u.Disabled, u.Actions = true, []string{"UPDATE_PASSWORD"}
		})
		r.run()
		require.Zero(t, r.exit, r.out)
		after := r.state()
		assert.False(t, after.user("master", "admin").Disabled)
		assert.Empty(t, after.user("master", "admin").Actions)
	})
	t.Run("no realm zaentrum", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.change(func(s *idpState) { s.Realms = []string{"master"} })
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "the identity provider is in step: set the password of the realm master's admin admin; "+
			"the set has no realm zaentrum: the provider imports it as it starts", r.termlog)
	})
	t.Run("no Secret of the demo user or the self-test yet", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		delete(r.env, "DEMO_USER_PASSWORD")
		delete(r.env, "VERIFY_PASSWORD")
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, "that-demo", r.password("zaentrum", "demo"))
		assert.True(t, strings.HasSuffix(r.termlog, "; left as the set has it: "+
			"zaentrum-verify, which keeps the password of the set: Secret zaentrum-verify holds none here; "+
			"demo, which keeps the password of the set: Secret zaentrum-demo-user holds none here"), r.termlog)
	})
	// What the realm's policy refuses it refuses every time: the restore would
	// never succeed.
	t.Run("a password policy this install's passwords do not meet", func(t *testing.T) {
		r := newIdpRun(t, anotherInstalls())
		r.change(func(s *idpState) { s.MinLength = 25 })
		r.run()
		require.Zero(t, r.exit, r.out)
		assert.Equal(t, idpSecrets["ADMIN_PASSWORD"], r.password("master", "admin"))
		assert.Equal(t, idpSecrets["MANAGER_SECRET"], r.state().Clients["zaentrum-manager"])
		assert.Equal(t, "that-verify", r.password("zaentrum", "zaentrum-verify"))
		assert.Equal(t, "that-demo", r.password("zaentrum", "demo"))
		assert.Equal(t, "that-first", r.password("zaentrum", "admin"))
		const refused = ", which keeps the password of the set: the realm's password policy refuses this install's: " +
			"Invalid password: minimum length 25. [invalidPasswordMinLengthMessage]"
		assert.Equal(t, "the identity provider is in step: set the password of the realm master's admin admin, set the secret of zaentrum-manager; "+
			"left as the set has it: zaentrum-verify"+refused+"; demo"+refused+"; admin"+refused, r.termlog)
		for _, u := range r.state().Users {
			assert.Zero(t, u.Failures, "no failed sign-in is left to lock %s out", u.Username)
		}
	})
}

// R.C13: a step that fails ends with 1 and its cause, holds no secret, and
// takes its temporary admin away, or names the one that stays.
func TestRC13AStepThatFailsSaysWhy(t *testing.T) {
	const stays = `; the temporary admin zaentrum-restore-[0-9a-f]{16}, whose password nobody holds, may be left in the realm master: the realm Job removes it once it can sign in$`
	for name, c := range map[string]struct {
		env   []string
		drop  string
		state func(*idpState)
		says  string
		stays bool // the message names the temporary admin
		none  bool // though none was made, which the script cannot know
	}{
		"no password of the admin":                 {drop: "ADMIN_PASSWORD", says: `^Secret zaentrum-keycloak-admin holds no username and password of the provider's own admin$`},
		"no secret of the client":                  {drop: "MANAGER_SECRET", says: `^Secret zaentrum-keycloak holds no secret of the client zaentrum-manager$`},
		"the recovery fails":                       {env: []string{idpFail + "=kc.sh bootstrap-admin"}, says: `^the provider's own recovery failed; the Job log says why`, stays: true, none: true},
		"the recovery dies once it made its admin": {env: []string{idpDies + "=1"}, says: `^the provider's own recovery failed; the Job log says why`, stays: true},
		"the password of an account is not taken": {env: []string{idpFail + "=users/z2/reset-password", idpWhy + "=HTTP error - 500 Internal Server Error"},
			says: `^cannot set the password of the account demo of the realm zaentrum: HTTP error - 500 Internal Server Error$`},
		"the recovery makes none": {env: []string{"ZAENTRUM_TEST_IDENTITY_NONE=1"}, says: `^the provider's own recovery made no admin; the Job log says why$`},
		"the provider does not start": {env: []string{idpFail + "=kc.sh start"},
			says: `^the provider does not start over the restored database; the Job log says why`, stays: true},
		"no client in the realm": {state: func(s *idpState) { delete(s.Clients, "zaentrum-manager") },
			says: `^the realm zaentrum of the set has no client zaentrum-manager$`},
		"the admin's password is refused": {env: []string{idpFail + "=/reset-password", idpWhy + "=Invalid password: {body}"},
			says: `^cannot set the password of the account admin of the realm master: Invalid password: .*\*\*\*\*\*\*\*\*\*\*`},
		"the admin's password does not meet the policy": {env: []string{idpFail + "=users/m1/reset-password",
			idpWhy + "=Invalid password: minimum length 99. [invalidPasswordMinLengthMessage]"},
			says: `^the password policy of the realm master refuses the password of Secret zaentrum-keycloak-admin: Invalid password: minimum length 99\. \[`},
		"the client's secret is refused": {env: []string{idpFail + "=update clients/", idpWhy + "=no: {body}"},
			says: `^cannot set the secret of the client zaentrum-manager: no: \{"secret":"\*\*\*\*\*\*\*\*\*\*"\}$`},
		"the temporary admin cannot be removed": {env: []string{idpFail + "=delete users/", idpWhy + "=HTTP error - 500"},
			says: `^cannot remove the temporary admin zaentrum-restore-[0-9a-f]{16}: HTTP error - 500`, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newIdpRun(t, anotherInstalls())
			if c.drop != "" {
				delete(r.env, c.drop)
			}
			if c.state != nil {
				r.change(c.state)
			}
			r.run(c.env...)
			assert.Equal(t, 1, r.exit, r.out)
			assert.Regexp(t, c.says, r.termlog)
			if c.stays {
				assert.Regexp(t, stays, r.termlog)
				assert.Equal(t, c.none, len(r.temporary()) == 0)
			} else {
				assert.Empty(t, r.temporary())
				assert.NotContains(t, r.termlog, "left in the realm master")
			}
			assert.Contains(t, r.out, "restore-identity: "+r.termlog)

			// Asked for again, the step ends well.
			if c.drop == "" && c.state == nil {
				r.run()
				assert.Zero(t, r.exit, r.out)
				assert.Equal(t, idpSecrets["ADMIN_PASSWORD"], r.password("master", "admin"))
				assert.Equal(t, idpSecrets["MANAGER_SECRET"], r.state().Clients["zaentrum-manager"])
			}
		})
	}
}

// R.C13: with the bundled provider the restore Job runs the script after the
// databases are restored, from the image the platform's Keycloak runs, over
// the bundled Postgres and on its own loopback; its Secrets are references.
// With an external provider the Job is the restore alone.
func TestRC13TheRestoreJobsSecondStep(t *testing.T) {
	pod := func(z *zaentrumv1alpha1.Zaentrum) corev1.PodSpec {
		v := NewValues(z)
		v.RestoreDump = restoreDump
		objs, err := Render(v)
		require.NoError(t, err)
		_, hooks := SplitHooks(objs)
		u := RestoreJob(hooks)
		require.NotNil(t, u)
		var job batchv1.Job
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &job))
		return job.Spec.Template.Spec
	}
	z := base("zaentrum")
	z.Spec.Keycloak.Image = "registry.example.org/identity/keycloak:26.0.7-custom"
	z.Spec.Databases.Keycloak = "identity"
	p := pod(z)
	require.Len(t, p.InitContainers, 1)
	assert.Equal(t, RestoreContainer, p.InitContainers[0].Name, "the databases first")
	require.Len(t, p.Containers, 1)
	c := p.Containers[0]
	assert.Equal(t, IdentityContainer, c.Name)
	assert.Equal(t, z.Spec.Keycloak.Image, c.Image)
	assert.Equal(t, []string{chartFile(t, "files/restore-identity.sh")}, c.Args, "the script runs exactly as shipped")
	assert.Equal(t, corev1.TerminationMessageReadFile, c.TerminationMessagePolicy)
	assert.False(t, *c.SecurityContext.AllowPrivilegeEscalation)

	env := envByName(c)
	server := envByName(typedDeployment(t, renderCR(t, z), "keycloak").Spec.Template.Spec.Containers[0])
	for _, name := range []string{"KC_DB", "KC_DB_URL_HOST", "KC_DB_URL_DATABASE", "KC_DB_USERNAME", "KC_DB_PASSWORD", "JAVA_OPTS_KC_HEAP"} {
		assert.Equal(t, server[name], env[name], "%s as the platform's Keycloak has it", name)
	}
	assert.Equal(t, "identity", env["KC_DB_URL_DATABASE"].Value)
	assert.Equal(t, "127.0.0.1", env["KC_HTTP_HOST"].Value, "nothing but the pod reaches it")
	assert.Equal(t, "local", env["KC_CACHE"].Value, "it joins no other")
	secretRef(t, env, "ADMIN_USERNAME", "zaentrum-keycloak-admin", "username")
	secretRef(t, env, "ADMIN_PASSWORD", "zaentrum-keycloak-admin", "password")
	secretRef(t, env, "FIRST_ADMIN_PASSWORD", "zaentrum-keycloak-admin", "realm-admin-password")
	secretRef(t, env, "MANAGER_SECRET", "zaentrum-keycloak", "client-secret")
	secretRef(t, env, "DEMO_USER_PASSWORD", "zaentrum-demo-user", "password")
	secretRef(t, env, "VERIFY_PASSWORD", VerifySecretName, "password")
	assert.Equal(t, envByName(verifyJob(t, z).Spec.Template.Spec.InitContainers[0])["VERIFY_EMAIL"].Value, env["VERIFY_EMAIL"].Value,
		"the address the self-test's account is made with")

	ext := base("zaentrum-beta")
	ext.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
	ext.Spec.Identity.Issuer = "https://sso.example.org/realms/x"
	p = pod(ext)
	assert.Empty(t, p.InitContainers)
	require.Len(t, p.Containers, 1)
	assert.Equal(t, RestoreContainer, p.Containers[0].Name, "an external provider is left alone")
}

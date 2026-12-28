package templates

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// realContainers, when set, has TestRC13AgainstARealProvider run: it starts the
// chart's own containers, the bundled Keycloak and Postgres among them, and for
// the self-check the whole platform (restoreplatform_real_test.go), with
// Docker. ci.yml sets it in its job restore-identity.
const realContainers = "ZAENTRUM_TEST_CONTAINERS"

// realInstall is one install of the platform: its containers and the chart's
// Jobs over them, each run with Docker as the chart renders it, with Secrets of
// its own.
type realInstall struct {
	t       *testing.T
	name    string
	secrets map[string]map[string]string
	claims  map[string]string // the volume of each claim the pods mount
	objs    []*unstructured.Unstructured
	out     *bytes.Buffer // what the Jobs and the identity provider printed
}

func docker(env []string, stdin string, args ...string) (string, int) {
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		return err.Error(), -1
	}
	return string(out), code
}

func mustDocker(t *testing.T, args ...string) string {
	t.Helper()
	out, code := docker(nil, "", args...)
	require.Zero(t, code, "docker %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(out)
}

func newRealInstall(t *testing.T, run, name string, claims map[string]string, out *bytes.Buffer, secrets map[string]map[string]string) *realInstall {
	t.Helper()
	i := &realInstall{t: t, name: run + "-" + name, secrets: secrets, claims: claims, out: out}
	mustDocker(t, "network", "create", i.name)
	t.Cleanup(func() { docker(nil, "", "network", "rm", i.name) })
	i.route()
	db := secrets["zaentrum-db"]
	mustDocker(t, "run", "-d", "--name", i.name+"-pg", "--network", i.name, "--network-alias", "postgres",
		"-e", "POSTGRES_USER="+db["user"], "-e", "POSTGRES_PASSWORD="+db["password"], "-e", "POSTGRES_DB=zaentrum", "postgres:16-alpine")
	t.Cleanup(func() { docker(nil, "", "rm", "-f", "-v", i.name+"-pg") })
	i.eventually(2*time.Minute, "the Postgres", func() bool {
		_, code := docker(nil, "", "exec", i.name+"-pg", "psql", "-h", "127.0.0.1", "-U", db["user"], "-d", "postgres", "-c", "SELECT 1")
		return code == 0
	})
	return i
}

func (i *realInstall) eventually(limit time.Duration, what string, ok func() bool) {
	i.t.Helper()
	for end := time.Now().Add(limit); !ok(); time.Sleep(2 * time.Second) {
		require.True(i.t, time.Now().Before(end), "%s of %s does not answer", what, i.name)
	}
}

// env is a rendered container's environment with the install's Secrets and the
// chart's ConfigMaps in it: the names for the command line, the values for
// docker's own environment, so that no value is an argument here either.
func (i *realInstall) env(c corev1.Container) (names, values []string) {
	i.t.Helper()
	set := map[string]string{}
	add := func(name, value string) {
		set[name] = value
		names = append(names, "-e", name)
		values = append(values, name+"="+value)
	}
	for _, e := range c.Env {
		switch from := e.ValueFrom; {
		case from == nil:
			// A value names the variables before it as $(NAME), as in a pod.
			v := e.Value
			for name, value := range set {
				v = strings.ReplaceAll(v, "$("+name+")", value)
			}
			add(e.Name, v)
		case from.SecretKeyRef != nil:
			v, ok := i.secrets[from.SecretKeyRef.Name][from.SecretKeyRef.Key]
			if ok {
				add(e.Name, v)
			} else {
				require.True(i.t, from.SecretKeyRef.Optional != nil && *from.SecretKeyRef.Optional, "%s has no value", e.Name)
			}
		case from.ConfigMapKeyRef != nil:
			cm := find(i.t, i.objs, "ConfigMap", from.ConfigMapKeyRef.Name)
			require.NotNil(i.t, cm, from.ConfigMapKeyRef.Name)
			v, _, _ := unstructured.NestedString(cm.Object, "data", from.ConfigMapKeyRef.Key)
			add(e.Name, v)
		}
	}
	add("TERMINATION_LOG", "/term/log")
	return append(names, "-e", "TERMINATION_LOG"), values
}

// run runs one container of a pod to its end, as the pod's and its own
// security settings and memory limit have it. It returns the exit code and the
// termination message.
func (i *realInstall) run(pod corev1.PodSpec, name string) (int, string) {
	i.t.Helper()
	var c corev1.Container
	for _, cc := range append(append([]corev1.Container{}, pod.InitContainers...), pod.Containers...) {
		if cc.Name == name {
			c = cc
		}
	}
	require.Equal(i.t, name, c.Name, "the pod has the container")
	term, err := os.MkdirTemp(i.t.TempDir(), "term")
	require.NoError(i.t, err)
	require.NoError(i.t, os.Chmod(term, 0o777))
	names, values := i.env(c)
	user, limit := fmt.Sprint(*pod.SecurityContext.RunAsUser), c.Resources.Limits.Memory().Value()
	// No swap, as a node has none: with --memory alone Docker gives as much
	// swap again, and hides a limit that is too low.
	args := []string{"run", "--rm", "--name", i.name + "-" + name, "--network", i.name, "--user", user, "--group-add", user,
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", fmt.Sprint(limit), "--memory-swap", fmt.Sprint(limit),
		"-v", term + ":/term"}
	if ro := c.SecurityContext.ReadOnlyRootFilesystem; ro != nil && *ro {
		args = append(args, "--read-only")
	}
	for _, m := range c.VolumeMounts {
		switch m.Name {
		case "tmp":
			args = append(args, "--tmpfs", m.MountPath+":rw,exec,mode=1777,size=64m")
		case "backups":
			mount := i.claims["backups"] + ":" + m.MountPath
			if m.ReadOnly {
				mount += ":ro"
			}
			args = append(args, "-v", mount)
		}
	}
	for _, a := range pod.HostAliases {
		for _, host := range a.Hostnames {
			args = append(args, "--add-host", host+":"+a.IP)
		}
	}
	// The doctor is told to write its report where the kubelet reads a
	// container's last words from: the same file.
	if name == VerifyCheckContainer {
		log := filepath.Join(term, "log")
		require.NoError(i.t, os.WriteFile(log, nil, 0o666))
		require.NoError(i.t, os.Chmod(log, 0o666))
		args = append(args, "-v", log+":/dev/termination-log")
	}
	args = append(args, names...)
	switch {
	case name == IdentityContainer:
		args = append(args, "--entrypoint", c.Command[0], c.Image, "-c", memoryMeasured, name, c.Args[0])
	case len(c.Command) == 0:
		args = append(append(args, c.Image), c.Args...)
	default:
		args = append(append(append(args, "--entrypoint", c.Command[0], c.Image), c.Command[1:]...), c.Args...)
	}
	started := time.Now()
	out, code := docker(values, "", args...)
	i.out.WriteString(out)
	raw, _ := os.ReadFile(filepath.Join(term, "log"))
	i.out.Write(raw)
	i.t.Logf("%s: %s ended with %d after %s: %s", i.name, name, code, time.Since(started).Round(time.Second), raw)
	if code != 0 {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		i.t.Logf("its last lines:\n%s", strings.Join(lines[max(0, len(lines)-12):], "\n"))
	}
	if mem, err := os.ReadFile(filepath.Join(term, "memory")); err == nil {
		var anon, peak, killed int64
		_, err := fmt.Sscanf(strings.Join(strings.Fields(string(mem)), " "), "%d %d oom_kill %d", &anon, &peak, &killed)
		require.NoError(i.t, err, string(mem))
		i.t.Logf("%s: %s held at most %d MiB, %d MiB with the page cache, of %d MiB", i.name, name, anon>>20, peak>>20, limit>>20)
		assert.Zero(i.t, killed, "a process of %s was killed for want of memory", name)
		assert.Less(i.t, anon, limit*2/3, "%s keeps a third of its limit free, for a set larger than this one", name)
	}
	return code, string(raw)
}

// memoryMeasured runs the script it is given as the container would, and keeps the
// most memory its processes held at once (the cgroup's anon, which nothing can
// reclaim), the cgroup's own peak, page cache and all, and how many of them
// were killed for want of memory.
const memoryMeasured = `bash -c "$1" &
child=$!
peak=0
while kill -0 "$child" 2>/dev/null; do
	while read -r name value; do
		if [ "$name" = anon ]; then
			[ "$value" -le "$peak" ] || peak=$value
			break
		fi
	done </sys/fs/cgroup/memory.stat
	sleep 0.1
done
code=0
wait "$child" || code=$?
{ echo "$peak"; cat /sys/fs/cgroup/memory.peak; grep '^oom_kill ' /sys/fs/cgroup/memory.events; } >/term/memory
exit "$code"`

// sql asks the install's Postgres something of the provider's database.
func (i *realInstall) sql(query string) string {
	i.t.Helper()
	return mustDocker(i.t, "exec", i.name+"-pg", "psql", "-U", i.secrets["zaentrum-db"]["user"], "-d", "keycloak", "-tA", "-v", "ON_ERROR_STOP=1", "-c", query)
}

// killRecovered kills the second step as soon as its recovery has made its
// admin, and sends that admin's name, or nothing when none came.
func (i *realInstall) killRecovered(name chan<- string) {
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		out, code := docker(nil, "", "exec", i.name+"-pg", "psql", "-U", i.secrets["zaentrum-db"]["user"], "-d", "keycloak", "-tA",
			"-c", "SELECT username FROM user_entity WHERE username LIKE 'zaentrum-restore-%'")
		if made := strings.TrimSpace(out); code == 0 && made != "" {
			docker(nil, "", "kill", i.name+"-"+IdentityContainer) // a Job's container, not a pod's
			name <- made
			return
		}
	}
	name <- ""
}

// job is a rendered Job's pod.
func (i *realInstall) job(u *unstructured.Unstructured) corev1.PodSpec {
	i.t.Helper()
	require.NotNil(i.t, u)
	var job batchv1.Job
	require.NoError(i.t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &job))
	return job.Spec.Template.Spec
}

func (i *realInstall) realmJob() (int, string) {
	return i.run(i.job(find(i.t, i.objs, "Job", RealmJobName)), RealmContainer)
}

func (i *realInstall) verifyAccount() (int, string) {
	return i.run(i.job(find(i.t, i.objs, "Job", VerifyJobName)), VerifyAccountContainer)
}

// restoreJob is the pod of the restore of set.
func (i *realInstall) restoreJob(set string) corev1.PodSpec {
	i.t.Helper()
	v := NewValues(base("zaentrum"))
	v.RestoreDump = set
	objs, err := Render(v)
	require.NoError(i.t, err)
	_, hooks := SplitHooks(objs)
	return i.job(RestoreJob(hooks))
}

// keycloak starts the platform's Keycloak and waits until it is ready.
func (i *realInstall) keycloak() {
	i.t.Helper()
	i.start("keycloak")
	i.ready("keycloak")
}

func (i *realInstall) stopKeycloak() {
	i.t.Helper()
	i.out.WriteString(mustDocker(i.t, "logs", i.name+"-keycloak"))
	mustDocker(i.t, "stop", i.name+"-keycloak")
	mustDocker(i.t, "rm", "-v", i.name+"-keycloak")
	// Its pod's empty volume goes with it.
	mustDocker(i.t, "volume", "rm", i.name+"-keycloak-themes")
}

// kcadm runs the admin CLI in the running Keycloak.
func (i *realInstall) kcadm(env []string, stdin string, args ...string) (string, int) {
	names := []string{"exec", "-i", "-e", "HOME=/tmp"}
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		names = append(names, "-e", name)
	}
	return docker(env, stdin, append(append(names, i.name+"-keycloak", "/opt/keycloak/bin/kcadm.sh"), args...)...)
}

// signIn signs an account in and returns what kcadm says where it cannot.
func (i *realInstall) signIn(realm, user, password string) string {
	out, code := i.kcadm([]string{"KC_CLI_PASSWORD=" + password}, "", "config", "credentials", "--server", "http://127.0.0.1:8080/auth",
		"--realm", realm, "--user", user, "--client", "admin-cli", "--config", "/tmp/"+realm+"-"+user)
	if code == 0 {
		return ""
	}
	return out
}

// clientSignsIn says whether the client zaentrum-manager signs in with secret.
func (i *realInstall) clientSignsIn(secret string) bool {
	_, code := i.kcadm(nil, "", "config", "credentials", "--server", "http://127.0.0.1:8080/auth", "--realm", "zaentrum",
		"--client", "zaentrum-manager", "--secret", secret, "--config", "/tmp/manager")
	return code == 0
}

// admin runs the admin CLI signed in as the provider's own admin.
func (i *realInstall) admin(stdin string, args ...string) string {
	i.t.Helper()
	out, code := i.kcadm(nil, stdin, append(args, "--config", "/tmp/master-"+i.secrets["zaentrum-keycloak-admin"]["username"])...)
	require.Zero(i.t, code, "%s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(out)
}

func realSecrets(of string) map[string]map[string]string {
	// Stream tokens are signed with 32 bytes, in base64.
	signing := sha256.Sum256([]byte("stream-signing-key-of-" + of))
	return map[string]map[string]string{
		"zaentrum-stream-signing": {"key": base64.StdEncoding.EncodeToString(signing[:])},
		"zaentrum-db":             {"user": "zaentrum", "password": "db-password-of-" + of},
		"zaentrum-keycloak":       {"client-secret": "manager-secret-of-" + of},
		"zaentrum-keycloak-admin": {"username": "admin", "password": `Admin"password\of-` + of, "realm-admin-password": "First-password-of-" + of},
		"zaentrum-demo-user":      {"password": "Demo-password-of-" + of},
		"zaentrum-people":         {"client-secret": "people-secret-of-" + of, "deletion-token": "deletion-token-of-" + of},
		"zaentrum-verify":         {"username": "zaentrum-verify", "password": "Verify-password-of-" + of},
	}
}

// with is the Secrets with one key changed.
func with(secrets map[string]map[string]string, secret string, values map[string]string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for name, data := range secrets {
		out[name] = map[string]string{}
		for k, v := range data {
			out[name][k] = v
		}
	}
	for k, v := range values {
		out[secret][k] = v
	}
	return out
}

// holdsDumps runs the backup over a claim with more dumps than the one the test
// restores, in the image's own shell and with its own tools: which it removes
// and which it holds back, around a restore that failed.
func (i *realInstall) holdsDumps(backups string) {
	i.t.Helper()
	inVolume := func(script string) string {
		i.t.Helper()
		return mustDocker(i.t, "run", "--rm", "-v", backups+":/backups", "-w", "/backups", "postgres:16-alpine", "sh", "-ec", script)
	}
	var after, before []string
	plant := ""
	add := func(name, backupJSON string) string {
		plant += "mkdir " + name + "; printf '%s' '" + backupJSON + "' > " + name + "/backup.json; "
		return name
	}
	for d := 1; d <= 3; d++ {
		after = append(after, add(ago(time.Duration(d)*day), madeBy(thisUID, "v0.5.0")))
		before = append(before, add(ago(time.Duration(d+3)*day), madeBy(thisUID, "v0.5.0")))
	}
	theirs := add(ago(8*day), madeBy(otherUID, "v0.5.0"))
	locked := add(ago(9*day), madeBy(thisUID, "v0.5.0"))
	inVolume(plant + "chown -R 65532:65532 2*; chown 0:0 " + locked + "/backup.json; chmod 600 " + locked + "/backup.json")

	run := func(key string) prunedSummary {
		i.t.Helper()
		pod := backupCron(i.t, i.objs).Spec.JobTemplate.Spec.Template.Spec
		c := &pod.Containers[0]
		var env []corev1.EnvVar
		for _, e := range c.Env {
			if e.Name != "RETENTION" && e.Name != "PLATFORM_UID" {
				env = append(env, e)
			}
		}
		c.Env = append(env, corev1.EnvVar{Name: "RETENTION", Value: "2"}, corev1.EnvVar{Name: "PLATFORM_UID", Value: thisUID},
			corev1.EnvVar{Name: key, Value: time.Now().Add(-84 * time.Hour).UTC().Format(time.RFC3339)})
		// A dump is named by its second, and a backup refuses a name that is
		// there: the second of the newest one has to be over.
		names := strings.Fields(inVolume("ls"))
		newest, err := time.Parse("2006-01-02T15-04-05Z", slices.Max(names))
		require.NoError(i.t, err)
		time.Sleep(time.Until(newest.Add(time.Second)))
		code, message := i.run(pod, BackupContainer)
		require.Zero(i.t, code, message)
		var s prunedSummary
		require.NoError(i.t, json.Unmarshal([]byte(message), &s), message)
		assert.ElementsMatch(i.t, strings.Fields(inVolume("ls")), s.Kept)
		return s
	}
	s := run("KEEP_BEFORE")
	assert.Subset(i.t, s.Kept, append([]string{s.Dump, theirs, locked, after[0], after[1]}, before...))
	assert.NotContains(i.t, s.Kept, after[2])
	assert.Contains(i.t, s.Held, [2]string{locked, "UnknownMaker"})
	assert.Contains(i.t, s.Held, [2]string{before[2], "BeforeFailedRestore"})
	s = run("KEEP_LAST_BEFORE")
	assert.Subset(i.t, s.Kept, []string{s.Dump, theirs, locked, after[0], after[1], before[0], before[1]})
	assert.NotContains(i.t, s.Kept, before[2])
}

// R.C13, against the real provider and the real Postgres: one install's set,
// made by the chart's backup Job, is restored into another with other Secrets
// by the chart's restore Job. Without the Job's second step the other
// install's jobs are locked out; with it every one of its Secrets works, the
// first install's do not, the realm Job and the whole self-check pass, and
// people sign in with the password they had. It is what ADR-0020 asks to be
// proven first.
func TestRC13AgainstARealProvider(t *testing.T) {
	if os.Getenv(realContainers) == "" {
		t.Skip("starts the chart's containers with Docker; set " + realContainers + "=1 to run it")
	}
	run := fmt.Sprintf("rc13-%d", os.Getpid())
	backups := run + "-backups"
	mustDocker(t, "volume", "create", backups)
	t.Cleanup(func() { docker(nil, "", "volume", "rm", backups) })
	mustDocker(t, "run", "--rm", "-v", backups+":/backups", "postgres:16-alpine", "chown", "65532:65532", "/backups")
	// The library's files stay with their storage (ADR-0020): the second
	// install is given the first's volume.
	claims := map[string]string{"backups": backups, "media": volume(t, run+"-media")}
	var out bytes.Buffer
	old, now := realSecrets("the-old"), realSecrets("the-new")

	// The first install, its people, its catalog, and its set.
	a := newRealInstall(t, run, "a", claims, &out, old)
	for _, db := range []string{"chino", "katalog", "keycloak", "portal"} {
		mustDocker(t, "exec", a.name+"-pg", "createdb", "-U", "zaentrum", db)
	}
	a.platform()
	// The import's passwords are older than the provider's own admin, which is
	// made after it: what is newer, somebody chose.
	assert.Equal(t, "2|t|t", a.sql(`SELECT count(*), bool_and(c.created_date <= m.start), bool_and(c.created_date > m.start - 60000)
		FROM credential c JOIN user_entity u ON u.id = c.user_id JOIN realm r ON r.id = u.realm_id,
		(SELECT min(u.created_timestamp) AS start FROM user_entity u JOIN realm r ON r.id = u.realm_id WHERE r.name = 'master') m
		WHERE r.name = 'zaentrum' AND u.username IN ('admin', 'demo')`))
	code, _ := a.realmJob()
	require.Zero(t, code)
	a.catalogOf()
	// chino-stream keeps the list of packaged titles for a minute: it asks
	// anew as it starts.
	mustDocker(t, "restart", a.name+"-chino-stream")
	a.ready("chino-stream")
	// The self-check passes where the set is made.
	a.selfCheck()
	require.Empty(t, a.signIn("master", "admin", old["zaentrum-keycloak-admin"]["password"]))
	for _, p := range []struct{ realm, name string }{{"zaentrum", "alice"}, {"master", "nora"}} {
		a.admin(`{"username":"`+p.name+`","enabled":true,"email":"`+p.name+`@example.org","firstName":"A","lastName":"Person"}`,
			"create", "users", "-r", p.realm, "-f", "-")
		a.admin("", "set-password", "-r", p.realm, "--username", p.name, "--new-password", "A-persons-own-1")
	}
	a.admin("", "add-roles", "-r", "master", "--uusername", "nora", "--rolename", "admin")
	code, _ = a.run(backupCron(t, a.objs).Spec.JobTemplate.Spec.Template.Spec, BackupContainer)
	require.Zero(t, code)
	set := mustDocker(t, "run", "--rm", "-v", backups+":/backups", "postgres:16-alpine", "ls", "/backups")
	a.holdsDumps(backups)
	a.stop()

	// The set in another install, without the second step.
	b := newRealInstall(t, run, "b", claims, &out, now)
	pod := b.restoreJob(set)
	code, message := b.run(pod, RestoreContainer)
	require.Zero(t, code, message)
	b.keycloak()
	assert.Contains(t, b.signIn("master", "admin", now["zaentrum-keycloak-admin"]["password"]), "Invalid user credentials",
		"the set's admin has the first install's password")
	assert.False(t, b.clientSignsIn(now["zaentrum-keycloak"]["client-secret"]))
	code, message = b.realmJob()
	assert.Equal(t, 1, code, "the operator's jobs are locked out")
	assert.Contains(t, message, "cannot sign in to the Keycloak admin API")
	code, message = b.verifyAccount()
	assert.Equal(t, 1, code, "and so is the self-check, at its first step")
	assert.Contains(t, message, "cannot sign in to the Keycloak admin API")
	b.stopKeycloak()

	// The second step, over a password policy the set has and this install's
	// passwords do not meet, and without a Secret of the demo user: the rest is
	// done, and what keeps the set's password is said.
	policy := b.sql("SELECT password_policy FROM realm WHERE name = 'zaentrum'")
	b.sql("UPDATE realm SET password_policy = 'length(60)' WHERE name = 'zaentrum'")
	b.secrets = with(now, "zaentrum-demo-user", nil)
	delete(b.secrets, "zaentrum-demo-user")
	code, message = b.run(pod, IdentityContainer)
	require.Zero(t, code, message)
	const refused = ", which keeps the password of the set: the realm's password policy refuses this install's: " +
		"Invalid password: minimum length 60. [invalidPasswordMinLengthMessage]"
	assert.Equal(t, "the identity provider is in step: set the password of the realm master's admin admin, set the secret of zaentrum-manager; "+
		"left as the set has it: zaentrum-verify"+refused+"; demo, which keeps the password of the set: Secret zaentrum-demo-user holds none here; "+
		"admin"+refused, message)
	b.sql("UPDATE realm SET password_policy = '" + policy + "' WHERE name = 'zaentrum'")
	b.secrets = now

	// Then as every set, and once more: it changes nothing then.
	code, message = b.run(pod, IdentityContainer)
	require.Zero(t, code, message)
	assert.Equal(t, "the identity provider is in step: set the password of zaentrum-verify, set the password of demo, set the password of admin", message)
	code, message = b.run(pod, IdentityContainer)
	require.Zero(t, code, message)
	assert.Equal(t, "the identity provider is in step", message)

	// A person's account of the name this install's Secret has is not taken.
	b.secrets = with(now, "zaentrum-keycloak-admin", map[string]string{"username": "nora"})
	code, message = b.run(pod, IdentityContainer)
	assert.Equal(t, 1, code)
	assert.Equal(t, "the realm master of the set holds an account nora that is not marked as the provider's own admin, and it was left as it is: "+
		"name another username in Secret zaentrum-keycloak-admin", message)
	// One the set lacks is made, and is the provider's own from then on.
	b.secrets = with(now, "zaentrum-keycloak-admin", map[string]string{"username": "ops"})
	code, message = b.run(pod, IdentityContainer)
	require.Zero(t, code, message)
	const kept = "; left as the set has it: the realm master's admin admin, which keeps the password of the set"
	assert.Equal(t, "the identity provider is in step: made the realm master's admin ops"+kept, message)
	b.secrets = with(now, "zaentrum-keycloak-admin", map[string]string{"username": "ops", "password": "Another-password-1"})
	code, message = b.run(pod, IdentityContainer)
	require.Zero(t, code, message)
	assert.Equal(t, "the identity provider is in step: set the password of the realm master's admin ops"+kept, message)
	// A step that is killed says nothing, and leaves its admin.
	b.secrets = now
	left := make(chan string, 1)
	go b.killRecovered(left)
	code, message = b.run(pod, IdentityContainer)
	recovered := <-left
	require.Regexp(t, "^zaentrum-restore-[0-9a-f]{16}$", recovered)
	assert.Equal(t, 137, code)
	assert.Empty(t, message)
	require.Equal(t, recovered, b.sql("SELECT username FROM user_entity WHERE username LIKE 'zaentrum-restore-%'"))

	// The platform starts again, every part over what was restored, and its
	// jobs run as after every restore: the realm Job, then the self-check.
	b.platform()
	code, message = b.realmJob()
	require.Zero(t, code, message)
	assert.Contains(t, message, "zaentrum-people: set its secret")
	assert.Contains(t, message, "removed the temporary admins a restore left: "+recovered)
	b.selfCheck()
	for _, c := range []struct{ realm, account, secret, key string }{
		{"master", "admin", "zaentrum-keycloak-admin", "password"},
		{"zaentrum", "zaentrum-verify", "zaentrum-verify", "password"},
		{"zaentrum", "demo", "zaentrum-demo-user", "password"},
	} {
		assert.Empty(t, b.signIn(c.realm, c.account, now[c.secret][c.key]), "%s has this install's password", c.account)
		assert.Contains(t, b.signIn(c.realm, c.account, old[c.secret][c.key]), "Invalid user credentials", "%s: the first install's is refused", c.account)
	}
	assert.True(t, b.clientSignsIn(now["zaentrum-keycloak"]["client-secret"]))
	assert.False(t, b.clientSignsIn(old["zaentrum-keycloak"]["client-secret"]))
	assert.Contains(t, b.signIn("zaentrum", "admin", now["zaentrum-keycloak-admin"]["realm-admin-password"]), "Account is not fully set up",
		"the one-time password is this install's, and is asked to be changed")
	assert.Empty(t, b.signIn("zaentrum", "alice", "A-persons-own-1"), "a person keeps their password")
	assert.Empty(t, b.signIn("master", "nora", "A-persons-own-1"), "and so does an admin of the realm master")
	require.Empty(t, b.signIn("master", "admin", now["zaentrum-keycloak-admin"]["password"]))
	names := strings.Fields(b.admin("", "get", "users", "-r", "master", "--fields", "username", "--format", "csv", "--noquotes"))
	sort.Strings(names)
	assert.Equal(t, []string{"admin", "nora", "ops"}, names, "nothing the recovery made is left")

	// The provider keeps its mark over an edit, so an admin who gave its own
	// admin an address is still told from a person's account.
	id := b.admin("", "get", "users", "-r", "master", "-q", "username=admin", "-q", "exact=true", "--fields", "id", "--format", "csv", "--noquotes")
	marked := func() bool {
		return strings.Contains(b.admin("", "get", "users", "-r", "master", "-q", "username=admin", "-q", "exact=true"), "is_temporary_admin")
	}
	assert.True(t, marked(), "after the step")
	b.admin("", "update", "users/"+id, "-r", "master", "-s", "enabled=true")
	assert.True(t, marked(), "after a merge that sets a field")
	b.admin("", "update", "users/"+id, "-r", "master", "-b", `{"username":"admin","enabled":true,"email":"ada@example.org"}`)
	assert.True(t, marked(), "after a write that leaves the attributes out")
	b.stopKeycloak()

	// out holds what the Jobs run here printed and left as their message, and
	// the identity provider's log; not the other services' logs.
	const where = " is in no log or message of a Job, nor in the identity provider's log (the other services' logs are not read)"
	for _, secrets := range []map[string]map[string]string{old, now} {
		for name, data := range secrets {
			for key, v := range data {
				if key != "user" && key != "username" {
					assert.NotContains(t, out.String(), v, "%s of Secret %s"+where, key, name)
				}
			}
		}
	}
	assert.NotContains(t, out.String(), "Another-password-1", "the password set here"+where)
}

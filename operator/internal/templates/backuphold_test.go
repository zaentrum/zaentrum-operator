package templates

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Which dumps a backup's run removes and which it holds back
// (files/postgres-backup.sh), run over a claim of the test's own.

const (
	thisUID  = "6b2f0c1e-0000-4000-8000-000000000001" // aRecord's
	otherUID = "0d9c4a7e-0000-4000-8000-000000000002"
)

// ago is the name of a dump made that long ago.
func ago(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02T15-04-05Z") }

const day = 24 * time.Hour

// dumpOn puts a dump on the claim, with backup.json where it is not "".
func (e *pgEnv) dumpOn(name, backupJSON string) string {
	e.t.Helper()
	require.NoError(e.t, os.Mkdir(filepath.Join(e.claim, name), 0o700))
	if backupJSON != "" {
		require.NoError(e.t, os.WriteFile(filepath.Join(e.claim, name, "backup.json"), []byte(backupJSON), 0o600))
	}
	return name
}

// madeBy is a backup.json's beginning: the platform that made the dump, with
// its uid and the version that ran.
func madeBy(uid, version string) string {
	return `{"platform":{"name":"zaentrum","uid":"` + uid + `","version":"` + version + `"},"v":1,"databases":{}}`
}

// onClaim are the dumps the claim holds, newest first.
func (e *pgEnv) onClaim() []string {
	e.t.Helper()
	entries, err := os.ReadDir(e.claim)
	require.NoError(e.t, err)
	var out []string
	for _, d := range entries {
		out = append(out, d.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}

type prunedSummary struct {
	Dump  string      `json:"dump"`
	Kept  []string    `json:"kept"`
	Holds int         `json:"holds"`
	Held  [][2]string `json:"held"`
}

// pruneRun runs a backup under the operator, keeping retention of its dumps,
// with env beside, and gives its summary.
func (e *pgEnv) pruneRun(retention string, env map[string]string) prunedSummary {
	e.t.Helper()
	all := map[string]string{"RETENTION": retention, "RECORD_DIR": e.record, "PLATFORM_UID": thisUID}
	for k, v := range env {
		all[k] = v
	}
	require.Equal(e.t, 0, e.run("postgres-backup.sh", all), "the backup ends well: %s", e.stderr)
	var s prunedSummary
	require.NoError(e.t, json.Unmarshal([]byte(e.termination), &s), e.termination)
	return s
}

// The dumps another platform made, and those nothing says who made, are never
// removed, and take no place among the newest the platform keeps of its own.
func TestTheBackupKeepsWhatAnotherPlatformMade(t *testing.T) {
	e := newPgEnv(t)
	e.writeRecord(aRecord)
	theirs := e.dumpOn(ago(1*time.Hour), madeBy(otherUID, "v0.5.0"))
	theirsOld := e.dumpOn(ago(90*day), madeBy(otherUID, "v0.4.0"))
	bare := e.dumpOn(ago(2*time.Hour), "")
	garbled := e.dumpOn(ago(3*time.Hour), "not JSON")
	noUID := e.dumpOn(ago(4*time.Hour), `{"platform":{"name":"zaentrum","version":"v0.5.0"},"resource":{"uid":"`+thisUID+`"}}`)
	ours := e.dumpOn(ago(5*time.Hour), madeBy(thisUID, "v0.5.0"))
	oldest := e.dumpOn(ago(6*time.Hour), madeBy(thisUID, "v0.5.0"))

	s := e.pruneRun("2", nil)
	assert.Equal(t, []string{s.Dump, theirs, bare, garbled, noUID, ours, theirsOld}, e.onClaim())
	assert.Equal(t, e.onClaim(), s.Kept)
	assert.Equal(t, [][2]string{{theirs, "OtherInstallation"}, {bare, "UnknownMaker"}, {garbled, "UnknownMaker"},
		{noUID, "UnknownMaker"}, {theirsOld, "OtherInstallation"}}, s.Held)
	assert.Equal(t, 5, s.Holds)
	assert.Contains(t, e.stdout, "postgres-backup: removed "+oldest+", older than the newest 2\n")
	assert.Contains(t, e.stdout, "postgres-backup: "+theirs+" is held back: OtherInstallation\n")
}

// The platform's newest dump before each change of the version that runs, an
// update or its undoing, stays for 30 days.
func TestTheBackupKeepsTheDumpBeforeAChangeOfVersion(t *testing.T) {
	t.Run("an update", func(t *testing.T) {
		e := newPgEnv(t)
		e.writeRecord(aRecord) // v0.5.0
		before := e.dumpOn(ago(3*day), madeBy(thisUID, "v0.4.0"))
		e.dumpOn(ago(4*day), madeBy(thisUID, "v0.4.0"))
		e.dumpOn(ago(5*day), madeBy(thisUID, "v0.4.0"))
		s := e.pruneRun("1", nil)
		assert.Equal(t, []string{s.Dump, before}, e.onClaim())
		assert.Equal(t, [][2]string{{before, "BeforeVersionChange"}}, s.Held)
	})

	t.Run("an update undone keeps the dump made before it", func(t *testing.T) {
		e := newPgEnv(t)
		e.writeRecord(aRecord) // v0.5.0 runs again
		undo := e.dumpOn(ago(1*day), madeBy(thisUID, "v0.6.0"))
		e.dumpOn(ago(2*day), madeBy(thisUID, "v0.6.0"))
		before := e.dumpOn(ago(6*day), madeBy(thisUID, "v0.5.0"))
		e.dumpOn(ago(7*day), madeBy(thisUID, "v0.5.0"))
		s := e.pruneRun("1", nil)
		assert.Equal(t, []string{s.Dump, undo, before}, e.onClaim())
		assert.Equal(t, [][2]string{{undo, "BeforeVersionChange"}, {before, "BeforeVersionChange"}}, s.Held)
	})

	t.Run("for 30 days", func(t *testing.T) {
		e := newPgEnv(t)
		e.writeRecord(aRecord)
		within := e.dumpOn(ago(30*day-time.Hour), madeBy(thisUID, "v0.4.0"))
		past := e.dumpOn(ago(30*day+time.Hour), madeBy(thisUID, "v0.3.0"))
		s := e.pruneRun("1", nil)
		assert.Equal(t, []string{s.Dump, within}, e.onClaim(), "%s is past its 30 days", past)
	})

	t.Run("one within the newest counts as one of them", func(t *testing.T) {
		e := newPgEnv(t)
		e.writeRecord(aRecord)
		before := e.dumpOn(ago(1*day), madeBy(thisUID, "v0.4.0"))
		e.dumpOn(ago(2*day), madeBy(thisUID, "v0.4.0"))
		s := e.pruneRun("2", nil)
		assert.Equal(t, []string{s.Dump, before}, e.onClaim())
	})

	t.Run("another platform's, and one that names no version, make no change of version", func(t *testing.T) {
		e := newPgEnv(t)
		e.writeRecord(aRecord)
		theirs := e.dumpOn(ago(1*day), madeBy(otherUID, "v0.1.0"))
		e.dumpOn(ago(2*day), madeBy(thisUID, ""))
		e.dumpOn(ago(3*day), madeBy(thisUID, "v0.5.0"))
		s := e.pruneRun("1", nil)
		assert.Equal(t, []string{s.Dump, theirs}, e.onClaim())
		assert.Equal(t, 1, s.Holds)
	})
}

func TestTheBackupRemovesNothingAfterAFailedRestore(t *testing.T) {
	e := newPgEnv(t)
	e.writeRecord(aRecord)
	one := e.dumpOn(ago(1*day), madeBy(thisUID, "v0.5.0"))
	two := e.dumpOn(ago(2*day), madeBy(thisUID, "v0.5.0"))
	s := e.pruneRun("1", map[string]string{"KEEP_ALL": "true"})
	assert.Equal(t, []string{s.Dump, one, two}, e.onClaim())
	assert.Zero(t, s.Holds)
	assert.NotContains(t, e.stdout, "removed")

	// A dump that cannot be written, as on a full claim: nothing makes room,
	// and the reason says what is free. The run's own dump goes first, so that
	// a run within the same second does not find its name taken.
	require.NoError(t, os.RemoveAll(filepath.Join(e.claim, s.Dump)))
	for keep, note := range map[string]bool{"true": true, "": false} {
		assert.Equal(t, 1, e.run("postgres-backup.sh", map[string]string{"RETENTION": "1", "DATABASES": "no/where",
			"PLATFORM_UID": thisUID, "KEEP_ALL": keep}))
		if note {
			assert.Regexp(t, `^cannot dump the database no/where; no dump is removed since a restore failed, and [0-9]+ bytes are free on the claim$`, e.termination)
		} else {
			assert.Equal(t, "cannot dump the database no/where", e.termination)
		}
		assert.Equal(t, []string{one, two}, e.onClaim(), "nothing was removed")
	}

	s = e.pruneRun("1", nil)
	assert.Equal(t, []string{s.Dump}, e.onClaim(), "without the hold they go")
	assert.NotContains(t, e.termination, "held", "nothing to say of dumps held back")
}

// Plain Helm has no uid: the dumps without backup.json are its own, as it makes
// them, and one with a backup.json is held back.
func TestTheBackupUnderPlainHelmKeepsWhatAnOperatorMade(t *testing.T) {
	e := newPgEnv(t)
	recorded := e.dumpOn(ago(1*day), madeBy(thisUID, "v0.5.0"))
	e.dumpOn(ago(2*day), "")
	s := e.pruneRun("1", map[string]string{"PLATFORM_UID": ""})
	assert.Equal(t, []string{s.Dump, recorded}, e.onClaim())
	assert.Equal(t, [][2]string{{recorded, "UnknownMaker"}}, s.Held)
}

// The first 25 dumps held back are named, and all are counted.
func TestTheBackupNamesTheFirstDumpsItHoldsBack(t *testing.T) {
	e := newPgEnv(t)
	for i := range 30 {
		e.dumpOn(ago(time.Duration(i+1)*time.Hour), "")
	}
	s := e.pruneRun("1", nil)
	assert.Equal(t, 30, s.Holds-1, "the run's own, made without a record, is one too")
	assert.Len(t, s.Held, 25)
	assert.Less(t, len(e.termination), 4096, "what the kubelet keeps of a termination message")
}

// A dump's age is reckoned from its name by the script itself: the same as
// Go's, over months, years and leap days.
func TestTheBackupReadsWhenADumpBeganFromItsName(t *testing.T) {
	script, err := os.ReadFile("../../platform/chart/files/postgres-backup.sh")
	require.NoError(t, err)
	_, rest, found := strings.Cut(string(script), "\nbegan() {\n")
	require.True(t, found)
	body, _, found := strings.Cut(rest, "\n}\n")
	require.True(t, found)
	for _, name := range []string{"1970-01-01T00-00-00Z", "2000-02-29T23-59-59Z", "2026-01-01T00-00-00Z", "2026-02-28T12-30-45Z",
		"2026-03-01T00-00-00Z", "2026-09-08T08-09-09Z", "2026-12-31T23-59-59Z", "2028-02-29T00-00-01Z", "2100-03-01T00-00-00Z"} {
		at, err := time.Parse("2006-01-02T15-04-05Z", name)
		require.NoError(t, err)
		out, err := exec.Command("bash", "-c", "began() {\n"+body+"\n}\nbegan \"$1\"", "began", name).CombinedOutput()
		require.NoError(t, err, "%s: %s", name, out)
		assert.Equal(t, at.Unix(), mustInt(t, string(out)), name)
	}
}

func mustInt(t *testing.T, s string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, json.Unmarshal([]byte(s), &n), s)
	return n
}

// The CronJob tells the run whose platform it is, under the operator, and to
// remove nothing while the operator says so.
func TestTheBackupCronJobNamesThePlatformAndTheHold(t *testing.T) {
	env := func(v Values) map[string]string {
		t.Helper()
		objs, err := Render(v)
		require.NoError(t, err)
		platform, _ := SplitHooks(objs)
		cron := find(t, platform, "CronJob", BackupCronJobName)
		require.NotNil(t, cron)
		containers, _, _ := unstructured.NestedSlice(cron.Object, "spec", "jobTemplate", "spec", "template", "spec", "containers")
		require.Len(t, containers, 1)
		list, _, _ := unstructured.NestedSlice(containers[0].(map[string]interface{}), "env")
		out := map[string]string{}
		for _, item := range list {
			m := item.(map[string]interface{})
			value, _ := m["value"].(string)
			out[m["name"].(string)] = value
		}
		return out
	}

	z := measured()
	require.NotEmpty(t, z.UID)
	v := NewValues(z)
	got := env(v)
	assert.Equal(t, string(z.UID), got["PLATFORM_UID"])
	assert.NotContains(t, got, "KEEP_ALL")
	v.BackupKeepAll = true
	assert.Equal(t, "true", env(v)["KEEP_ALL"])

	z.UID = ""
	assert.NotContains(t, env(NewValues(z)), "PLATFORM_UID", "plain Helm has none")
}

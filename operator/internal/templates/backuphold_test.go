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
	Keeps int         `json:"keeps"`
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

// The dumps made before a restore that failed are held, and take no place among
// the newest; those made after it are pruned as ever. Another's stays another's.
func TestTheBackupHoldsWhatWasMadeBeforeAFailedRestore(t *testing.T) {
	failed := time.Now().Add(-60 * time.Hour).UTC().Format(time.RFC3339)
	claim := func(t *testing.T) (e *pgEnv, after, before []string, theirs string) {
		e = newPgEnv(t)
		e.writeRecord(aRecord)
		for _, d := range []time.Duration{1 * day, 2 * day} {
			after = append(after, e.dumpOn(ago(d), madeBy(thisUID, "v0.5.0")))
		}
		for _, d := range []time.Duration{3 * day, 4 * day, 5 * day} {
			before = append(before, e.dumpOn(ago(d), madeBy(thisUID, "v0.5.0")))
		}
		theirs = e.dumpOn(ago(6*day), madeBy(otherUID, "v0.5.0"))
		return
	}
	held := func(names ...string) (out [][2]string) {
		for _, n := range names {
			out = append(out, [2]string{n, "BeforeFailedRestore"})
		}
		return
	}

	t.Run("all of them", func(t *testing.T) {
		e, after, before, theirs := claim(t)
		s := e.pruneRun("2", map[string]string{"KEEP_BEFORE": failed})
		assert.Equal(t, []string{s.Dump, after[0], before[0], before[1], before[2], theirs}, e.onClaim())
		assert.Equal(t, append(held(before...), [2]string{theirs, "OtherInstallation"}), s.Held)
	})

	t.Run("let go of, the newest stays and the oldest goes", func(t *testing.T) {
		e, after, before, theirs := claim(t)
		s := e.pruneRun("2", map[string]string{"KEEP_LAST_BEFORE": failed})
		assert.Equal(t, []string{s.Dump, after[0], before[0], before[1], theirs}, e.onClaim())
		assert.Equal(t, append(held(before[:2]...), [2]string{theirs, "OtherInstallation"}), s.Held)
	})

	t.Run("the one held takes no place", func(t *testing.T) {
		e, after, before, theirs := claim(t)
		s := e.pruneRun("4", map[string]string{"KEEP_LAST_BEFORE": failed})
		assert.Equal(t, []string{s.Dump, after[0], after[1], before[0], before[1], theirs}, e.onClaim())
		assert.Equal(t, append(held(before[0]), [2]string{theirs, "OtherInstallation"}), s.Held, "%s is the fourth of the newest", before[1])
	})

	t.Run("let go of after two failures, those between go one a run", func(t *testing.T) {
		e, after, before, theirs := claim(t)
		first := time.Now().Add(-132 * time.Hour).UTC().Format(time.RFC3339) // before all of them
		e.pruneRun("1", map[string]string{"KEEP_LAST_BEFORE": first + " " + failed})
		assert.NotContains(t, e.onClaim(), after[0])
		assert.Equal(t, []string{before[0], before[1], theirs}, e.onClaim()[1:])
	})

	t.Run("one made in the very second counts as before", func(t *testing.T) {
		for _, key := range []string{"KEEP_BEFORE", "KEEP_LAST_BEFORE"} {
			e, _, before, _ := claim(t)
			at, err := time.Parse("2006-01-02T15-04-05Z", before[0])
			require.NoError(t, err)
			require.NoError(t, os.RemoveAll(filepath.Join(e.claim, before[2])))
			e.pruneRun("1", map[string]string{key: at.Format(time.RFC3339)})
			assert.Contains(t, e.onClaim(), before[0], key)
		}
	})

	t.Run("a success less than 30 days ago lets none go", func(t *testing.T) {
		e, _, before, _ := claim(t)
		e.pruneRun("2", map[string]string{"KEEP_BEFORE": failed, "RESTORED_AT": time.Now().Add(-36 * time.Hour).UTC().Format(time.RFC3339)})
		assert.Subset(t, e.onClaim(), before)
	})

	t.Run("nor does one from before the failure", func(t *testing.T) {
		for _, key := range []string{"KEEP_BEFORE", "KEEP_LAST_BEFORE"} {
			e, _, before, _ := claim(t)
			e.pruneRun("1", map[string]string{key: failed, "RESTORED_AT": "2026-01-01T00:00:00Z"})
			assert.Contains(t, e.onClaim(), before[0], key)
		}
	})

	t.Run("a time that cannot be read holds every dump", func(t *testing.T) {
		for _, env := range []map[string]string{{"KEEP_BEFORE": "yesterday"}, {"KEEP_LAST_BEFORE": "2026-10-04"}} {
			e, _, _, _ := claim(t)
			was := e.onClaim()
			e.pruneRun("1", env)
			assert.Subset(t, e.onClaim(), was)
		}
	})

	t.Run("none, they go", func(t *testing.T) {
		e, _, _, theirs := claim(t)
		s := e.pruneRun("1", nil)
		assert.Equal(t, []string{s.Dump, theirs}, e.onClaim())
	})
}

// A run that fails while it writes says how much was free and how many dumps
// are held back, whatever for, and removes none to make room. One that wrote
// nothing yet says neither.
func TestTheBackupThatFailsSaysWhatIsFreeAndHeld(t *testing.T) {
	for reason, env := range map[string]map[string]string{
		"OtherInstallation":   {"PLATFORM_UID": otherUID},
		"UnknownMaker":        {"PLATFORM_UID": ""},
		"BeforeFailedRestore": {"KEEP_BEFORE": "2099-01-01T00:00:00Z"},
		"":                    nil,
	} {
		e := newPgEnv(t)
		e.writeRecord(aRecord)
		e.dumpOn(ago(1*day), madeBy(thisUID, "v0.5.0"))
		e.dumpOn(ago(2*day), madeBy(thisUID, "v0.5.0"))
		was := e.onClaim()
		require.NoError(t, os.Remove(filepath.Join(e.bin, "pg_dump")))
		e.tool("pg_dump", "echo 'pg_dump: error: could not write to output file: No space left on device' >&2; exit 1")
		all := map[string]string{"RETENTION": "1", "RECORD_DIR": e.record, "PLATFORM_UID": thisUID}
		for k, v := range env {
			all[k] = v
		}
		require.Equal(t, 1, e.run("postgres-backup.sh", all))
		held := map[bool]string{true: "2", false: "0"}[reason != ""]
		assert.Regexp(t, `^cannot dump the database chino; [0-9]+ bytes were free on the claim, dumps held back from removal: `+held+`$`, e.termination, reason)
		assert.Equal(t, was, e.onClaim(), "nothing was removed, and nothing is left")
	}

	// The first dump of all fails.
	e := newPgEnv(t)
	require.NoError(t, os.Remove(filepath.Join(e.bin, "pg_dump")))
	e.tool("pg_dump", "exit 1")
	require.Equal(t, 1, e.run("postgres-backup.sh", map[string]string{"RETENTION": "1"}))
	assert.Regexp(t, `; [0-9]+ bytes were free on the claim, dumps held back from removal: 0$`, e.termination)

	require.Equal(t, 1, e.run("postgres-backup.sh", map[string]string{"RETENTION": "none"}))
	assert.Equal(t, "RETENTION is not a number of dumps to keep: 'none'", e.termination)
}

// The clock went back, so that the dumps there are newer than the run's own: it
// stays, and what they hold back is as before.
func TestTheBackupNeverRemovesWhatItWrote(t *testing.T) {
	e := newPgEnv(t)
	e.writeRecord(aRecord)
	e.dumpOn(ago(-1*day), madeBy(thisUID, "v0.5.0"))
	e.dumpOn(ago(-2*day), madeBy(thisUID, "v0.5.0"))
	before := e.dumpOn(ago(1*day), madeBy(thisUID, "v0.5.0"))
	s := e.pruneRun("2", map[string]string{"KEEP_LAST_BEFORE": time.Now().Add(12 * time.Hour).UTC().Format(time.RFC3339)})
	assert.Contains(t, e.onClaim(), s.Dump)
	assert.Contains(t, e.onClaim(), before, "the run's own is not the last made before the failure")
	assert.Len(t, e.onClaim(), 4)
}

// A backup.json that cannot be read, or not to its end, says nothing of who made
// the dump: the dump stays, and the run goes on.
func TestTheBackupKeepsADumpItCannotReadTheMakerOf(t *testing.T) {
	e := newPgEnv(t)
	e.writeRecord(aRecord)
	broken := e.dumpOn(ago(1*day), madeBy(thisUID, "v0.5.0"))
	locked := e.dumpOn(ago(2*day), madeBy(thisUID, "v0.5.0"))
	require.NoError(t, os.Chmod(filepath.Join(e.claim, locked, "backup.json"), 0))
	folder := e.dumpOn(ago(3*day), "")
	require.NoError(t, os.Mkdir(filepath.Join(e.claim, folder, "backup.json"), 0o700))
	e.dumpOn(ago(4*day), madeBy(thisUID, "v0.5.0"))
	// The disk gives an error after what it gave of the first; the tests may
	// run as root, who can read the second.
	head, err := exec.LookPath("head")
	require.NoError(t, err)
	e.tool("head", `case "$*" in *`+broken+`*|*`+locked+`*) `+head+` "$@" 2>/dev/null; echo "head: I/O error" >&2; exit 1 ;; esac; exec `+head+` "$@"`)
	s := e.pruneRun("1", nil)
	assert.Equal(t, []string{s.Dump, broken, locked, folder}, e.onClaim())
	assert.Equal(t, [][2]string{{broken, "UnknownMaker"}, {locked, "UnknownMaker"}, {folder, "UnknownMaker"}}, s.Held)
}

// What is on the claim beside the dumps is none of the backup's.
func TestTheBackupLeavesWhatIsNoDump(t *testing.T) {
	e := newPgEnv(t)
	e.writeRecord(aRecord)
	for _, name := range []string{"my copies", "2020-10-04T00-00-05Z copy", "2020-10-04T00-00-05Z\n", "-rf", "*", "2020-10-04", ".hidden", "$(touch x)"} {
		require.NoError(t, os.Mkdir(filepath.Join(e.claim, name), 0o700))
	}
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(e.claim, "2020-01-01T00-00-00Z")))
	require.NoError(t, os.WriteFile(filepath.Join(e.claim, "2020-01-02T00-00-00Z"), []byte("a file"), 0o600))
	was := e.onClaim()
	s := e.pruneRun("1", nil)
	assert.Equal(t, append([]string{s.Dump}, was...), append([]string{s.Dump}, without(e.onClaim(), s.Dump)...))
	assert.Equal(t, 1, s.Keeps)
}

func without(list []string, name string) (out []string) {
	for _, l := range list {
		if l != name {
			out = append(out, l)
		}
	}
	return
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

// The first 25 dumps held back are named, and all are counted. One held for a
// failed restore is named whatever else is: the operator ends the hold once
// none is.
func TestTheBackupNamesTheFirstDumpsItHoldsBack(t *testing.T) {
	e := newPgEnv(t)
	for i := range 30 {
		e.dumpOn(ago(time.Duration(i+1)*time.Hour), "")
	}
	s := e.pruneRun("1", nil)
	assert.Equal(t, 30, s.Holds-1, "the run's own, made without a record, is one too")
	assert.Len(t, s.Held, 25)
	for i := range 30 {
		e.dumpOn(ago(time.Duration(i+31)*time.Hour), "")
	}
	require.NoError(t, os.RemoveAll(filepath.Join(e.claim, s.Dump)))
	s = e.pruneRun("1", nil)
	assert.Equal(t, 61, s.Keeps, "all are counted")
	assert.Len(t, s.Kept, 50, "and the first 50 named")
	assert.Less(t, len(e.termination), 4096, "what the kubelet keeps of a termination message")

	require.NoError(t, os.RemoveAll(filepath.Join(e.claim, s.Dump)), "the next run may be of the same second")
	e.writeRecord(aRecord)
	ours := e.dumpOn(ago(3*day), madeBy(thisUID, "v0.5.0"))
	e.dumpOn(ago(4*day), madeBy(thisUID, "v0.5.0"))
	s = e.pruneRun("1", map[string]string{"KEEP_BEFORE": time.Now().Add(-60 * time.Hour).UTC().Format(time.RFC3339)})
	require.Len(t, s.Held, 26)
	assert.Equal(t, [2]string{ours, "BeforeFailedRestore"}, s.Held[25])
	assert.Less(t, len(e.termination), 4096)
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

// The CronJob tells the run whose platform it is, under the operator, and what
// to hold back of a restore that failed.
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
	for _, name := range []string{"KEEP_BEFORE", "KEEP_LAST_BEFORE", "RESTORED_AT"} {
		assert.NotContains(t, got, name)
	}
	v.BackupHold = BackupHold{KeepBefore: "2026-10-04T09:12:00Z", KeepLastBefore: "2026-10-05T09:12:00Z 2026-10-06T09:12:00Z", RestoredAt: "2026-10-07T09:12:00Z"}
	got = env(v)
	assert.Equal(t, v.BackupHold, BackupHold{KeepBefore: got["KEEP_BEFORE"], KeepLastBefore: got["KEEP_LAST_BEFORE"], RestoredAt: got["RESTORED_AT"]})

	z.UID = ""
	assert.NotContains(t, env(NewValues(z)), "PLATFORM_UID", "plain Helm has none")
}

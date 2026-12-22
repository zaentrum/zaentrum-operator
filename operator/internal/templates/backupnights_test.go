package templates

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Nights of backups around a restore that failed: the chart's script
// (files/postgres-backup.sh) runs once for each, at the time of that night,
// told what the operator tells it (backuphold.go), and what stays on the claim
// is counted by when it was made.

// nights is a platform that is backed up each night at midnight.
type nights struct {
	*pgEnv
	now     time.Time
	version int
	hold    BackupHold

	good, restored time.Time // when the restore failed, and when one succeeded
	most           int       // the most dumps the claim held, the one being written with them
}

func newNights(t *testing.T) *nights {
	t.Helper()
	n := &nights{pgEnv: newPgEnv(t), now: time.Date(2026, 10, 1, 0, 0, 5, 0, time.UTC), version: 1}
	n.databasesSeparated = "chino"
	n.writeRecord(aRecord)
	n.tool("date", `case "$*" in "-u +%s") echo "$TEST_SECONDS" ;; *) echo "$TEST_NAME" ;; esac`)
	return n
}

// again is the platform as it is, for a test of its own.
func (n *nights) again(t *testing.T) *nights {
	t.Helper()
	m := newNights(t)
	require.NoError(t, os.CopyFS(m.claim, os.DirFS(n.claim)))
	m.now, m.version, m.hold, m.good, m.most = n.now, n.version, n.hold, n.good, n.most
	return m
}

// tool puts a stand-in of a system's tool before it.
func (e *pgEnv) tool(name, body string) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(filepath.Join(e.bin, name), []byte("#!/bin/bash\n"+body+"\n"), 0o755))
}

// backup is one run now.
func (n *nights) backup() prunedSummary {
	n.t.Helper()
	n.writeRecord(map[string]string{"platform": fmt.Sprintf(`{"name":"zaentrum","uid":"%s","version":"v1.%d.0"}`, thisUID, n.version)})
	before := len(n.onClaim())
	require.Equal(n.t, 0, n.run("postgres-backup.sh", map[string]string{"RETENTION": "7", "RECORD_DIR": n.record, "PLATFORM_UID": thisUID,
		"KEEP_BEFORE": n.hold.KeepBefore, "KEEP_LAST_BEFORE": n.hold.KeepLastBefore, "RESTORED_AT": n.hold.RestoredAt,
		"TEST_SECONDS": fmt.Sprint(n.now.Unix()), "TEST_NAME": n.now.Format("2006-01-02T15-04-05Z")}), n.stderr)
	n.most = max(n.most, before+1)
	var s prunedSummary
	require.NoError(n.t, json.Unmarshal([]byte(n.termination), &s), n.termination)
	assert.Contains(n.t, n.onClaim(), s.Dump, "a run keeps what it wrote")
	assert.Equal(n.t, len(n.onClaim()), s.Keeps)
	return s
}

// pass lets that many nights go by; after each tenth the platform is updated at
// noon, with the backup before it. each is called after every backup.
func (n *nights) pass(count int, each func(night int)) {
	n.t.Helper()
	for i := 1; i <= count; i++ {
		n.backup()
		if each != nil {
			each(i)
		}
		if i%10 == 0 {
			n.now = n.now.Add(12 * time.Hour)
			n.backup()
			n.version++
			n.now = n.now.Add(-12 * time.Hour)
		}
		n.now = n.now.Add(day)
	}
}

// at is a time of the day between this night's backup and the next, as the
// status holds it.
func (n *nights) at() time.Time { return n.now.Add(-6 * time.Hour) }

func rfc(t time.Time) string { return t.Format(time.RFC3339) }

// left counts the claim's dumps: those made before the restore failed, those of
// the databases it left, and those made since one succeeded.
func (n *nights) left() (good, after, since int) {
	n.t.Helper()
	for _, name := range n.onClaim() {
		at, err := time.Parse("2006-01-02T15-04-05Z", name)
		require.NoError(n.t, err)
		switch {
		case at.Before(n.good):
			good++
		case n.restored.IsZero() || at.Before(n.restored):
			after++
		default:
			since++
		}
	}
	return
}

func (n *nights) say(what string) {
	n.t.Helper()
	good, after, since := n.left()
	n.t.Logf("%s: %d made before the failure, %d after it, %d since a restore succeeded; at most %d at once", what, good, after, since, n.most)
}

func (n *nights) fail() {
	n.good = n.at()
	n.hold = BackupHold{KeepBefore: rfc(n.good)}
}

// Seven good dumps, a restore that failed and forty nights of the databases it
// left, with an update every ten: every good dump is there. Then a restore that
// succeeds, or an admin's word, or neither.
func TestNightsAfterAFailedRestore(t *testing.T) {
	t.Parallel()
	n := newNights(t)
	n.pass(7, nil)
	n.fail()
	n.pass(40, func(night int) {
		good, after, _ := n.left()
		require.Equal(t, 7, good, "night %d", night)
		// Seven, and those before an update of the last 30 days.
		require.LessOrEqual(t, after, 7+3)
	})
	n.say("40 nights after the failure")
	t.Run("a good restore", func(t *testing.T) { thenAGoodRestore(t, n.again(t)) })
	t.Run("the annotation", func(t *testing.T) { thenTheAnnotation(t, n.again(t)) })
	t.Run("nothing", func(t *testing.T) { thenNothing(t, n.again(t)) })
}

func thenAGoodRestore(t *testing.T, n *nights) {
	n.restored = n.at()
	n.hold.RestoredAt = rfc(n.restored)
	n.pass(40, func(night int) {
		good, after, since := n.left()
		if night <= 30 {
			require.Equal(t, 7, good, "night %d", night)
			if night == 30 {
				n.say("30 nights after the good restore")
			}
			return
		}
		require.Zero(t, good, "night %d", night)
		require.Zero(t, after, "night %d", night)
		require.GreaterOrEqual(t, since, 7)
	})
	n.say("40 nights after the good restore")
}

func thenTheAnnotation(t *testing.T, n *nights) {
	newest := ""
	for _, name := range n.onClaim() {
		if at, _ := time.Parse("2006-01-02T15-04-05Z", name); at.Before(n.good) {
			newest = name
			break
		}
	}
	n.hold = BackupHold{KeepLastBefore: rfc(n.good)}
	n.pass(10, func(night int) {
		good, _, _ := n.left()
		require.Equal(t, max(1, 7-night), good, "night %d: one a night, and the last stays", night)
		require.Contains(t, n.onClaim(), newest)
	})
	n.say("10 nights after the annotation")

	// Long after, too; and once a restore succeeded it stays its 30 days.
	n.pass(40, nil)
	assert.Contains(t, n.onClaim(), newest)
	n.restored = n.at()
	n.hold.RestoredAt = rfc(n.restored)
	n.pass(30, nil)
	assert.Contains(t, n.onClaim(), newest)
	n.pass(1, nil)
	assert.NotContains(t, n.onClaim(), newest)
}

func thenNothing(t *testing.T, n *nights) {
	n.pass(60, func(night int) {
		good, _, _ := n.left()
		require.Equal(t, 7, good, "night %d", 40+night)
	})
	n.say("100 nights after the failure")
}

// A second failure, ten nights after the first: the dumps in between are of
// databases partly restored, or good after all. Nobody can tell, so all of them
// stay, and once let go of the newest before each failure does.
func TestNightsAfterTwoFailedRestores(t *testing.T) {
	t.Parallel()
	n := newNights(t)
	n.pass(7, nil)
	n.fail()
	first := n.good
	good := n.onClaim()
	n.pass(10, nil)
	between := n.onClaim()
	n.fail()
	n.pass(20, nil)
	assert.Subset(t, n.onClaim(), between, "the good ones of before the first failure among them")
	n.say("20 nights after the second failure")
	n.hold = BackupHold{KeepLastBefore: rfc(first) + " " + rfc(n.good)}
	n.pass(40, nil)
	assert.Contains(t, n.onClaim(), good[0], "the newest from before anything was restored")
	assert.Contains(t, n.onClaim(), between[0])
	left, _, _ := n.left()
	assert.Equal(t, 2, left)
}

// An install of an earlier version, whose nights pruned by count alone and whose
// last restore still reads Failed: what it has of before the failure is held
// from the first night on, and what it made since is pruned as ever.
func TestNightsAfterAnUpgradeWithAnOldFailedRestore(t *testing.T) {
	for _, c := range []struct{ ago, good int }{{60, 0}, {3, 4}} {
		t.Run(fmt.Sprintf("failed %d nights before", c.ago), func(t *testing.T) {
			t.Parallel()
			n := newNights(t)
			// The seven it kept, as v0.6.9 writes them.
			for i := 7; i >= 1; i-- {
				n.dumpOn(n.now.Add(-time.Duration(i)*day).Format("2006-01-02T15-04-05Z"),
					`{"platform":{"name":"zaentrum","operator":"v0.6.9","uid":"`+thisUID+`","version":"v0.6.9"},"v":1,"databases":{}}`)
			}
			n.good = n.now.Add(-time.Duration(c.ago)*day - 6*time.Hour)
			n.hold = BackupHold{KeepBefore: rfc(n.good)}
			n.pass(40, func(night int) {
				good, after, _ := n.left()
				require.Equal(t, c.good, good, "night %d", night)
				require.LessOrEqual(t, after, 7+4)
			})
			n.say(fmt.Sprintf("40 nights after the upgrade, the restore failed %d nights before it", c.ago))
		})
	}
}

// A platform backed up less often than once a day: 30 days after the good
// restore its places are filled with dumps of before it, so the good ones wait
// for seven made since.
func TestTheHoldWaitsForDumpsOfTheRestoredDatabases(t *testing.T) {
	t.Parallel()
	n := newNights(t)
	n.pass(7, nil)
	n.fail()
	n.pass(7, nil)
	n.restored = n.at()
	n.hold.RestoredAt = rfc(n.restored)
	for i := 1; i <= 7; i++ {
		n.now = n.now.Add(14 * day)
		n.backup()
		good, _, since := n.left()
		require.Equal(t, i, since)
		if i < 7 {
			require.Equal(t, 7, good, "backup %d", i)
		} else {
			require.Zero(t, good)
		}
	}
}

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// backupEnvVar is a variable of the backup container as the CronJob has it, ""
// where it has none of that name.
func (e *platformEnv) backupEnvVar(name string) string {
	e.t.Helper()
	for _, v := range e.cron().Spec.JobTemplate.Spec.Template.Spec.Containers[0].Env {
		if v.Name == name {
			return v.Value
		}
	}
	return ""
}

// told is what the CronJob tells its runs of a restore that failed.
func (e *platformEnv) told() templates.BackupHold {
	e.t.Helper()
	return templates.BackupHold{KeepBefore: e.backupEnvVar("KEEP_BEFORE"), KeepLastBefore: e.backupEnvVar("KEEP_LAST_BEFORE"),
		RestoredAt: e.backupEnvVar("RESTORED_AT")}
}

// backupStatusSet changes status.backup as a pass before left it.
func (e *platformEnv) backupStatusSet(change func(b *zaentrumv1alpha1.BackupStatus)) {
	e.t.Helper()
	z := e.zaentrum()
	if z.Status.Backup == nil {
		z.Status.Backup = &zaentrumv1alpha1.BackupStatus{}
	}
	change(z.Status.Backup)
	require.NoError(e.t, e.c.Status().Update(context.Background(), z))
}

// restoreEnded has status.backup.restore say that the restore asked for with
// request started at the env's time and ended as result ten minutes later, as
// stepRestore writes it.
func (e *platformEnv) restoreEnded(request string, result zaentrumv1alpha1.RestoreResult) {
	e.t.Helper()
	started, finished := metav1.NewTime(e.clock), metav1.NewTime(e.clock.Add(tenMinutes))
	e.backupStatusSet(func(b *zaentrumv1alpha1.BackupStatus) {
		b.Restore = &zaentrumv1alpha1.RestoreStatus{Request: request, Result: result, StartedAt: &started, FinishedAt: &finished}
	})
}

func (e *platformEnv) annotate(key, value string) {
	e.t.Helper()
	e.change(func(z *zaentrumv1alpha1.Zaentrum) {
		if z.Annotations == nil {
			z.Annotations = map[string]string{}
		}
		z.Annotations[key] = value
	})
}

const (
	failedSet  = "2026-10-03T00-00-04Z"
	tenMinutes = 10 * time.Minute
)

// After a restore that failed the backups are told when it started, and hold what
// was made before; a request refused afterwards, which overwrites what the status says
// of the restore, changes nothing of it. The annotation with that time, and no
// other, leaves the newest held alone.
func TestAfterAFailedRestoreTheDumpsBeforeItAreHeld(t *testing.T) {
	z := verifyCR()
	z.UID = "platform-uid"
	e := newPlatformEnv(t, z, nil)
	e.reconcile()
	assert.Equal(t, "platform-uid", e.backupEnvVar("PLATFORM_UID"))
	assert.Equal(t, templates.BackupHold{}, e.told())
	assert.Nil(t, e.backup().PruningHeld)

	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed)
	e.clock = e.clock.Add(5 * 24 * time.Hour) // the pass that reads it is a later one
	e.reconcile()
	held := templates.BackupHold{KeepBefore: "2026-10-04T18:00:00Z"}
	assert.Equal(t, held, e.told())
	h := e.backup().PruningHeld
	require.NotNil(t, h)
	assert.Equal(t, failedSet, h.Restore)
	assert.Equal(t, "2026-10-04T18:00:00Z", stamp(h.Since.Time))
	assert.Contains(t, backupCondition(e.zaentrum()).Message, "; the dumps made before the restore of "+failedSet+
		" failed are kept: until 30 days after a restore of a dump made before 2026-10-04T18:00:00Z succeeds, or zaentrum.io/backup-pruning-resume is set to 2026-10-04T18:00:00Z")

	// A request that is refused takes the failed restore's place in the status.
	e.annotate(zaentrumv1alpha1.RestoreRequestAnnotation, "yesterday")
	e.reconcile()
	e.reconcile()
	require.Equal(t, zaentrumv1alpha1.RestoreRefused, e.backup().Restore.Result)
	assert.Equal(t, held, e.told(), "a refusal lets nothing go")
	require.NotNil(t, e.backup().PruningHeld)
	assert.Equal(t, failedSet, e.backup().PruningHeld.Restore)

	// Another time than the hold's lets nothing go, nor does what is no time.
	for _, other := range []string{"2026-10-04T19:00:00Z", "2026-10-04T18:00:00+02:00", "true"} {
		e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, other)
		e.reconcile()
		assert.Equal(t, held, e.told(), other)
	}

	e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, " 2026-10-04T18:00:00+00:00 ")
	e.reconcile()
	e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, "")
	e.reconcile()
	assert.Equal(t, templates.BackupHold{KeepLastBefore: "2026-10-04T18:00:00Z"}, e.told(), "also once the annotation is gone")
	assert.True(t, e.backup().PruningHeld.Resumed)
	assert.NotContains(t, backupCondition(e.zaentrum()).Message, "are kept")
}

// Resumed, a failed restore that the status still reports holds nothing again,
// also where the cluster's CRD does not keep status.backup.pruningHeld.
func TestPruningStaysResumedWhileTheFailedRestoreIsReported(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed)
	e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, "2026-10-04T18:00:00Z")
	for range 3 {
		e.reconcile()
		assert.Equal(t, templates.BackupHold{KeepLastBefore: "2026-10-04T18:00:00Z"}, e.told())
		e.backupStatusSet(func(b *zaentrumv1alpha1.BackupStatus) { b.PruningHeld = nil })
	}
}

// A second failure, with no success in between: what was made before either is
// held, and once let go of the newest before the first, before the first since
// the annotation, and before the last. One after a success, and a dump of the
// databases it left, begins anew.
func TestALaterFailureIsHeldAgain(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	fail := func(request string) string {
		e.clock = e.clock.Add(24 * time.Hour)
		e.restoreEnded(request, zaentrumv1alpha1.RestoreFailed)
		e.reconcile()
		return stamp(e.clock)
	}
	resume := func(at string) {
		e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, at)
		e.reconcile()
	}
	first := fail(failedSet)
	resume(first)
	require.Equal(t, templates.BackupHold{KeepLastBefore: first}, e.told())

	second := fail(failedSet + "#2")
	assert.Equal(t, templates.BackupHold{KeepBefore: second}, e.told(), "the annotation is of the one before")
	resume(second)
	assert.Equal(t, templates.BackupHold{KeepLastBefore: first + " " + second}, e.told())
	third := fail(failedSet + "#3")
	between := fail(failedSet + "#3b")
	last := fail(failedSet + "#3c")
	assert.Equal(t, templates.BackupHold{KeepBefore: last}, e.told())
	assert.Contains(t, backupCondition(e.zaentrum()).Message, " failed are kept: until 30 days after a restore of a dump made before "+first+
		" succeeds, or zaentrum.io/backup-pruning-resume is set to "+last)
	resume(last)
	times := first + " " + third + " " + last
	assert.Equal(t, templates.BackupHold{KeepLastBefore: times}, e.told(), "not %s", between)

	succeed := func() string {
		e.clock = e.clock.Add(24 * time.Hour)
		e.restoreEnded(failedSet+"#4", zaentrumv1alpha1.RestoreSucceeded)
		e.reconcile()
		return stamp(e.clock.Add(tenMinutes))
	}
	restored := succeed()
	assert.Equal(t, templates.BackupHold{KeepLastBefore: times, RestoredAt: restored}, e.told())

	// No dump was made of the restored databases.
	fourth := fail(failedSet + "#5")
	resume(fourth)
	assert.Equal(t, templates.BackupHold{KeepLastBefore: first + " " + fourth}, e.told())

	succeed()
	e.clock = e.clock.Add(24 * time.Hour)
	e.backupStatusSet(func(b *zaentrumv1alpha1.BackupStatus) { b.LastDump = e.clock.Format(dumpNameLayout) })
	fifth := fail(failedSet + "#6")
	resume(fifth)
	assert.Equal(t, templates.BackupHold{KeepLastBefore: fifth}, e.told())
}

// Once a restore succeeded the backups are told when, and go on being told of
// the hold until one of them, 30 days later, held nothing for it.
func TestAfterARestoreThatSucceedsTheHoldRunsOut(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed)
	e.reconcile()
	since := stamp(e.clock)
	e.clock = e.clock.Add(24 * time.Hour)
	restored := e.clock.Add(tenMinutes)
	e.restoreEnded(failedSet+"#2", zaentrumv1alpha1.RestoreSucceeded)
	e.reconcile()
	held := templates.BackupHold{KeepBefore: since, RestoredAt: stamp(restored)}
	assert.Equal(t, held, e.told())
	assert.Contains(t, backupCondition(e.zaentrum()).Message, " failed are kept until "+stamp(restored.Add(30*24*time.Hour))+" at least")

	made := func(at time.Time, reasons ...string) {
		e.backupStatusSet(func(b *zaentrumv1alpha1.BackupStatus) {
			b.LastDump, b.Held = at.Format(dumpNameLayout), nil
			for _, r := range reasons {
				b.Held = append(b.Held, zaentrumv1alpha1.HeldDump{Name: "2026-10-01T00-00-04Z", Reason: r})
			}
		})
		e.reconcile()
	}
	e.clock = restored.Add(29 * 24 * time.Hour)
	made(e.clock, "UnknownMaker", "UnknownMaker")
	assert.Equal(t, held, e.told(), "the last one could not read the records, and the 30 days are not over")
	e.clock = restored.Add(31 * 24 * time.Hour)
	made(restored.Add(-time.Hour))
	assert.Equal(t, held, e.told(), "no backup has run since")
	made(e.clock, "OtherInstallation", "BeforeFailedRestore")
	assert.Equal(t, held, e.told(), "the last one held some")
	made(e.clock, strings.Fields(strings.Repeat("OtherInstallation ", 25))...)
	assert.Equal(t, templates.BackupHold{}, e.told())
	assert.Nil(t, e.backup().PruningHeld)
	assert.NotContains(t, backupCondition(e.zaentrum()).Message, "are kept")
}

// Which restores that succeed start the 30 days: one of a dump made before the
// first failure does, and a later one of those does not start them anew. One of
// a dump made after it does not, and takes them back; nor does one whose dump
// has no time, or one that ended before the failure, by a clock set back.
func TestOnlyADumpFromBeforeTheFailureEndsTheHold(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed) // on the 4th, at 18:00
	e.reconcile()
	since := stamp(e.clock)
	succeed := func(request string) string {
		e.restoreEnded(request, zaentrumv1alpha1.RestoreSucceeded)
		e.reconcile()
		return stamp(e.clock.Add(tenMinutes))
	}
	untold := templates.BackupHold{KeepBefore: since}

	e.clock = e.clock.Add(-24 * time.Hour)
	succeed(failedSet)
	assert.Equal(t, untold, e.told(), "it ended before the failure")
	e.clock = e.clock.Add(5 * 24 * time.Hour) // the 8th
	for _, made := range []string{"2026-10-05T00-00-04Z", "2026-10-04T18-00-00Z", "latest", ""} {
		succeed(made)
		assert.Equal(t, untold, e.told(), made)
	}

	restored := succeed(failedSet)
	counted := templates.BackupHold{KeepBefore: since, RestoredAt: restored}
	assert.Equal(t, counted, e.told())
	e.clock = e.clock.Add(3 * 24 * time.Hour)
	succeed(failedSet + "#2")
	assert.Equal(t, counted, e.told(), "a later one does not start them anew")
	succeed("2026-10-10T00-00-04Z")
	assert.Equal(t, counted, e.told(), "a dump of the restored databases is as good")
	succeed("2026-10-05T00-00-04Z#2")
	assert.Equal(t, untold, e.told(), "one of the databases the failure left is not")

	// After a second failure what was made between the two is no good dump.
	e.clock = e.clock.Add(24 * time.Hour) // the 12th
	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed)
	e.reconcile()
	since = stamp(e.clock)
	e.clock = e.clock.Add(24 * time.Hour)
	succeed("2026-10-11T00-00-04Z")
	assert.Equal(t, templates.BackupHold{KeepBefore: since}, e.told())
	restored = succeed(failedSet)
	assert.Equal(t, templates.BackupHold{KeepBefore: since, RestoredAt: restored}, e.told())
}

// The operator's clock is set back between two failures: all made before the
// later of their times are held, and only a restore of a dump made before the
// earlier one ends that, once it ended after both.
func TestTwoFailuresWithTheClockSetBackBetween(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed) // on the 4th, at 18:00
	e.reconcile()
	later := stamp(e.clock)
	e.clock = e.clock.Add(-3 * 24 * time.Hour)
	e.restoreEnded(failedSet+"#2", zaentrumv1alpha1.RestoreFailed)
	e.reconcile()
	earlier := stamp(e.clock)
	held := templates.BackupHold{KeepBefore: later}
	assert.Equal(t, held, e.told())
	assert.True(t, toldOfHold(e.cron(), e.zaentrum()), "and the schedule moves")
	assert.Contains(t, backupCondition(e.zaentrum()).Message, " made before "+earlier+" succeeds, or zaentrum.io/backup-pruning-resume is set to "+earlier)

	succeed := func(request string) {
		e.restoreEnded(request, zaentrumv1alpha1.RestoreSucceeded)
		e.reconcile()
	}
	succeed("2026-10-01T00-00-04Z")
	assert.Equal(t, held, e.told(), "it ended before the later of the two")
	e.clock = e.clock.Add(6 * 24 * time.Hour)
	succeed(failedSet)
	assert.Equal(t, held, e.told(), "a dump made between the two times")
	succeed("2026-10-01T00-00-04Z#2")
	assert.Equal(t, templates.BackupHold{KeepBefore: later, RestoredAt: stamp(e.clock.Add(tenMinutes))}, e.told())
}

// Where no dump is left to hold, the condition says of none that it is kept.
func TestTheConditionSaysNothingOfAHoldThatHoldsNothing(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	e.restoreEnded(failedSet, zaentrumv1alpha1.RestoreFailed)
	e.reconcile()
	require.Contains(t, backupCondition(e.zaentrum()).Message, "are kept")
	e.clock = e.clock.Add(24 * time.Hour)
	e.backupStatusSet(func(b *zaentrumv1alpha1.BackupStatus) { b.LastDump = e.clock.Format(dumpNameLayout) })
	e.reconcile()
	assert.NotContains(t, backupCondition(e.zaentrum()).Message, "are kept")
	assert.NotNil(t, e.backup().PruningHeld, "a dump made later by an earlier clock is held all the same")
}

// A restore ends as failed and the resource is refused from the next pass on,
// which applies nothing: the schedule stands still until the CronJob is told of
// the hold, and the failure is not lost to a request refused meanwhile.
func TestTheScheduleWaitsForTheHoldWhileTheResourceIsRefused(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	now := metav1.NewTime(e.clock)
	e.backupStatusSet(func(b *zaentrumv1alpha1.BackupStatus) {
		b.Restore = &zaentrumv1alpha1.RestoreStatus{Request: failedSet, Result: zaentrumv1alpha1.RestoreRunning, Job: "gone", StartedAt: &now}
	})
	e.annotate(zaentrumv1alpha1.RestoreRequestAnnotation, failedSet)
	e.reconcile()
	require.Equal(t, zaentrumv1alpha1.RestoreFailed, e.backup().Restore.Result)
	require.True(t, e.suspended())

	name := e.zaentrum().Spec.Databases.Chino
	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Databases.Chino = "not a name;" })
	e.annotate(zaentrumv1alpha1.RestoreRequestAnnotation, failedSet+"#2")
	for range 3 {
		e.reconcile()
		require.Equal(t, zaentrumv1alpha1.RestoreRefused, e.backup().Restore.Result)
		assert.True(t, e.suspended())
		require.NotNil(t, e.backup().PruningHeld)
	}

	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Databases.Chino = name })
	e.reconcile()
	assert.False(t, e.suspended())
	assert.Equal(t, templates.BackupHold{KeepBefore: stamp(now.Time)}, e.told())

	// Told of it, it moves again while the resource is refused.
	cron := e.cron()
	still := true
	cron.Spec.Suspend = &still
	require.NoError(t, e.c.Update(context.Background(), cron))
	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Databases.Chino = "not a name;" })
	e.reconcile()
	assert.False(t, e.suspended())
}

// The condition of a backup that failed keeps the way out whole, however long
// the reason and the request are.
func TestTheConditionKeepsTheTimeThatEndsTheHold(t *testing.T) {
	e := newRequestPlatform(t, verifyCR())
	e.pass()
	e.askBackup("1")
	e.pass()
	e.pass()
	jobs := e.requested()
	require.Len(t, jobs, 1)
	e.restoreEnded(failedSet+"#"+strings.Repeat("x", 300), zaentrumv1alpha1.RestoreFailed)
	at := stamp(e.clock)
	e.endBackup(jobs[0].Name, 1, "cannot dump the database "+strings.Repeat("k", 600))
	e.pass()
	e.pass()
	assert.True(t, strings.HasSuffix(e.backupCondition().Message, "zaentrum.io/backup-pruning-resume is set to "+at), e.backupCondition().Message)
}

// The status names the dumps the latest backup held back, with why, and the
// condition counts them all, and all that are kept.
func TestTheStatusNamesTheDumpsHeldBack(t *testing.T) {
	e := newRequestPlatform(t, verifyCR())
	e.pass()
	e.askBackup("1")
	e.pass()
	e.pass()
	jobs := e.requested()
	require.Len(t, jobs, 1)
	e.endBackup(jobs[0].Name, 0, `{"v":1,"dump":"2026-10-04T00-00-05Z","bytes":12582912,"databases":{},"keeps":61,`+
		`"kept":["2026-10-04T00-00-05Z","2026-10-03T00-00-04Z","2026-10-01T00-00-04Z"],"free":4294967296,`+
		`"holds":27,"held":[["2026-10-03T00-00-04Z","BeforeVersionChange"],["2026-10-01T00-00-04Z","OtherInstallation"]]}`)
	e.pass()
	assert.Equal(t, []zaentrumv1alpha1.HeldDump{
		{Name: "2026-10-03T00-00-04Z", Reason: "BeforeVersionChange"},
		{Name: "2026-10-01T00-00-04Z", Reason: "OtherInstallation"},
	}, e.backup().Held)
	assert.Equal(t, "2026-10-04T00-00-05Z: 0 databases, 12.0 MiB; 61 dumps kept, 4.0 GiB free; 27 of them held back from removal",
		e.backupCondition().Message)
}

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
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

// restoreEnded has status.backup.restore say that the restore asked for with
// request ended as result at the env's time, as stepRestore writes it.
func (e *platformEnv) restoreEnded(request string, result zaentrumv1alpha1.RestoreResult) {
	e.t.Helper()
	z := e.zaentrum()
	if z.Status.Backup == nil {
		z.Status.Backup = &zaentrumv1alpha1.BackupStatus{}
	}
	now := metav1.NewTime(e.clock)
	z.Status.Backup.Restore = &zaentrumv1alpha1.RestoreStatus{Request: request, Result: result, StartedAt: &now, FinishedAt: &now}
	require.NoError(e.t, e.c.Status().Update(context.Background(), z))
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

// After a restore that failed the backups remove no dump, until one succeeds or
// the hold that failure began is let go of by its time. A request refused
// afterwards, which overwrites what the status says of the restore, changes
// nothing of it.
func TestAfterAFailedRestoreNoDumpIsRemoved(t *testing.T) {
	z := verifyCR()
	z.UID = "platform-uid"
	e := newPlatformEnv(t, z, nil)
	e.reconcile()
	assert.Equal(t, "platform-uid", e.backupEnvVar("PLATFORM_UID"))
	assert.Empty(t, e.backupEnvVar("KEEP_ALL"))
	assert.Nil(t, e.zaentrum().Status.Backup.PruningHeld)

	const failed = "2026-10-03T00-00-04Z"
	e.restoreEnded(failed, zaentrumv1alpha1.RestoreFailed)
	e.reconcile()
	assert.Equal(t, "true", e.backupEnvVar("KEEP_ALL"))
	h := e.zaentrum().Status.Backup.PruningHeld
	require.NotNil(t, h)
	assert.Equal(t, failed, h.Restore)
	assert.Equal(t, "2026-10-04T18:00:00Z", stamp(h.Since.Time))
	assert.Contains(t, backupCondition(e.zaentrum()).Message, "; no dump is removed, as the restore of "+failed+
		" failed: until a restore succeeds, or zaentrum.io/backup-pruning-resume is set to 2026-10-04T18:00:00Z")

	// A request that is refused takes the failed restore's place in the status.
	e.clock = e.clock.Add(time.Hour)
	e.annotate(zaentrumv1alpha1.RestoreRequestAnnotation, "yesterday")
	e.reconcile()
	e.reconcile()
	require.Equal(t, zaentrumv1alpha1.RestoreRefused, e.zaentrum().Status.Backup.Restore.Result)
	assert.Equal(t, "true", e.backupEnvVar("KEEP_ALL"), "a refusal lets nothing go")
	require.NotNil(t, e.zaentrum().Status.Backup.PruningHeld)
	assert.Equal(t, failed, e.zaentrum().Status.Backup.PruningHeld.Restore)

	// Another time than the hold's lets nothing go.
	e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, "2026-10-04T19:00:00Z")
	e.reconcile()
	assert.Equal(t, "true", e.backupEnvVar("KEEP_ALL"))

	e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, "2026-10-04T18:00:00Z")
	e.reconcile()
	assert.Empty(t, e.backupEnvVar("KEEP_ALL"))
	assert.Nil(t, e.zaentrum().Status.Backup.PruningHeld)
	assert.NotContains(t, backupCondition(e.zaentrum()).Message, "no dump is removed")

	// A later failure is held again: the annotation is of the one before.
	e.restoreEnded("2026-10-03T00-00-04Z#2", zaentrumv1alpha1.RestoreFailed)
	e.reconcile()
	assert.Equal(t, "true", e.backupEnvVar("KEEP_ALL"))

	e.restoreEnded("2026-10-03T00-00-04Z#3", zaentrumv1alpha1.RestoreSucceeded)
	e.reconcile()
	assert.Empty(t, e.backupEnvVar("KEEP_ALL"))
	assert.Nil(t, e.zaentrum().Status.Backup.PruningHeld)
}

// Resumed, a failed restore that the status still reports holds nothing again.
func TestPruningStaysResumedWhileTheFailedRestoreIsReported(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	e.restoreEnded("2026-10-03T00-00-04Z", zaentrumv1alpha1.RestoreFailed)
	e.annotate(zaentrumv1alpha1.BackupPruningResumeAnnotation, "2026-10-04T18:00:00Z")
	for range 3 {
		e.reconcile()
		assert.Empty(t, e.backupEnvVar("KEEP_ALL"))
		assert.Nil(t, e.zaentrum().Status.Backup.PruningHeld)
	}
}

// The status names the dumps the latest backup held back, with why, and the
// condition counts them all.
func TestTheStatusNamesTheDumpsHeldBack(t *testing.T) {
	e := newRequestPlatform(t, verifyCR())
	e.pass()
	e.askBackup("1")
	e.pass()
	e.pass()
	jobs := e.requested()
	require.Len(t, jobs, 1)
	e.endBackup(jobs[0].Name, 0, `{"v":1,"dump":"2026-10-04T00-00-05Z","bytes":12582912,"databases":{},`+
		`"kept":["2026-10-04T00-00-05Z","2026-10-03T00-00-04Z","2026-10-01T00-00-04Z"],"free":4294967296,`+
		`"holds":27,"held":[["2026-10-03T00-00-04Z","BeforeVersionChange"],["2026-10-01T00-00-04Z","OtherInstallation"]]}`)
	e.pass()
	assert.Equal(t, []zaentrumv1alpha1.HeldDump{
		{Name: "2026-10-03T00-00-04Z", Reason: "BeforeVersionChange"},
		{Name: "2026-10-01T00-00-04Z", Reason: "OtherInstallation"},
	}, e.backup().Held)
	assert.Equal(t, "2026-10-04T00-00-05Z: 0 databases, 12.0 MiB; 3 dumps kept, 4.0 GiB free; 27 of them held back from removal",
		e.backupCondition().Message)
}

package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

func (e *platformEnv) zone(zone string) {
	e.t.Helper()
	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Backup.TimeZone = zone })
}

func nextRunOf(z *zaentrumv1alpha1.Zaentrum) string {
	if z.Status.Backup == nil || z.Status.Backup.NextRun == nil {
		return ""
	}
	return z.Status.Backup.NextRun.UTC().Format(time.RFC3339)
}

// A zone is written to the CronJob, and the status names it and when the
// schedule is next due there. Taken out again, both go.
func TestTheBackupScheduleIsReadInItsZone(t *testing.T) {
	e := newPlatformEnv(t, verifyCR(), nil)
	e.reconcile()
	assert.Nil(t, e.cron().Spec.TimeZone)
	b := e.zaentrum().Status.Backup
	require.NotNil(t, b)
	assert.Empty(t, b.TimeZone, "no zone is named where the schedule names none")
	assert.Nil(t, b.NextRun, "nor a next run: the controller manager's zone is not known")
	assert.Empty(t, b.TimeZoneRefused)

	e.zone("Europe/Zurich")
	e.reconcile()
	require.NotNil(t, e.cron().Spec.TimeZone)
	assert.Equal(t, "Europe/Zurich", *e.cron().Spec.TimeZone)
	z := e.zaentrum()
	assert.Equal(t, "Europe/Zurich", z.Status.Backup.TimeZone)
	assert.Empty(t, z.Status.Backup.TimeZoneRefused)
	// 18:00 UTC on 4 October is 20:00 in Zurich: midnight there is 22:00 UTC.
	assert.Equal(t, "2026-10-04T22:00:00Z", nextRunOf(z))

	e.zone("")
	e.reconcile()
	assert.Nil(t, e.cron().Spec.TimeZone)
	z = e.zaentrum()
	assert.Empty(t, z.Status.Backup.TimeZone)
	assert.Empty(t, nextRunOf(z))
}

// The next run is at the zone's time on both sides of a change to summer time:
// midnight in Zurich is 22:00 UTC in summer and 23:00 UTC in winter, a time the
// change skips is not run that night, and one in the hour that comes twice in
// autumn is due both times.
func TestTheNextRunFollowsSummerTime(t *testing.T) {
	for name, c := range map[string]struct {
		schedule, now, next string
	}{
		"the last midnight of summer time":  {"@daily", "2026-10-24T12:00:00Z", "2026-10-24T22:00:00Z"},
		"the first midnight of winter time": {"@daily", "2026-10-25T12:00:00Z", "2026-10-25T23:00:00Z"},
		"the first midnight of summer time": {"@daily", "2027-03-28T12:00:00Z", "2027-03-28T22:00:00Z"},
		"03:30 the day before the change":   {"30 3 * * *", "2027-03-27T00:00:00Z", "2027-03-27T02:30:00Z"},
		"03:30 the day of the change":       {"30 3 * * *", "2027-03-27T12:00:00Z", "2027-03-28T01:30:00Z"},
		"02:30, which the change skips":     {"30 2 * * *", "2027-03-27T12:00:00Z", "2027-03-29T00:30:00Z"},
		"02:30, the first time in autumn":   {"30 2 * * *", "2026-10-24T12:00:00Z", "2026-10-25T00:30:00Z"},
		"02:30, the second time that night": {"30 2 * * *", "2026-10-25T00:30:00Z", "2026-10-25T01:30:00Z"},
	} {
		now, err := time.Parse(time.RFC3339, c.now)
		require.NoError(t, err)
		next := nextRun(c.schedule, "Europe/Zurich", now)
		require.NotNil(t, next, name)
		assert.Equal(t, c.next, next.UTC().Format(time.RFC3339), name)
	}

	now := time.Date(2026, 10, 4, 18, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct{ schedule, zone string }{
		"no zone":               {"@daily", ""},
		"every so often":        {"@every 6h", "Europe/Zurich"},
		"no schedule of cron's": {"at midnight", "Europe/Zurich"},
		"a day no month has":    {"0 0 30 2 *", "Europe/Zurich"},
	} {
		assert.Nil(t, nextRun(c.schedule, c.zone, now), name)
	}
}

// A zone that cannot be written is refused with why, and the CronJob keeps the
// schedule and the zone it has, the schedule asked for with it too. A zone
// that can takes both.
func TestAZoneThatDoesNotExistLeavesTheScheduleAsItWas(t *testing.T) {
	z := verifyCR()
	z.Spec.Backup.TimeZone = "Europe/Zurich"
	e := newPlatformEnv(t, z, nil)
	e.reconcile()

	for zone, why := range map[string]string{
		"Europe/Zurichh": `spec.backup.timeZone "Europe/Zurichh" is not a name of the time zone database, such as Europe/Zurich; the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too`,
		"Local":          `spec.backup.timeZone "Local" is not a name of the time zone database, such as Europe/Zurich; the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too`,
		"../Europe":      `spec.backup.timeZone "../Europe" is not a name of the time zone database, such as Europe/Zurich; the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too`,
		// Quoted as written: the blanks are what is wrong with it.
		" Europe/Zurich ": `spec.backup.timeZone " Europe/Zurich " is not a name of the time zone database, such as Europe/Zurich; the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too`,
	} {
		e.change(func(z *zaentrumv1alpha1.Zaentrum) {
			z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = zone, "0 3 * * *"
		})
		e.reconcile()
		cron := e.cron()
		assert.Equal(t, "@daily", cron.Spec.Schedule, zone)
		require.NotNil(t, cron.Spec.TimeZone, zone)
		assert.Equal(t, "Europe/Zurich", *cron.Spec.TimeZone, zone)
		got := e.zaentrum()
		assert.Equal(t, why, got.Status.Backup.TimeZoneRefused, zone)
		assert.Equal(t, "Europe/Zurich", got.Status.Backup.TimeZone, zone)
		assert.Equal(t, "2026-10-04T22:00:00Z", nextRunOf(got), zone)
		// The condition names the schedule the CronJob runs, not the one asked for.
		assert.Equal(t, "no backup has run yet: the first runs on the schedule @daily", backupCondition(got).Message, zone)
	}

	// Kubernetes refuses a schedule that names a zone beside the field.
	for _, schedule := range []string{"CRON_TZ=UTC 0 3 * * *", "TZ=UTC 0 3 * * *"} {
		e.change(func(z *zaentrumv1alpha1.Zaentrum) {
			z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "Asia/Tokyo", schedule
		})
		e.reconcile()
		assert.Equal(t, "@daily", e.cron().Spec.Schedule, schedule)
		assert.Equal(t, "spec.backup.schedule names a zone itself (TZ=), which leaves no place for spec.backup.timeZone Asia/Tokyo; "+
			"the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too", e.zaentrum().Status.Backup.TimeZoneRefused, schedule)
	}

	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Backup.Schedule = "0 3 * * *" })
	e.reconcile()
	assert.Equal(t, "0 3 * * *", e.cron().Spec.Schedule)
	assert.Equal(t, "Asia/Tokyo", *e.cron().Spec.TimeZone)
	assert.Empty(t, e.zaentrum().Status.Backup.TimeZoneRefused)
}

// The status names the schedule that runs, which is not the one asked for
// while the zone beside it is refused: nextRun is that schedule's.
func TestTheStatusNamesTheScheduleThatRuns(t *testing.T) {
	z := verifyCR()
	z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "Europe/Zurich", "0 3 * * *"
	e := newPlatformEnv(t, z, nil)
	e.reconcile()
	b := e.zaentrum().Status.Backup
	require.NotNil(t, b)
	assert.Equal(t, "0 3 * * *", b.Schedule)

	// Schedule and zone change together, the zone one that does not exist.
	e.change(func(z *zaentrumv1alpha1.Zaentrum) {
		z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "Europe/Zurichh", "0 5 * * *"
	})
	e.reconcile()
	got := e.zaentrum()
	assert.Equal(t, "0 3 * * *", got.Status.Backup.Schedule)
	assert.Equal(t, "Europe/Zurich", got.Status.Backup.TimeZone)
	assert.Equal(t, "2026-10-05T01:00:00Z", nextRunOf(got))

	// With a good zone, the new ones.
	e.zone("Asia/Tokyo")
	e.reconcile()
	got = e.zaentrum()
	assert.Equal(t, "0 5 * * *", got.Status.Backup.Schedule)
	assert.Equal(t, "Asia/Tokyo", got.Status.Backup.TimeZone)
	assert.Equal(t, "2026-10-04T20:00:00Z", nextRunOf(got))

	// Named without a zone too, the default among them.
	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "", "" })
	e.reconcile()
	assert.Equal(t, "@daily", e.zaentrum().Status.Backup.Schedule)

	// Backups off: none runs.
	e.change(func(z *zaentrumv1alpha1.Zaentrum) {
		off := false
		z.Spec.Backup.Enabled = &off
	})
	e.reconcile()
	require.NotNil(t, e.zaentrum().Status.Backup)
	assert.Empty(t, e.zaentrum().Status.Backup.Schedule)
}

// A new install with a zone that does not exist has no schedule to keep: it
// makes its backups on the schedule asked for, without a zone.
func TestANewInstallWithABadZoneStillBacksUp(t *testing.T) {
	z := verifyCR()
	z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "Nowhere", "0 3 * * *"
	e := newPlatformEnv(t, z, nil)
	e.reconcile()
	assert.Equal(t, "0 3 * * *", e.cron().Spec.Schedule)
	assert.Nil(t, e.cron().Spec.TimeZone)
	assert.Equal(t, `spec.backup.timeZone "Nowhere" is not a name of the time zone database, such as Europe/Zurich; `+
		"the schedule is applied without a zone", e.zaentrum().Status.Backup.TimeZoneRefused)

	e.change(func(z *zaentrumv1alpha1.Zaentrum) {
		off := false
		z.Spec.Backup.Enabled = &off
	})
	e.reconcile()
	if b := e.zaentrum().Status.Backup; b != nil {
		assert.Empty(t, b.TimeZoneRefused, "there is no schedule to say it of")
	}
}

// The cluster takes a schedule that names a zone itself in no new CronJob: its
// refusal is worded with where the zone belongs. Another refusal of a schedule
// stays as the cluster words it.
func TestANewScheduleThatNamesItsZoneIsRefused(t *testing.T) {
	const named = "spec.backup.schedule names a zone itself (TZ=), which a cluster takes in no new CronJob since Kubernetes 1.29: " +
		"write the schedule without it and name the zone in spec.backup.timeZone: "
	for schedule, worded := range map[string]bool{"TZ=UTC 0 3 * * *": true, "CRON_TZ=UTC 0 3 * * *": true, "at midnight": false} {
		z := verifyCR()
		z.Spec.Backup.Schedule = schedule
		e := newPlatformEnv(t, z, nil)
		e.onApply(func(*unstructured.Unstructured) error {
			return errors.New(`CronJob.batch "zaentrum-backup" is invalid: spec.schedule: Invalid value`)
		})
		_, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: e.key})
		require.Error(t, err, schedule)
		applied := meta.FindStatusCondition(e.zaentrum().Status.Conditions, condTypeApplied)
		require.NotNil(t, applied, schedule)
		if worded {
			assert.Contains(t, applied.Message, named, schedule)
		} else {
			assert.NotContains(t, applied.Message, "names a zone itself", schedule)
		}
		assert.Contains(t, applied.Message, "spec.schedule: Invalid value", schedule)
	}
}

// onApply has every server-side apply of the backups' CronJob answered by
// answer, which gives the error of the cluster, or changes what it stores.
func (e *platformEnv) onApply(answer func(cron *unstructured.Unstructured) error) {
	inner := e.c
	e.r.Client = interceptor.NewClient(inner, interceptor.Funcs{Patch: func(ctx context.Context, _ client.WithWatch,
		obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "CronJob" && u.GetName() == templates.BackupCronJobName {
			if err := answer(u); err != nil {
				return err
			}
		}
		return inner.Patch(ctx, obj, patch, opts...)
	}})
}

func zoneIn(cron *unstructured.Unstructured) string {
	zone, _, _ := unstructured.NestedString(cron.Object, "spec", "timeZone")
	return zone
}

// A cluster whose CronJobs have no timeZone: one drops the field without a
// word, an older one refuses it. Either way the schedule is applied, without a
// zone, the status says why, and nothing else of the platform is held up.
func TestAClusterWithoutCronJobTimeZones(t *testing.T) {
	for name, answer := range map[string]func(*unstructured.Unstructured) error{
		"drops it": func(u *unstructured.Unstructured) error {
			unstructured.RemoveNestedField(u.Object, "spec", "timeZone")
			return nil
		},
		"refuses it": func(u *unstructured.Unstructured) error {
			if zoneIn(u) != "" {
				return errors.New("failed to create typed patch object (media/zaentrum-backup; batch/v1, Kind=CronJob): " +
					".spec.timeZone: field not declared in schema")
			}
			return nil
		},
	} {
		z := verifyCR()
		z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "Europe/Zurich", "0 3 * * *"
		e := newPlatformEnv(t, z, nil)
		e.onApply(answer)
		e.reconcile()
		assert.Equal(t, "0 3 * * *", e.cron().Spec.Schedule, name)
		assert.Nil(t, e.cron().Spec.TimeZone, name)
		got := e.zaentrum()
		assert.Equal(t, "0 3 * * *", got.Status.Backup.Schedule, name)
		assert.Equal(t, zoneNotTaken, got.Status.Backup.TimeZoneRefused, name)
		assert.Empty(t, got.Status.Backup.TimeZone, name)
		assert.Empty(t, nextRunOf(got), name)
	}
}

// A cluster whose time zone database is older than the operator's refuses a
// name it does not know: the CronJob keeps what it has, with the cluster's
// words in the status.
func TestAZoneTheClusterDoesNotKnow(t *testing.T) {
	z := verifyCR()
	z.Spec.Backup.TimeZone = "Europe/Zurich"
	e := newPlatformEnv(t, z, nil)
	e.reconcile()
	e.onApply(func(u *unstructured.Unstructured) error {
		if zoneIn(u) == "America/Ciudad_Juarez" {
			return errors.New(`CronJob.batch "zaentrum-backup" is invalid: spec.timeZone: Invalid value: unknown time zone`)
		}
		return nil
	})
	e.change(func(z *zaentrumv1alpha1.Zaentrum) {
		z.Spec.Backup.TimeZone, z.Spec.Backup.Schedule = "America/Ciudad_Juarez", "0 3 * * *"
	})
	e.reconcile()
	assert.Equal(t, "@daily", e.cron().Spec.Schedule)
	assert.Equal(t, "Europe/Zurich", *e.cron().Spec.TimeZone)
	got := e.zaentrum()
	assert.Equal(t, "@daily", got.Status.Backup.Schedule)
	assert.Contains(t, got.Status.Backup.TimeZoneRefused, `the cluster refuses spec.backup.timeZone "America/Ciudad_Juarez"`)
	assert.Contains(t, got.Status.Backup.TimeZoneRefused, "unknown time zone; the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too")

	// Any other failure to apply it is a failure to apply.
	e.onApply(func(*unstructured.Unstructured) error { return errors.New("etcd is away") })
	_, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: e.key})
	assert.ErrorContains(t, err, "etcd is away")
}

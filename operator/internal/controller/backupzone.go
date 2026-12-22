package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// This file holds spec.backup.timeZone: the zone the backups' CronJob reads its
// schedule in. A name is checked before the render; one that is refused leaves
// the CronJob the schedule and zone it has. Without the field nothing here
// reads or changes anything of the CronJob.

// zoneNotTaken is why a zone is not the schedule's on a cluster whose CronJobs
// have no timeZone: it is stable since Kubernetes 1.27, and on by default since
// 1.25.
const zoneNotTaken = "the cluster's CronJobs take no time zone (Kubernetes 1.27 or newer does): " +
	"the schedule is read in the time zone of the cluster's controller manager"

// backupZone is what a pass does with spec.backup.timeZone.
type backupZone struct {
	// asked is spec.backup.timeZone, empty where none is set.
	asked string
	// refused is why asked is not written, for
	// status.backup.timeZoneRefused; empty where it is.
	refused string
	// running is the schedule and zone the CronJob has, as the pass finds it;
	// nil where there is no CronJob, or no zone is asked for.
	running *templates.BackupSchedule
}

// planBackupZone checks spec.backup.timeZone before the render. An error is a
// CronJob that could not be read.
func (r *ZaentrumReconciler) planBackupZone(ctx context.Context, z *zaentrumv1alpha1.Zaentrum) (backupZone, error) {
	p := backupZone{asked: z.Spec.Backup.TimeZone}
	if p.asked == "" {
		return p, nil
	}
	cron, err := r.backupCronJob(ctx, z)
	if err != nil {
		return p, err
	}
	if cron != nil {
		p.running = &templates.BackupSchedule{Schedule: cron.Spec.Schedule, TimeZone: zoneOf(cron)}
	}
	if why := zoneRefusal(p.asked, z.Spec.Backup.Schedule); why != "" {
		p.refused = why + "; " + p.stays()
	}
	return p, nil
}

// zoneRefusal is why the zone cannot be written to the CronJob, or "".
func zoneRefusal(zone, schedule string) string {
	// The name as it is written, its blanks with it: they may be what is wrong.
	name := zone
	if r := []rune(zone); len(r) > 64 {
		name = string(r[:63]) + "…"
	}
	// "Local" loads, and names whatever zone the reader is in.
	if _, err := time.LoadLocation(zone); err != nil || strings.EqualFold(zone, "Local") {
		return fmt.Sprintf("spec.backup.timeZone %q is not a name of the time zone database, such as Europe/Zurich", name)
	}
	// Kubernetes refuses a schedule that names a zone itself beside timeZone.
	if strings.Contains(schedule, "TZ=") {
		return "spec.backup.schedule names a zone itself (TZ=), which leaves no place for spec.backup.timeZone " + name
	}
	return ""
}

// stays says what becomes of the schedule where the zone is refused.
func (p backupZone) stays() string {
	if p.running == nil {
		return "the schedule is applied without a zone"
	}
	return "the CronJob keeps the schedule and zone it has: a changed spec.backup.schedule waits too"
}

// kept is what the render gives the CronJob in place of spec.backup's schedule
// and zone: nil where those stand.
func (p backupZone) kept(z *zaentrumv1alpha1.Zaentrum) *templates.BackupSchedule {
	switch {
	case p.refused == "":
		return nil
	case p.running != nil:
		return p.running
	}
	return &templates.BackupSchedule{Schedule: z.Spec.Backup.Schedule}
}

// applyAgain takes the zone, which the cluster refused with err, out of the
// backups' CronJob, so that it can be applied once more; false for any other
// object and any other error. A cluster whose CronJobs have no such field takes
// the schedule without it; one that does not know the name keeps the schedule
// and zone it has, as for a name refused here.
func (p *backupZone) applyAgain(obj *unstructured.Unstructured, err error) bool {
	if p.asked == "" || obj.GetKind() != "CronJob" || obj.GetName() != templates.BackupCronJobName ||
		!strings.Contains(err.Error(), "spec.timeZone") {
		return false
	}
	if zone, _, _ := unstructured.NestedString(obj.Object, "spec", "timeZone"); zone == "" {
		return false
	}
	unstructured.RemoveNestedField(obj.Object, "spec", "timeZone")
	if strings.Contains(err.Error(), "field not declared in schema") {
		p.refused = zoneNotTaken
		return true
	}
	p.refused = fmt.Sprintf("the cluster refuses spec.backup.timeZone %q: %s; %s", clip(p.asked, 64), clip(err.Error(), 300), p.stays())
	if p.running != nil {
		spec, ok := obj.Object["spec"].(map[string]interface{})
		if ok {
			spec["schedule"] = p.running.Schedule
			if p.running.TimeZone != "" {
				spec["timeZone"] = p.running.TimeZone
			}
		}
	}
	return true
}

// namedInSchedule words the cluster's refusal of a schedule that names a zone
// itself (TZ=, CRON_TZ=), which it takes in no new CronJob since Kubernetes
// 1.29; any other error stays as it is.
func namedInSchedule(obj *unstructured.Unstructured, err error) error {
	if obj.GetKind() != "CronJob" || obj.GetName() != templates.BackupCronJobName || !strings.Contains(err.Error(), "spec.schedule") {
		return err
	}
	if schedule, _, _ := unstructured.NestedString(obj.Object, "spec", "schedule"); !strings.Contains(schedule, "TZ=") {
		return err
	}
	return fmt.Errorf("spec.backup.schedule names a zone itself (TZ=), which a cluster takes in no new CronJob since Kubernetes 1.29: "+
		"write the schedule without it and name the zone in spec.backup.timeZone: %w", err)
}

// reportBackupZone writes into status.backup, once the CronJob is applied and
// its runs are read, the schedule and zone it holds, when that schedule is next
// due there, and why the zone is not the one asked for. applied is the CronJob as the apply
// left it, the cluster's answer; nil where the platform makes no backups.
func (r *ZaentrumReconciler) reportBackupZone(z *zaentrumv1alpha1.Zaentrum, zone backupZone, applied *unstructured.Unstructured) {
	b := z.Status.Backup
	if b == nil {
		return
	}
	if applied == nil {
		b.Schedule, b.TimeZone, b.NextRun, b.TimeZoneRefused = "", "", nil, ""
		return
	}
	b.Schedule, _, _ = unstructured.NestedString(applied.Object, "spec", "schedule")
	b.TimeZone, _, _ = unstructured.NestedString(applied.Object, "spec", "timeZone")
	b.TimeZoneRefused = zone.refused
	// Kubernetes 1.24 with its default settings drops the field without a word.
	if zone.asked != "" && zone.refused == "" && b.TimeZone == "" {
		b.TimeZoneRefused = zoneNotTaken
	}
	b.NextRun = nextRun(b.Schedule, b.TimeZone, r.now().Time)
}

// nextRun is when a schedule read in zone is next due after now, computed as
// the CronJob controller computes it, with its parser; nil where no zone says
// when that is, and for "@every", whose times hang on the run before.
func nextRun(schedule, zone string, now time.Time) *metav1.Time {
	if zone == "" || strings.HasPrefix(schedule, "@every") {
		return nil
	}
	s, err := cron.ParseStandard("TZ=" + zone + " " + schedule)
	if err != nil {
		return nil
	}
	next := s.Next(now)
	if next.IsZero() {
		return nil
	}
	at := metav1.NewTime(next.UTC())
	return &at
}

// backupCronJob reads the backups' CronJob, nil where there is none.
func (r *ZaentrumReconciler) backupCronJob(ctx context.Context, z *zaentrumv1alpha1.Zaentrum) (*batchv1.CronJob, error) {
	var cron batchv1.CronJob
	err := r.reader().Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: templates.BackupCronJobName}, &cron)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &cron, nil
}

func zoneOf(cron *batchv1.CronJob) string {
	if cron.Spec.TimeZone == nil {
		return ""
	}
	return *cron.Spec.TimeZone
}

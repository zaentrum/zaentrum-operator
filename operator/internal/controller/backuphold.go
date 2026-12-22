package controller

import (
	"context"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// This file holds the dumps made before a restore that failed: the databases
// may be partly restored, so the dumps made from then on may be worth nothing,
// and must not push out the ones made before. Which dumps are held back
// otherwise, each run decides itself from what the dumps say
// (files/postgres-backup.sh).
//
// The hold is kept in status.backup.pruningHeld, apart from
// status.backup.restore, which the next request answered overwrites, a refused
// one too:
//
//	failed     every dump made before is held, and takes no place among the
//	           newest spec.backup.retention
//	resumed    zaentrum.io/backup-pruning-resume holds the time of the failure:
//	           the newest dump made before it is held, the newest before the
//	           first failure since the databases were good, and the newest
//	           before the first since the annotation was last set; the others
//	           go one a run
//	restored   a restore of a dump made before that first failure succeeded:
//	           what was held stays for 30 days more, and until retention dumps
//	           were made since. A restore of a dump made after the failure
//	           succeeds with what may be worth nothing, and lets nothing go
//
// All its times are those status.backup.restore holds of the restore; a failure's
// is when the restore started. The schedule stands still from then until the
// pass after the one that read its end, so whatever is dumped later, by a clock
// a little behind the operator's too, was made after the failure.

// failedRestoreHold is how long what a failed restore holds stays once a
// restore succeeded, as files/postgres-backup.sh has it.
const failedRestoreHold = 30 * 24 * time.Hour

// reasonBeforeFailedRestore is the reason of status.backup.held for a dump made
// before a restore that failed.
const reasonBeforeFailedRestore = "BeforeFailedRestore"

// planPruningHold keeps status.backup.pruningHeld, before the render, and gives
// what the backups' CronJob is told of it. It runs before a new restore request
// is answered, so that a failure is taken in before its status is overwritten.
func (r *ZaentrumReconciler) planPruningHold(ctx context.Context, z *zaentrumv1alpha1.Zaentrum) templates.BackupHold {
	b := z.Status.Backup
	if b == nil {
		return templates.BackupHold{}
	}
	h := b.PruningHeld
	if rs := b.Restore; rs != nil && rs.StartedAt != nil && rs.FinishedAt != nil {
		switch {
		case rs.Result == zaentrumv1alpha1.RestoreFailed && (h == nil || !sameSecond(h.Since, *rs.StartedAt)):
			next := &zaentrumv1alpha1.PruningHold{Since: *rs.StartedAt, Restore: rs.Request}
			if h != nil && !madeAfter(b.LastDump, h.RestoredAt) {
				// The dumps made between the two may be of databases partly
				// restored: the last good one may be from before the first.
				next.FirstSince, next.ResumedSince = h.FirstSince, h.ResumedSince
				if next.FirstSince == nil {
					next.FirstSince = h.Since.DeepCopy()
				}
				if h.Resumed {
					next.ResumedSince = rs.StartedAt.DeepCopy()
				}
			}
			h = next
		case rs.Result == zaentrumv1alpha1.RestoreSucceeded && h != nil:
			restored(h, rs)
		}
	}
	if h != nil && !h.Resumed && resumes(z, h) {
		h.Resumed = true
		log.FromContext(ctx).Info("backups: the dumps made before the failed restore are let go of, as asked for", "since", stamp(h.Since.Time))
	}
	// Not before the 30 days are over, whatever a run says: one that cannot read
	// the dumps' records holds none for the failure, and the next one might.
	if h != nil && heldNone(b, h.RestoredAt) && !r.now().Time.Before(h.RestoredAt.Add(failedRestoreHold)) {
		h = nil
	}
	b.PruningHeld = h
	if h == nil {
		return templates.BackupHold{}
	}
	var hold templates.BackupHold
	if h.Resumed {
		var times []string
		for _, at := range []*metav1.Time{h.FirstSince, h.ResumedSince, &h.Since} {
			if at != nil {
				times = append(times, stamp(at.Time))
			}
		}
		hold.KeepLastBefore = strings.Join(slices.Compact(times), " ")
	} else {
		_, last := failures(h)
		hold.KeepBefore = stamp(last.Time)
	}
	if h.RestoredAt != nil {
		hold.RestoredAt = stamp(h.RestoredAt.Time)
	}
	return hold
}

// failures are the earliest and the latest time the hold has of a restore that
// failed. The later failure has the earlier time where the operator's clock was
// set back between the two: only a dump made before both is known to be good,
// and all made before either are held.
func failures(h *zaentrumv1alpha1.PruningHold) (first, last metav1.Time) {
	first, last = h.Since, h.Since
	for _, at := range []*metav1.Time{h.FirstSince, h.ResumedSince} {
		if at != nil && at.Before(&first) {
			first = *at
		}
		if at != nil && last.Before(at) {
			last = *at
		}
	}
	return first, last
}

// restored takes a restore that succeeded into the hold. Only one of a dump made
// before the first failure left databases known to be good, and starts the 30
// days; one of a dump made after that failure, and before such a success, takes
// it back, as does one of a dump whose time nobody can tell.
func restored(h *zaentrumv1alpha1.PruningHold, rs *zaentrumv1alpha1.RestoreStatus) {
	first, last := failures(h)
	dump, _, _ := strings.Cut(rs.Request, "#")
	made, err := time.Parse(dumpNameLayout, dump)
	switch {
	case err == nil && made.Before(first.Time):
		// One earlier than the failure, by a clock set back, says nothing of
		// when: the next one does.
		if h.RestoredAt == nil && !rs.FinishedAt.Before(&last) {
			h.RestoredAt = rs.FinishedAt.DeepCopy()
		}
	case !madeAfter(dump, h.RestoredAt):
		h.RestoredAt = nil
	}
}

// madeAfter says whether the dump of that name was made after at.
func madeAfter(dump string, at *metav1.Time) bool {
	made, err := time.Parse(dumpNameLayout, dump)
	return err == nil && at != nil && made.After(at.Time)
}

func sameSecond(a, b metav1.Time) bool { return stamp(a.Time) == stamp(b.Time) }

// resumes says whether the annotation holds the time of the hold's failure, in
// whatever zone it is written.
func resumes(z *zaentrumv1alpha1.Zaentrum, h *zaentrumv1alpha1.PruningHold) bool {
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(z.GetAnnotations()[zaentrumv1alpha1.BackupPruningResumeAnnotation]))
	return err == nil && at.Equal(h.Since.Truncate(time.Second))
}

// heldNone says whether the last backup was made after at and held nothing for a
// failed restore. The run decides what is held, not this, and names one of those
// it held so whatever else it holds.
func heldNone(b *zaentrumv1alpha1.BackupStatus, at *metav1.Time) bool {
	return madeAfter(b.LastDump, at) && !slices.ContainsFunc(b.Held, func(d zaentrumv1alpha1.HeldDump) bool {
		return d.Reason == reasonBeforeFailedRestore
	})
}

// dumpNameLayout is a dump's name: when it began, in UTC.
const dumpNameLayout = "2006-01-02T15-04-05Z"

// pruningEnding is what the Backup condition's sentence ends with while the
// dumps made before a failed restore are held, or "".
func pruningEnding(b *zaentrumv1alpha1.BackupStatus) string {
	h := b.PruningHeld
	if h == nil || h.Resumed {
		return ""
	}
	first, last := failures(h)
	switch {
	case heldNone(b, &last):
		return ""
	case h.RestoredAt != nil:
		return "; the dumps made before the restore of " + clip(h.Restore, 64) + " failed are kept until " +
			stamp(h.RestoredAt.Add(failedRestoreHold)) + " at least, as a restore has succeeded since"
	}
	return "; the dumps made before the restore of " + clip(h.Restore, 64) + " failed are kept: until 30 days after a restore of a dump made before " + stamp(first.Time) + " succeeds, or " +
		zaentrumv1alpha1.BackupPruningResumeAnnotation + " is set to " + stamp(h.Since.Time)
}

// toldOfHold says whether the CronJob, as it is, holds what a failed restore
// leaves to be held; true where nothing is. One told of more than is left holds
// it too.
func toldOfHold(cron *batchv1.CronJob, z *zaentrumv1alpha1.Zaentrum) bool {
	b := z.Status.Backup
	if b == nil || b.PruningHeld == nil {
		return true
	}
	since := stamp(b.PruningHeld.Since.Time)
	_, last := failures(b.PruningHeld)
	for _, c := range cron.Spec.JobTemplate.Spec.Template.Spec.Containers {
		for _, v := range c.Env {
			if v.Name == "KEEP_BEFORE" && v.Value == stamp(last.Time) {
				return true
			}
			if v.Name == "KEEP_LAST_BEFORE" && b.PruningHeld.Resumed && strings.HasSuffix(v.Value, since) {
				return true
			}
		}
	}
	return false
}

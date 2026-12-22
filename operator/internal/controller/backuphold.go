package controller

import (
	"context"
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
//	           the newest dump made before it is held, and the one before the
//	           first failure since a restore succeeded; the others go one a
//	           run
//	restored   a restore succeeded after it: what was held stays for 30 days
//	           more, and until retention dumps were made since
//
// All its times are those status.backup.restore holds of the restore. The
// schedule stands still from before a restore starts until the pass after the
// one that wrote them, so no dump is made between the failure and its time.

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
	if rs := b.Restore; rs != nil && rs.FinishedAt != nil {
		switch {
		case rs.Result == zaentrumv1alpha1.RestoreFailed && (h == nil || !sameSecond(h.Since, *rs.FinishedAt)):
			next := &zaentrumv1alpha1.PruningHold{Since: *rs.FinishedAt, Restore: rs.Request}
			if h != nil && !madeSinceRestored(b, h) {
				// The dumps made between the two may be of databases partly
				// restored: the last good one may be from before the first.
				next.FirstSince = h.FirstSince
				if next.FirstSince == nil {
					next.FirstSince = h.Since.DeepCopy()
				}
			}
			h = next
		case rs.Result == zaentrumv1alpha1.RestoreSucceeded && h != nil && h.RestoredAt == nil:
			h.RestoredAt = rs.FinishedAt.DeepCopy()
		}
	}
	if h != nil && !h.Resumed && resumes(z, h) {
		h.Resumed = true
		log.FromContext(ctx).Info("backups: the dumps made before the failed restore are let go of, as asked for", "since", stamp(h.Since.Time))
	}
	if h != nil && r.holdOver(b, h) {
		h = nil
	}
	b.PruningHeld = h
	if h == nil {
		return templates.BackupHold{}
	}
	var hold templates.BackupHold
	if h.Resumed {
		hold.KeepLastBefore = stamp(h.Since.Time)
		if h.FirstSince != nil {
			hold.KeepLastBefore = stamp(h.FirstSince.Time) + " " + hold.KeepLastBefore
		}
	} else {
		hold.KeepBefore = stamp(h.Since.Time)
	}
	if h.RestoredAt != nil {
		hold.RestoredAt = stamp(h.RestoredAt.Time)
	}
	return hold
}

// madeSinceRestored says whether a dump was made of the databases a restore
// that succeeded after the hold's failure left.
func madeSinceRestored(b *zaentrumv1alpha1.BackupStatus, h *zaentrumv1alpha1.PruningHold) bool {
	made, err := time.Parse(dumpNameLayout, b.LastDump)
	return err == nil && h.RestoredAt != nil && made.After(h.RestoredAt.Time)
}

func sameSecond(a, b metav1.Time) bool { return stamp(a.Time) == stamp(b.Time) }

// resumes says whether the annotation holds the time of the hold's failure, in
// whatever zone it is written.
func resumes(z *zaentrumv1alpha1.Zaentrum, h *zaentrumv1alpha1.PruningHold) bool {
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(z.GetAnnotations()[zaentrumv1alpha1.BackupPruningResumeAnnotation]))
	return err == nil && at.Equal(h.Since.Truncate(time.Second))
}

// holdOver says whether nothing is held any more of a failure a restore
// succeeded after: the 30 days are over, and a dump made since was the work of
// a run that held none for it. The run decides, not this: until one has, its
// CronJob goes on being told of the hold.
func (r *ZaentrumReconciler) holdOver(b *zaentrumv1alpha1.BackupStatus, h *zaentrumv1alpha1.PruningHold) bool {
	if h.RestoredAt == nil || len(b.Held) >= maxHeldDumps {
		return false
	}
	until := h.RestoredAt.Add(failedRestoreHold)
	made, err := time.Parse(dumpNameLayout, b.LastDump)
	if err != nil || made.Before(until) || r.now().Time.Before(until) {
		return false
	}
	for _, d := range b.Held {
		if d.Reason == reasonBeforeFailedRestore {
			return false
		}
	}
	return true
}

const (
	// maxHeldDumps is how many dumps held back a run names.
	maxHeldDumps = 25
	// dumpNameLayout is a dump's name: when it began, in UTC.
	dumpNameLayout = "2006-01-02T15-04-05Z"
)

// pruningEnding is what the Backup condition's sentence ends with while the
// dumps made before a failed restore are held, or "".
func pruningEnding(b *zaentrumv1alpha1.BackupStatus) string {
	h := b.PruningHeld
	switch {
	case h == nil || h.Resumed:
		return ""
	case h.RestoredAt != nil:
		return "; the dumps made before the restore of " + clip(h.Restore, 64) + " failed are kept until " +
			stamp(h.RestoredAt.Add(failedRestoreHold)) + " at least, as a restore has succeeded since"
	}
	return "; the dumps made before the restore of " + clip(h.Restore, 64) + " failed are kept: until 30 days after a restore succeeds, or " +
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
	for _, c := range cron.Spec.JobTemplate.Spec.Template.Spec.Containers {
		for _, v := range c.Env {
			if v.Name == "KEEP_BEFORE" && v.Value == since {
				return true
			}
			if v.Name == "KEEP_LAST_BEFORE" && b.PruningHeld.Resumed && strings.HasSuffix(v.Value, since) {
				return true
			}
		}
	}
	return false
}

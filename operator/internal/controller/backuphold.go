package controller

import (
	"context"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/log"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// This file holds the backups' pruning back after a restore that failed: the
// databases may be partly restored, so the dumps made from then on may be worth
// nothing, and must not push out the ones made before. Which dumps are held
// back otherwise, each run decides itself from what the dumps say
// (files/postgres-backup.sh).
//
// The hold is kept in status.backup.pruningHeld, apart from
// status.backup.restore, which the next request answered overwrites, a refused
// one too. It ends with a restore that succeeds, or with the annotation
// zaentrum.io/backup-pruning-resume holding the time it began, which is that of
// one failure and no later one.

// planPruningHold says, before the render, whether this pass's backups remove
// no dump, and keeps status.backup.pruningHeld. It runs before a new restore
// request is answered, so that a failure is taken in before its status is
// overwritten.
func (r *ZaentrumReconciler) planPruningHold(ctx context.Context, z *zaentrumv1alpha1.Zaentrum) bool {
	b := z.Status.Backup
	if b == nil {
		return false
	}
	had := b.PruningHeld != nil
	switch rs := b.Restore; {
	case rs == nil:
	case rs.Result == zaentrumv1alpha1.RestoreSucceeded:
		b.PruningHeld = nil
	case rs.Result == zaentrumv1alpha1.RestoreFailed && rs.FinishedAt != nil:
		b.PruningHeld = &zaentrumv1alpha1.PruningHold{Since: *rs.FinishedAt, Restore: rs.Request}
	}
	h := b.PruningHeld
	if h == nil {
		return false
	}
	if strings.TrimSpace(z.GetAnnotations()[zaentrumv1alpha1.BackupPruningResumeAnnotation]) == stamp(h.Since.Time) {
		if had {
			log.FromContext(ctx).Info("backups: pruning resumed, as asked for", "since", stamp(h.Since.Time))
		}
		b.PruningHeld = nil
		return false
	}
	return true
}

// pruningEnding is what the Backup condition's sentence ends with while the
// backups remove no dump, or "".
func pruningEnding(b *zaentrumv1alpha1.BackupStatus) string {
	h := b.PruningHeld
	if h == nil {
		return ""
	}
	return "; no dump is removed, as the restore of " + clip(h.Restore, 64) + " failed: until a restore succeeds, or " +
		zaentrumv1alpha1.BackupPruningResumeAnnotation + " is set to " + stamp(h.Since.Time)
}

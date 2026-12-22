package controller

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// This file restores the bundled Postgres from a dump of its backups.
//
// The annotation zaentrum.io/restore-request names the dump, optionally with
// "#" and anything after it, so that the same dump can be asked for again. A
// value status.backup.restore.request has not answered starts one restore:
//
//	(checked)  before anything stops, the claim must hold the set and the
//	           version rule let it be restored, else it is refused, nothing
//	           stopped (restorecheck.go); meanwhile the request waits
//	Stopping   the render stops every client of the database — each
//	           Deployment with a session in it or writing through
//	           katalog-manager-api, z.replicas "db" — and suspends the backups;
//	           once none of their pods is left and no backup runs, the restore
//	           Job starts
//	Running    the chart's restore Job (templates/postgres-restore.yaml), as a
//	           Job of its own: it makes sure the dump is whole, waits for every
//	           session to leave, and recreates each database; with the bundled
//	           Keycloak its second container then brings the restored identity
//	           database in step with this install's Secrets, Keycloak still
//	           stopped (files/restore-identity.sh), and one that fails there
//	           is a restore that failed
//	Succeeded, Failed or Refused, read from the Job; the next render starts the
//	           clients again, and but for a refusal, which changed nothing,
//	           the realm Job runs again over the restored realm
//
// It is the operator's to orchestrate: a render applied every thirty seconds
// would start any client stopped by hand again. One restore at a time and none
// while the database is being copied onto its claim; a request made in the
// meantime waits. The Restore condition says where it is. While it is in
// flight the phase is Restoring, and neither a verification nor a realm run
// starts.

const condTypeRestore = "Restore"

// dumpRequest is a restore request: a dump's name, optionally "#" and more.
var dumpRequest = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2}Z)(#.*)?$`)

// restoreStatus is status.backup.restore, or nil.
func restoreStatus(z *zaentrumv1alpha1.Zaentrum) *zaentrumv1alpha1.RestoreStatus {
	if z.Status.Backup == nil {
		return nil
	}
	return z.Status.Backup.Restore
}

// restoring says whether a restore is in flight, and of which dump.
func restoring(z *zaentrumv1alpha1.Zaentrum) (string, bool) {
	rs := restoreStatus(z)
	if rs == nil || (rs.Result != zaentrumv1alpha1.RestoreStopping && rs.Result != zaentrumv1alpha1.RestoreRunning) {
		return "", false
	}
	m := dumpRequest.FindStringSubmatch(rs.Request)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// setRestore writes status.backup.restore and the Restore condition.
func setRestore(z *zaentrumv1alpha1.Zaentrum, rs *zaentrumv1alpha1.RestoreStatus) {
	if z.Status.Backup == nil {
		z.Status.Backup = &zaentrumv1alpha1.BackupStatus{}
	}
	rs.Message = clip(rs.Message, maxVerifyMessage)
	z.Status.Backup.Restore = rs
	switch rs.Result {
	case zaentrumv1alpha1.RestoreSucceeded:
		setCondition(z, condTypeRestore, metav1.ConditionTrue, "Succeeded", rs.Message)
	case zaentrumv1alpha1.RestoreFailed:
		setCondition(z, condTypeRestore, metav1.ConditionFalse, "Failed", rs.Message)
	case zaentrumv1alpha1.RestoreRefused:
		setCondition(z, condTypeRestore, metav1.ConditionFalse, "Refused", rs.Message)
	default:
		setCondition(z, condTypeRestore, metav1.ConditionUnknown, string(rs.Result), rs.Message)
	}
}

// planRestore decides, before the render, which dump this pass restores, if
// any: the one in flight, else a new request that can start now. copying says
// the bundled Postgres is being copied onto its claim, which a restore waits
// for; version is the version that runs, which the set's is checked against
// before anything stops (restorecheck.go).
func (r *ZaentrumReconciler) planRestore(ctx context.Context, z *zaentrumv1alpha1.Zaentrum, copying bool, version string) restorePlan {
	if dump, ok := restoring(z); ok {
		return restorePlan{dump: dump}
	}
	request := restoreRequest(z)
	if request == "" {
		// No request waits: a wait's condition goes with its request.
		r.endWait(z)
		dropWaiting(z)
		return restorePlan{}
	}
	now := r.now()
	refuse := func(reason, msg string) restorePlan {
		r.refuseRestore(ctx, z, request, reason, msg)
		return restorePlan{}
	}
	if z.Spec.Databases.Mode == "external" {
		return refuse(reasonRefused, "the databases are external, with no bundled Postgres to restore")
	}
	m := dumpRequest.FindStringSubmatch(request)
	if m == nil {
		return refuse(reasonRefused, fmt.Sprintf("%q names no dump: a dump is named like 2026-10-04T00-00-05Z, as status.backup.dumps lists them", request))
	}
	// The set's version, before anything stops.
	switch c := r.checkSet(ctx, z, request, m[1], version); c.verdict {
	case setRefused:
		return refuse(c.reason, c.message)
	case setWaits:
		r.setWaiting(z, c.message)
		if c.ask {
			return restorePlan{ask: request}
		}
		return restorePlan{}
	case setUndecided:
		// What it could not read is said, and read again next pass.
		r.setWaiting(z, c.message)
		return restorePlan{}
	}
	r.endWait(z)
	if copying {
		r.setWaiting(z, "the restore of "+m[1]+" starts once the bundled Postgres has been copied onto its claim")
		return restorePlan{}
	}
	log.FromContext(ctx).Info("restore: stopping the database's clients", "dump", m[1])
	setRestore(z, &zaentrumv1alpha1.RestoreStatus{Request: request, Result: zaentrumv1alpha1.RestoreStopping,
		StartedAt: &now, Message: "restoring " + m[1] + ": stopping the database's clients"})
	return restorePlan{dump: m[1]}
}

// restoreRequest is the restore the resource asks for that has no answer yet,
// or "".
func restoreRequest(z *zaentrumv1alpha1.Zaentrum) string {
	request := strings.TrimSpace(z.GetAnnotations()[zaentrumv1alpha1.RestoreRequestAnnotation])
	if rs := restoreStatus(z); request == "" || (rs != nil && rs.Request == request) {
		return ""
	}
	return request
}

// refuseRestore answers the restore asked for with its refusal: nothing was
// changed, and the request is answered, so it does not start later.
func (r *ZaentrumReconciler) refuseRestore(ctx context.Context, z *zaentrumv1alpha1.Zaentrum, request, reason, msg string) {
	now := r.now()
	r.endWait(z)
	// The ending is kept whole: a cut comes out of the middle.
	msg = clip(msg, maxVerifyMessage-utf8.RuneCountInString(refusalStart+refusalEnding))
	setRestore(z, &zaentrumv1alpha1.RestoreStatus{Request: request, Result: zaentrumv1alpha1.RestoreRefused,
		StartedAt: &now, FinishedAt: &now, Message: refusalStart + msg + refusalEnding})
	if reason != reasonRefused {
		// The cause, which portal-api tells the refusals apart by.
		setCondition(z, condTypeRestore, metav1.ConditionFalse, reason, z.Status.Backup.Restore.Message)
	}
	log.FromContext(ctx).Info("restore: refused", "request", request, "reason", msg)
}

// stepRestore takes this pass's step of the restore in flight, after the
// platform was applied with the database's clients stopped. platform and hooks
// are the pass's render. It reports whether to come back soon.
func (r *ZaentrumReconciler) stepRestore(ctx context.Context, z *zaentrumv1alpha1.Zaentrum, platform, hooks []*unstructured.Unstructured) bool {
	dump, ok := restoring(z)
	if !ok {
		return false
	}
	rs := restoreStatus(z).DeepCopy()
	end := func(result zaentrumv1alpha1.RestoreResult, msg string) bool {
		now := r.now()
		rs.Result, rs.FinishedAt, rs.Message = result, &now, msg
		setRestore(z, rs)
		log.FromContext(ctx).Info("restore: ended", "dump", dump, "result", string(result), "job", rs.Job)
		if result == zaentrumv1alpha1.RestoreSucceeded || result == zaentrumv1alpha1.RestoreFailed {
			// The restored realm holds what was imported or set when the dump
			// was made, and one that failed may have been restored in part;
			// the realm Job brings it in step again, and chino-api names the
			// phone apps' redirect URIs once it has (realm.go). A refusal
			// changed nothing.
			runs, err := r.realmRuns(ctx, z)
			for i := range runs {
				if err == nil {
					_ = r.Delete(ctx, &runs[i], client.PropagationPolicy(metav1.DeletePropagationBackground))
				}
			}
		}
		return false
	}

	switch rs.Result {
	case zaentrumv1alpha1.RestoreStopping:
		if why := r.clientsUp(ctx, z, platform); why != "" {
			rs.Message = "restoring " + dump + ": stopping the database's clients; " + why
			setRestore(z, rs)
			return true
		}
		// Those being deleted among them: one that has not ended may still
		// write, and so may the pod of one that failed (stillWrites).
		jobs, err := r.allBackupJobs(ctx, z)
		if err != nil {
			return true
		}
		running := runningJob(jobs)
		if running == nil {
			running = r.stillWrites(ctx, jobs)
		}
		if running != nil {
			rs.Message = "restoring " + dump + ": waiting for the backup " + running.Name + " to end"
			setRestore(z, rs)
			return true
		}
		// A run that measures the backups' claim holds it too; the restore
		// waits for it, still stopping (storage.go).
		if job := r.backupsMeasuring(ctx, z); job != "" {
			log.FromContext(ctx).Info("restore: waiting for the backups' claim to be measured", "dump", dump, "job", job)
			why := "waiting for " + job + ", which measures the backups' claim, to end"
			if !strings.HasPrefix(job, templates.MeasureJobPrefix) {
				why = "waiting for the backups' claim: " + job
			}
			rs.Message = "restoring " + dump + ": " + why
			setRestore(z, rs)
			return true
		}
		claim := backupClaim(z)
		var pvc corev1.PersistentVolumeClaim
		if err := r.reader().Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: claim}, &pvc); apierrors.IsNotFound(err) {
			return end(zaentrumv1alpha1.RestoreRefused, "refused: there is no claim "+claim+" to restore from; nothing was changed")
		} else if err != nil {
			return true
		}
		hook := templates.RestoreJob(hooks)
		if hook == nil {
			return end(zaentrumv1alpha1.RestoreRefused, "refused: the platform chart renders no restore Job; nothing was changed")
		}
		if err := r.deleteRestoreJobs(ctx, z); err != nil {
			return true
		}
		job, err := r.restoreJob(z, hook)
		if err == nil {
			err = r.Create(ctx, job)
		}
		if err != nil {
			return end(zaentrumv1alpha1.RestoreFailed, "could not start the restore Job: "+err.Error())
		}
		log.FromContext(ctx).Info("restore: started", "dump", dump, "job", job.GetName())
		rs.Result, rs.Job = zaentrumv1alpha1.RestoreRunning, job.GetName()
		rs.Message = fmt.Sprintf("%s restores %s", job.GetName(), dump)
		setRestore(z, rs)
		return true

	default: // Running
		var job batchv1.Job
		err := r.reader().Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: rs.Job}, &job)
		if apierrors.IsNotFound(err) {
			return end(zaentrumv1alpha1.RestoreFailed, fmt.Sprintf("the restore Job %s is gone before it was read: "+
				"the databases may be partly restored; ask for the restore again", rs.Job))
		}
		if err != nil {
			return true
		}
		pods, err := r.runPods(ctx, &job)
		if err != nil {
			return true
		}
		done, failed := jobFinished(&job)
		term := terminated(pods, templates.RestoreContainer)
		// Where the Job brings the identity provider in step too, its second
		// container, the databases are restored once the first has ended well.
		restored := term != nil && term.ExitCode == 0 && hasContainer(&job, templates.IdentityContainer)
		if !done {
			msg := fmt.Sprintf("%s restores %s", job.Name, dump)
			if restored {
				msg = fmt.Sprintf("%s restored %s and brings the identity provider in step", job.Name, dump)
			}
			if hint := waitingHint(pods); hint != "" {
				msg += "; " + hint
			}
			rs.Message = msg
			setRestore(z, rs)
			return true
		}
		msg := ""
		if term != nil {
			msg = strings.TrimSpace(term.Message)
		}
		switch {
		case failed == nil:
			msg = orElse(msg, "restored "+dump)
			if t := terminated(pods, templates.IdentityContainer); t != nil && strings.TrimSpace(t.Message) != "" {
				msg += "; " + strings.TrimSpace(t.Message)
			}
			return end(zaentrumv1alpha1.RestoreSucceeded, msg)
		case term != nil && term.ExitCode == templates.RestoreRefusedExitCode:
			return end(zaentrumv1alpha1.RestoreRefused, orElse(msg, "refused; nothing was changed"))
		case restored:
			// The databases are the dump's, and the operator's jobs may not
			// sign in to the provider: no restore that is done.
			why := strings.TrimSuffix(failed.Reason+": "+failed.Message, ": ")
			if t := terminated(pods, templates.IdentityContainer); t != nil {
				why = orElse(strings.TrimSpace(t.Message), fmt.Sprintf("%s (exit %d)", orElse(t.Reason, "Error"), t.ExitCode))
			}
			return end(zaentrumv1alpha1.RestoreFailed, fmt.Sprintf("%s failed: the databases are restored from %s, "+
				"the identity provider is not in step with this install: %s", job.Name, dump, why))
		default:
			why := msg
			if why == "" {
				why = strings.TrimSuffix(failed.Reason+": "+failed.Message, ": ")
			}
			return end(zaentrumv1alpha1.RestoreFailed, fmt.Sprintf("%s failed: %s", job.Name, why))
		}
	}
}

// terminated is how the container of that name ended, an init container among
// them, or nil when none of the pods has one that has.
func terminated(pods []corev1.Pod, name string) *corev1.ContainerStateTerminated {
	var term *corev1.ContainerStateTerminated
	for i := range pods {
		for _, statuses := range [][]corev1.ContainerStatus{pods[i].Status.InitContainerStatuses, pods[i].Status.ContainerStatuses} {
			for _, cs := range statuses {
				if cs.Name == name && cs.State.Terminated != nil {
					term = cs.State.Terminated
				}
			}
		}
	}
	return term
}

// hasContainer says whether the Job's pods have a container of that name.
func hasContainer(job *batchv1.Job, name string) bool {
	for _, c := range job.Spec.Template.Spec.Containers {
		if c.Name == name {
			return true
		}
	}
	return false
}

// clientsUp says which of the Deployments the render stopped for the restore
// still has a pod, or "" when none has.
func (r *ZaentrumReconciler) clientsUp(ctx context.Context, z *zaentrumv1alpha1.Zaentrum, platform []*unstructured.Unstructured) string {
	var up []string
	for _, o := range platform {
		if o.GetKind() != "Deployment" {
			continue
		}
		if n, found, _ := unstructured.NestedFieldNoCopy(o.Object, "spec", "replicas"); !found || asCount(n) != 0 {
			continue
		}
		labels, _, _ := unstructured.NestedStringMap(o.Object, "spec", "selector", "matchLabels")
		if len(labels) == 0 {
			continue
		}
		var pods corev1.PodList
		if err := r.reader().List(ctx, &pods, client.InNamespace(z.Namespace), client.MatchingLabels(labels)); err != nil {
			up = append(up, o.GetName())
			continue
		}
		if len(pods.Items) > 0 {
			up = append(up, fmt.Sprintf("%s (%d pods)", o.GetName(), len(pods.Items)))
		}
	}
	if len(up) == 0 {
		return ""
	}
	return "still up: " + strings.Join(up, ", ")
}

// asCount reads a replica count as the render left it.
func asCount(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return -1
}

func orElse(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

// restoreJob turns the rendered hook into a restore's Job, as realmJob does a
// realm run's.
func (r *ZaentrumReconciler) restoreJob(z *zaentrumv1alpha1.Zaentrum, hook *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	job := hook.DeepCopy()
	job.SetName(templates.RestoreJobName + "-" + utilrand.String(verifyJobSuffix))
	job.SetNamespace(z.Namespace)
	job.SetResourceVersion("")
	annotations := map[string]string{}
	for k, v := range job.GetAnnotations() {
		if !strings.HasPrefix(k, "helm.sh/") {
			annotations[k] = v
		}
	}
	job.SetAnnotations(annotations)
	lbls := job.GetLabels()
	if lbls == nil {
		lbls = map[string]string{}
	}
	lbls[labelDatabase] = databaseRestore
	job.SetLabels(lbls)
	if err := controllerutil.SetControllerReference(z, job, r.Scheme); err != nil {
		return nil, err
	}
	return job, nil
}

// deleteRestoreJobs removes the restore Jobs this Zaentrum owns: at most the
// latest is kept, for its logs.
func (r *ZaentrumReconciler) deleteRestoreJobs(ctx context.Context, z *zaentrumv1alpha1.Zaentrum) error {
	var jobs batchv1.JobList
	if err := r.reader().List(ctx, &jobs, client.InNamespace(z.Namespace),
		client.MatchingLabels{labelDatabase: databaseRestore}); err != nil {
		return err
	}
	for i := range jobs.Items {
		if !metav1.IsControlledBy(&jobs.Items[i], z) {
			continue
		}
		if err := r.Delete(ctx, &jobs.Items[i], client.PropagationPolicy(metav1.DeletePropagationBackground)); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

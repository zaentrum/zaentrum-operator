package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// restoreRunning takes a restore of aDump to where its Job runs, with a realm
// run from before it.
func restoreRunning(t *testing.T) *backupEnv {
	t.Helper()
	e := newBackupEnv(t, verifyCR())
	e.runningPlatform()
	realm := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "zaentrum-realm-abcde", Namespace: e.z.Namespace,
		Labels: map[string]string{labelRealm: realmRun}}}
	require.NoError(t, controllerRef(e, realm))
	require.NoError(t, e.c.Create(context.Background(), realm))
	e.askRestore(aDump)
	_, _ = e.restorePass(false)
	e.stopClients()
	_, _ = e.restorePass(false)
	require.Equal(t, zaentrumv1alpha1.RestoreRunning, e.z.Status.Backup.Restore.Result)
	return e
}

// restorePod is the restore Job's pod as the kubelet reports it: how its two
// containers ended, the first an init container; nil for one that has not.
func (e *backupEnv) restorePod(restore, identity *corev1.ContainerStateTerminated) {
	e.t.Helper()
	job := e.z.Status.Backup.Restore.Job
	status := func(name string, term *corev1.ContainerStateTerminated) []corev1.ContainerStatus {
		s := corev1.ContainerStatus{Name: name}
		if term != nil {
			s.State.Terminated = term
		} else {
			s.State.Running = &corev1.ContainerStateRunning{}
		}
		return []corev1.ContainerStatus{s}
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: job + "-x", Namespace: e.z.Namespace,
		Labels: map[string]string{batchv1.JobNameLabel: job}},
		Status: corev1.PodStatus{InitContainerStatuses: status(templates.RestoreContainer, restore),
			ContainerStatuses: status(templates.IdentityContainer, identity)}}
	require.NoError(e.t, client.IgnoreNotFound(e.c.Delete(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace}})))
	require.NoError(e.t, e.c.Create(context.Background(), pod))
}

func (e *backupEnv) endRestoreJob(cond batchv1.JobCondition) {
	e.t.Helper()
	ctx := context.Background()
	var job batchv1.Job
	require.NoError(e.t, e.c.Get(ctx, types.NamespacedName{Namespace: e.z.Namespace, Name: e.z.Status.Backup.Restore.Job}, &job))
	cond.Status = corev1.ConditionTrue
	job.Status.Conditions = []batchv1.JobCondition{cond}
	require.NoError(e.t, e.c.Status().Update(ctx, &job))
}

// R.C13: a restore is done once the identity provider is in step too, and says
// what was; meanwhile it says that it does it, with the clients stopped.
func TestRC13ARestoreEndsWithTheIdentityProviderInStep(t *testing.T) {
	e := restoreRunning(t)
	restored := &corev1.ContainerStateTerminated{Message: "restored chino, katalog, keycloak, portal from " + aDump}
	job := e.z.Status.Backup.Restore.Job

	e.restorePod(nil, nil)
	_, inFlight := e.restorePass(false)
	assert.True(t, inFlight)
	assert.Equal(t, job+" restores "+aDump, e.z.Status.Backup.Restore.Message)

	e.restorePod(restored, nil)
	dump, inFlight := e.restorePass(false)
	assert.True(t, inFlight)
	assert.Equal(t, aDump, dump, "the clients stay stopped, the provider among them")
	assert.Equal(t, zaentrumv1alpha1.RestoreRunning, e.z.Status.Backup.Restore.Result)
	assert.Equal(t, job+" restored "+aDump+" and brings the identity provider in step", e.z.Status.Backup.Restore.Message)

	e.restorePod(restored, &corev1.ContainerStateTerminated{Message: "the identity provider is in step: set the secret of zaentrum-manager\n"})
	e.endRestoreJob(batchv1.JobCondition{Type: batchv1.JobComplete})
	_, inFlight = e.restorePass(false)
	assert.False(t, inFlight)
	rs := e.z.Status.Backup.Restore
	assert.Equal(t, zaentrumv1alpha1.RestoreSucceeded, rs.Result)
	assert.Equal(t, "restored chino, katalog, keycloak, portal from "+aDump+"; the identity provider is in step: set the secret of zaentrum-manager", rs.Message)
}

// R.C13: databases restored and a provider that is not in step are a restore
// that failed, with the step's cause; the clients start again, the realm Job
// runs again, and the same dump can be asked for again. A refusal stays one.
func TestRC13ARestoreFailsWhereTheIdentityProviderIsNotInStep(t *testing.T) {
	restored := &corev1.ContainerStateTerminated{Message: "restored chino, katalog, keycloak, portal from " + aDump}
	const start = " failed: the databases are restored from " + aDump + ", the identity provider is not in step with this install: "
	for name, c := range map[string]struct {
		identity *corev1.ContainerStateTerminated
		cond     batchv1.JobCondition
		why      string
	}{
		"the step says why": {&corev1.ContainerStateTerminated{ExitCode: 1, Message: "the realm zaentrum of the set has no client zaentrum-manager"},
			batchv1.JobCondition{Reason: "BackoffLimitExceeded"}, "the realm zaentrum of the set has no client zaentrum-manager"},
		"the step was killed": {&corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"},
			batchv1.JobCondition{Reason: "BackoffLimitExceeded"}, "OOMKilled (exit 137)"},
		"the Job's time was over": {nil, batchv1.JobCondition{Reason: "DeadlineExceeded", Message: "Job was active longer than specified deadline"},
			"DeadlineExceeded: Job was active longer than specified deadline"},
	} {
		t.Run(name, func(t *testing.T) {
			e := restoreRunning(t)
			job := e.z.Status.Backup.Restore.Job
			e.restorePod(restored, c.identity)
			c.cond.Type = batchv1.JobFailed
			e.endRestoreJob(c.cond)
			_, inFlight := e.restorePass(false)
			assert.False(t, inFlight)
			rs := e.z.Status.Backup.Restore
			assert.Equal(t, zaentrumv1alpha1.RestoreFailed, rs.Result)
			assert.Equal(t, job+start+c.why, rs.Message)
			assert.Equal(t, metav1.ConditionFalse, restoreCondition(e.z).Status)
			assert.Equal(t, "Failed", restoreCondition(e.z).Reason)
			var realm batchv1.JobList
			require.NoError(t, e.c.List(context.Background(), &realm, client.InNamespace(e.z.Namespace), client.MatchingLabels{labelRealm: realmRun}))
			assert.Empty(t, realm.Items, "the realm Job runs again")

			dump, _ := e.restorePass(false)
			assert.Empty(t, dump, "the clients start again")
			e.askRestore(aDump + "#again")
			dump, inFlight = e.restorePass(false)
			assert.Equal(t, aDump, dump)
			assert.True(t, inFlight)
		})
	}
	t.Run("a refusal by the first container", func(t *testing.T) {
		e := restoreRunning(t)
		e.restorePod(&corev1.ContainerStateTerminated{ExitCode: templates.RestoreRefusedExitCode, Message: "refused: it is not whole; nothing was changed"}, nil)
		e.endRestoreJob(batchv1.JobCondition{Type: batchv1.JobFailed, Reason: "BackoffLimitExceeded"})
		_, _ = e.restorePass(false)
		assert.Equal(t, zaentrumv1alpha1.RestoreRefused, e.z.Status.Backup.Restore.Result)
		assert.Equal(t, "refused: it is not whole; nothing was changed", e.z.Status.Backup.Restore.Message)
	})
}

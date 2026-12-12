package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

const (
	ownRedirect     = "io.github.zaentrum.chino:/oauth/callback"
	earlierRedirect = "cloud.nalet.chino:/oauth/callback"
	forkRedirect    = "org.example.films:/oauth/callback"
)

// redirectsEnv is a platform taken through whole passes, and what its
// chino-api names.
type redirectsEnv struct{ *platformEnv }

func (e redirectsEnv) api() *appsv1.Deployment {
	e.t.Helper()
	var dep appsv1.Deployment
	require.NoError(e.t, e.c.Get(context.Background(), types.NamespacedName{Namespace: e.key.Namespace, Name: chinoAPI}, &dep))
	return &dep
}

// named is the list chino-api runs with; nil where it has no variable, and an
// empty variable fails the test.
func (e redirectsEnv) named() []string {
	e.t.Helper()
	for _, v := range e.api().Spec.Template.Spec.Containers[0].Env {
		if v.Name == mobileRedirectsEnv {
			require.NotEmpty(e.t, v.Value, "nothing to name: no variable")
			return strings.Split(v.Value, ",")
		}
	}
	return nil
}

// before makes chino-api what an operator from before 3.C21 applied, with no
// run of the realm Job left.
func (e redirectsEnv) before() {
	e.t.Helper()
	ctx := context.Background()
	dep := e.api()
	var env []corev1.EnvVar
	for _, v := range dep.Spec.Template.Spec.Containers[0].Env {
		if v.Name != mobileRedirectsEnv {
			env = append(env, v)
		}
	}
	dep.Spec.Template.Spec.Containers[0].Env = env
	require.NoError(e.t, e.c.Update(ctx, dep))
	e.forget()
}

// runs are the realm Job's, newest first.
func (e redirectsEnv) runs() []batchv1.Job {
	e.t.Helper()
	jobs, err := e.r.realmRuns(context.Background(), e.zaentrum())
	require.NoError(e.t, err)
	return jobs
}

// forget removes the realm Job's runs, as the cluster does a day after.
func (e redirectsEnv) forget() {
	e.t.Helper()
	for _, j := range e.runs() {
		require.NoError(e.t, e.c.Delete(context.Background(), &j))
	}
}

// keycloakUp has Keycloak answer, so that the next pass starts a run.
func (e redirectsEnv) keycloakUp() {
	e.t.Helper()
	ctx := context.Background()
	var dep appsv1.Deployment
	require.NoError(e.t, e.c.Get(ctx, types.NamespacedName{Namespace: e.key.Namespace, Name: keycloakDeployment}, &dep))
	dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
	require.NoError(e.t, e.c.Status().Update(ctx, &dep))
}

// end ends the latest run.
func (e redirectsEnv) end(ok bool) {
	e.t.Helper()
	runs := e.runs()
	require.NotEmpty(e.t, runs)
	cond := batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(e.clock)}
	if !ok {
		cond.Type = batchv1.JobFailed
	}
	runs[0].Status.Conditions = append(runs[0].Status.Conditions, cond)
	require.NoError(e.t, e.c.Status().Update(context.Background(), &runs[0]))
}

// 3.C21: chino-api names the phone apps' redirect URIs once the realm has
// them: not before the realm Job ran, not while it runs, not when it failed,
// and from the pass after it succeeded. On a new install too: the realm import
// skips a realm that exists, as one made anew over an old database finds it.
func Test3C21ARedirectIsNamedOnceTheRealmHasIt(t *testing.T) {
	e := redirectsEnv{newPlatformEnv(t, verifyCR(), nil)}
	e.reconcile()
	assert.Nil(t, e.named(), "a new install: its realm may be one that exists")
	e.keycloakUp()
	e.reconcile()
	require.Len(t, e.runs(), 1)
	assert.Nil(t, e.named(), "a new install: the run is in flight")
	e.end(true)
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "a new install: the realm has them")

	e.before()
	e.reconcile()
	assert.Nil(t, e.named(), "updated: the realm has not run")

	e.keycloakUp()
	e.reconcile()
	require.Len(t, e.runs(), 1)
	e.reconcile()
	assert.Nil(t, e.named(), "the run is in flight")

	e.end(false)
	e.reconcile()
	assert.Nil(t, e.named(), "the run failed")

	e.clock = e.clock.Add(realmRetryAfter)
	e.reconcile()
	require.Len(t, e.runs(), 1)
	e.end(true)
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "the realm has them")

	// The runs are kept for a day: between two of them chino-api stays as it
	// is, and doesn't roll.
	e.forget()
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "no run left, and nothing changed")
}

// endRestore ends the restore's Job with exit as the Job controller and the
// kubelet do: 0 restored, templates.RestoreRefusedExitCode refused, else
// failed.
func (e redirectsEnv) endRestore(exit int32) {
	e.t.Helper()
	ctx := context.Background()
	z := e.zaentrum()
	require.NotNil(e.t, z.Status.Backup)
	require.NotNil(e.t, z.Status.Backup.Restore)
	var job batchv1.Job
	require.NoError(e.t, e.c.Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: z.Status.Backup.Restore.Job}, &job))
	cond := batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}
	if exit != 0 {
		cond = batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}
	}
	job.Status.Conditions = []batchv1.JobCondition{cond}
	require.NoError(e.t, e.c.Status().Update(ctx, &job))
	require.NoError(e.t, e.c.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: job.Name + "-x", Namespace: z.Namespace,
		Labels: map[string]string{batchv1.JobNameLabel: job.Name}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: templates.RestoreContainer,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exit}}}}}}))
}

// 3.C21: a restore brings back the realm of its dump, which may lack a URI
// added since, and one that failed may have restored it in part. While it is
// in flight chino-api names none, so afterwards none counts as named already:
// they come back with the realm run after it. A refusal changed nothing, and
// they come back at once.
func Test3C21AfterARestoreARedirectWaitsForTheRealmRun(t *testing.T) {
	for name, c := range map[string]struct {
		exit   int32
		result zaentrumv1alpha1.RestoreResult
	}{
		"restored": {0, zaentrumv1alpha1.RestoreSucceeded},
		"failed":   {1, zaentrumv1alpha1.RestoreFailed},
		"refused":  {templates.RestoreRefusedExitCode, zaentrumv1alpha1.RestoreRefused},
	} {
		t.Run(name, func(t *testing.T) {
			e := redirectsEnv{newPlatformEnv(t, verifyCR(), nil)}
			e.reconcile()
			e.keycloakUp()
			e.reconcile()
			e.end(true)
			e.reconcile()
			require.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "the realm has them")

			e.listOnClaim(aDump)
			e.change(func(z *zaentrumv1alpha1.Zaentrum) {
				z.Annotations = map[string]string{zaentrumv1alpha1.RestoreRequestAnnotation: aDump}
			})
			e.clock = e.clock.Add(time.Minute)
			e.reconcile()
			require.Equal(t, "Restoring", e.zaentrum().Status.Phase)
			assert.Nil(t, e.named(), "while the restore is in flight")

			e.endRestore(c.exit)
			e.clock = e.clock.Add(time.Minute)
			e.reconcile()
			require.Equal(t, c.result, e.zaentrum().Status.Backup.Restore.Result)
			assert.Nil(t, e.named(), "the pass that reads the end")
			if c.result == zaentrumv1alpha1.RestoreRefused {
				require.Len(t, e.runs(), 1, "refused: the realm's run stays")
				e.clock = e.clock.Add(time.Minute)
				e.reconcile()
				assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "refused: nothing was changed")
				return
			}
			assert.Empty(t, e.runs(), "the realm runs again over the restored realm")

			e.clock = e.clock.Add(time.Minute)
			e.reconcile()
			assert.Equal(t, int32(1), *e.api().Spec.Replicas, "chino-api runs again")
			assert.Nil(t, e.named(), "the realm has not run since")
			if len(e.runs()) == 0 {
				e.keycloakUp()
				e.reconcile()
			}
			require.Len(t, e.runs(), 1)
			assert.Nil(t, e.named(), "the run is in flight")
			e.end(true)
			e.reconcile()
			assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "the realm has them again")
		})
	}
}

// 3.C21: a fork's redirect URI added later waits for its run, and those
// chino-api names already stay meanwhile. One taken off goes at once.
func Test3C21AForksRedirectWaitsForItsOwnRun(t *testing.T) {
	e := redirectsEnv{newPlatformEnv(t, verifyCR(), nil)}
	e.reconcile()
	e.keycloakUp()
	e.reconcile()
	e.end(true)
	e.reconcile()

	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Identity.MobileRedirectURIs = []string{forkRedirect} })
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "the last run was of the list before")
	e.end(true)
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect, forkRedirect}, e.named())

	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Identity.MobileRedirectURIs = nil })
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "taken off at once")
}

// 3.C21: what the admin says is registered, at an external provider or for a
// client of their own in the bundled realm, waits for no run: the realm Job
// writes neither.
func Test3C21WhatTheAdminSaysIsNamedAtOnce(t *testing.T) {
	for name, edit := range map[string]func(*zaentrumv1alpha1.Zaentrum){
		"external": func(z *zaentrumv1alpha1.Zaentrum) {
			z.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
			z.Spec.Identity.Issuer = "https://sso.example.org/realms/example"
		},
		"a client of their own": func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Identity.MobileClientID = "pocket" },
	} {
		z := verifyCR()
		edit(z)
		e := redirectsEnv{newPlatformEnv(t, z, nil)}
		e.reconcile()
		assert.Nil(t, e.named(), name)
		e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Identity.MobileRedirectURIs = []string{ownRedirect} })
		e.reconcile()
		assert.Equal(t, []string{ownRedirect}, e.named(), name)
	}
}

// 3.C21: a pass that can't read chino-api applies nothing and comes back: it
// neither names a redirect on a guess nor takes one away.
func Test3C21AChinoAPIThatCannotBeReadDefersTheApply(t *testing.T) {
	e := redirectsEnv{newPlatformEnv(t, verifyCR(), nil)}
	e.reconcile()
	e.keycloakUp()
	e.reconcile()
	e.end(true)
	e.reconcile()
	require.Equal(t, []string{ownRedirect, earlierRedirect}, e.named())
	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Identity.MobileRedirectURIs = []string{forkRedirect} })
	failRead := false
	e.c = interceptor.NewClient(e.c, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*appsv1.Deployment); ok && failRead && key.Name == chinoAPI {
			return apierrors.NewServiceUnavailable("the API server is busy")
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	e.r.Client = e.c
	failRead = true
	before := e.zaentrum().ResourceVersion
	res, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: e.key})
	require.NoError(t, err)
	assert.Positive(t, res.RequeueAfter)
	assert.Equal(t, before, e.zaentrum().ResourceVersion, "the pass wrote nothing")
	failRead = false
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named())
}

// 3.C21: a pass that can't list the realm's runs applies nothing and comes
// back: it neither names a redirect the realm may lack nor takes one away.
func Test3C21ThatTheRealmsRunsCannotBeListedDefersTheApply(t *testing.T) {
	e := redirectsEnv{newPlatformEnv(t, verifyCR(), nil)}
	e.reconcile()
	e.keycloakUp()
	e.reconcile()
	e.end(true)
	e.reconcile()
	require.Equal(t, []string{ownRedirect, earlierRedirect}, e.named())
	e.change(func(z *zaentrumv1alpha1.Zaentrum) { z.Spec.Identity.MobileRedirectURIs = []string{forkRedirect} })

	failList := true
	e.refuse(func(verb string, obj any, opts *client.ListOptions) error {
		if _, jobs := obj.(*batchv1.JobList); failList && verb == "list" && jobs && opts.LabelSelector != nil &&
			strings.Contains(opts.LabelSelector.String(), labelRealm) {
			return apierrors.NewServiceUnavailable("the API server is busy")
		}
		return nil
	})
	before := e.zaentrum().ResourceVersion
	res, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: e.key})
	require.NoError(t, err)
	assert.Positive(t, res.RequeueAfter)
	assert.Equal(t, before, e.zaentrum().ResourceVersion, "the pass wrote nothing")
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "nothing named on a guess, nothing taken away")

	failList = false
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, e.named(), "listed again: the fork's waits for its run")
	e.end(true)
	e.reconcile()
	assert.Equal(t, []string{ownRedirect, earlierRedirect, forkRedirect}, e.named())
}

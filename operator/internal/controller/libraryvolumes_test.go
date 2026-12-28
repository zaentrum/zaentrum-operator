package controller

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/addon"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// Change L.C4 of the specification: further volumes for the libraries.

func volumesOf(pairs ...string) []zaentrumv1alpha1.LibraryVolume {
	var out []zaentrumv1alpha1.LibraryVolume
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, zaentrumv1alpha1.LibraryVolume{Name: pairs[i], ClaimName: pairs[i+1]})
	}
	return out
}

// A volume is mounted while every workload could mount its claim; any other is
// left out, and the condition names it.
func TestLC4OnlyAClaimEveryWorkloadCanMountIsMounted(t *testing.T) {
	claim := func(name string, mut func(c *corev1.PersistentVolumeClaim)) client.Object {
		c := boundClaim(name)
		c.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}
		if mut != nil {
			mut(c)
		}
		return c
	}
	block := corev1.PersistentVolumeBlock
	now := metav1.Now()
	claims := []client.Object{
		claim("good", nil),
		claim("one-node", func(c *corev1.PersistentVolumeClaim) {
			c.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		}),
		claim("waits", func(c *corev1.PersistentVolumeClaim) { c.Status.Phase = corev1.ClaimPending }),
		claim("new", func(c *corev1.PersistentVolumeClaim) { c.Status.Phase = "" }),
		claim("lost", func(c *corev1.PersistentVolumeClaim) { c.Status.Phase = corev1.ClaimLost }),
		claim("going", func(c *corev1.PersistentVolumeClaim) {
			c.DeletionTimestamp, c.Finalizers = &now, []string{"kubernetes.io/pvc-protection"}
		}),
		claim("block", func(c *corev1.PersistentVolumeClaim) { c.Spec.VolumeMode = &block }),
		claim("one-pod", func(c *corev1.PersistentVolumeClaim) {
			c.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOncePod}
		}),
		claim("read-only", func(c *corev1.PersistentVolumeClaim) {
			c.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany}
		}),
		claim("read-and-write", func(c *corev1.PersistentVolumeClaim) {
			c.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany, corev1.ReadWriteOnce}
		}),
		claim("once-ours", func(c *corev1.PersistentVolumeClaim) {
			c.Labels = map[string]string{templates.LabelPlatform: "zaentrum"}
		}),
		claim("addons", func(c *corev1.PersistentVolumeClaim) {
			c.Labels = map[string]string{addon.LabelAddon: "example"}
		}),
		// A claim of the name in another namespace is no claim of the platform's.
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "elsewhere", Namespace: "other"},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}},
	}
	for name, c := range map[string]struct {
		listed, mounted []zaentrumv1alpha1.LibraryVolume
		status          metav1.ConditionStatus // "": no condition
		reason, says    string
	}{
		"none listed": {},
		"mounted, by name": {listed: volumesOf("films", "one-node", "archive", "good"), mounted: volumesOf("archive", "good", "films", "one-node"),
			status: metav1.ConditionTrue, reason: "Mounted", says: "mounted: archive, films"},
		"one not there": {listed: volumesOf("archive", "gone", "films", "good"), mounted: volumesOf("films", "good"),
			status: metav1.ConditionFalse, reason: "ClaimNotFound", says: "left out: claim gone of volume archive is not there. Mounted: films"},
		"none there": {listed: volumesOf("a", "gone", "b", "elsewhere"),
			status: metav1.ConditionFalse, reason: "ClaimNotFound", says: "left out: claim gone of volume a is not there; claim elsewhere of volume b is not there"},
		"not bound": {listed: volumesOf("a", "waits"), status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim waits of volume a is Pending: bind it first, with a pod of its own if its class binds on first use"},
		"no phase yet": {listed: volumesOf("a", "new"), status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim new of volume a is Pending: bind it first, with a pod of its own if its class binds on first use"},
		"read only": {listed: volumesOf("a", "read-only", "b", "read-and-write"), mounted: volumesOf("b", "read-and-write"),
			status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim read-only of volume a is ReadOnlyMany: name one that can be written. Mounted: b"},
		"one the operator made": {listed: volumesOf("a", "once-ours"), status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim once-ours of volume a is the platform's own: name another claim"},
		"an addon's": {listed: volumesOf("a", "addons"), status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim addons of volume a is the addon example's: name another claim"},
		"lost":          {listed: volumesOf("a", "lost"), status: metav1.ConditionFalse, reason: "ClaimNotFound", says: "left out: claim lost of volume a has lost its volume"},
		"being deleted": {listed: volumesOf("a", "going"), status: metav1.ConditionFalse, reason: "ClaimNotFound", says: "left out: claim going of volume a is being deleted"},
		"a block device": {listed: volumesOf("a", "block"), status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim block of volume a is a block device"},
		"for one pod": {listed: volumesOf("a", "one-pod"), status: metav1.ConditionFalse, reason: "ClaimNotFound",
			says: "left out: claim one-pod of volume a is ReadWriteOncePod, for one pod alone"},
		"a claim twice, and the library's own": {listed: volumesOf("a", "good", "b", "good", "c", "media"), mounted: volumesOf("a", "good"),
			status: metav1.ConditionFalse, reason: "ClaimNotFound", says: "left out: claim good of volume b is mounted already; claim media of volume c is the platform's own (media library): name another claim. Mounted: a"},
	} {
		t.Run(name, func(t *testing.T) {
			z := verifyCR()
			z.Spec.Storage.LibraryVolumes = c.listed
			// The condition of a pass before, when volumes were listed.
			setCondition(z, condTypeLibraryVolumes, metav1.ConditionTrue, "Mounted", "mounted: before")
			objs := make([]client.Object, 0, len(claims))
			for _, o := range claims {
				objs = append(objs, o.DeepCopyObject().(client.Object))
			}
			r := tlsReconciler(t, false, objs...)
			mounted, err := r.planLibraryVolumes(context.Background(), z, "postgres-data")
			require.NoError(t, err)
			assert.Equal(t, c.mounted, mounted)
			cond := meta.FindStatusCondition(z.Status.Conditions, condTypeLibraryVolumes)
			if c.status == "" {
				assert.Nil(t, cond)
				return
			}
			require.NotNil(t, cond)
			assert.Equal(t, []string{string(c.status), c.reason, c.says}, []string{string(cond.Status), cond.Reason, cond.Message})
		})
	}
}

// Every claim the platform keeps its own data on is left out, bound and
// writable as it is, and the condition says what it holds.
func TestLC4AClaimOfThePlatformsIsLeftOut(t *testing.T) {
	for claim, holds := range map[string]string{
		"media": "media library", "postgres-data": "database", "my-database": "database", "old-database": "database",
		"backups": "backups", "my-dumps": "backups", "my-events": "event broker",
	} {
		t.Run(claim, func(t *testing.T) {
			z := verifyCR()
			z.Spec.Storage.KafkaPVC = "my-events"
			z.Spec.Storage.Postgres.ClaimName = "my-database"
			z.Spec.Backup.ClaimName = "my-dumps"
			z.Spec.Storage.LibraryVolumes = volumesOf("a", claim)
			mounted, err := tlsReconciler(t, false, boundClaim(claim)).planLibraryVolumes(context.Background(), z, "old-database")
			require.NoError(t, err)
			assert.Empty(t, mounted)
			cond := meta.FindStatusCondition(z.Status.Conditions, condTypeLibraryVolumes)
			require.NotNil(t, cond)
			assert.Equal(t, metav1.ConditionFalse, cond.Status)
			assert.Equal(t, "left out: claim "+claim+" of volume a is the platform's own ("+holds+"): name another claim", cond.Message)
		})
	}
}

// Through Reconcile: a claim that is not there leaves every workload as it was
// and the pass goes on; once it is there the next pass mounts it; while it
// cannot be read nothing changes; and once it goes it is taken out again.
func TestLC4ReconcileFollowsTheClaim(t *testing.T) {
	clock := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	z := verifyCR()
	z.Spec.Storage.LibraryVolumes = volumesOf("archive", "media-archive")
	r, c := reconcileEnv(t, z, &clock)
	refuse := false
	r.APIReader = interceptor.NewClient(c, interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if refuse && key.Name == "media-archive" {
				return errors.New("the API server is away")
			}
			return cl.Get(ctx, key, obj, opts...)
		}})
	ctx := context.Background()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: verifyNS, Name: "zaentrum"}}
	pass := func() (roots, condition string) {
		t.Helper()
		_, err := r.Reconcile(ctx, req)
		require.NoError(t, err)
		var dep appsv1.Deployment
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: verifyNS, Name: "chino-stream"}, &dep))
		for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
			if e.Name == "MEDIA_ROOT" {
				roots = e.Value
			}
		}
		var got zaentrumv1alpha1.Zaentrum
		require.NoError(t, c.Get(ctx, req.NamespacedName, &got))
		if cond := meta.FindStatusCondition(got.Status.Conditions, condTypeLibraryVolumes); cond != nil {
			condition = cond.Reason
		}
		applied := meta.FindStatusCondition(got.Status.Conditions, condTypeApplied)
		require.NotNil(t, applied)
		assert.Equal(t, metav1.ConditionTrue, applied.Status)
		return roots, condition
	}
	const one, two = "/var/lib/katalog", "/var/lib/katalog:/var/lib/katalog-volumes/archive"

	roots, condition := pass()
	assert.Equal(t, []string{one, "ClaimNotFound"}, []string{roots, condition}, "no claim")

	require.NoError(t, c.Create(ctx, boundClaim("media-archive")))
	roots, condition = pass()
	assert.Equal(t, []string{two, "Mounted"}, []string{roots, condition}, "the claim is there")

	refuse = true
	roots, condition = pass()
	assert.Equal(t, []string{two, "Mounted"}, []string{roots, condition}, "the claim cannot be read")
	refuse = false

	require.NoError(t, c.Delete(ctx, boundClaim("media-archive")))
	roots, condition = pass()
	assert.Equal(t, []string{one, "ClaimNotFound"}, []string{roots, condition}, "the claim is gone")
}

// Through Reconcile: once a volume is mounted the catalog's running rolling
// update is dropped before the apply that names Recreate, so the apply goes
// through where another field manager co-owns it. The fake refuses the two
// together, as the API server does with what server-side apply would keep.
func TestTheRollingUpdateGoesBeforeTheApplyThatNamesRecreate(t *testing.T) {
	const catalog = "katalog-manager-api"
	clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	z := verifyCR()
	z.Spec.Storage.LibraryVolumes = volumesOf("archive", "media-archive")
	surge := intstr.FromInt32(1)
	rolling := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: catalog, Namespace: verifyNS},
		Spec: appsv1.DeploymentSpec{Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{MaxSurge: &surge}}}}
	r, c := reconcileEnv(t, z, &clock, boundClaim("media-archive"), rolling)
	key := types.NamespacedName{Namespace: verifyNS, Name: catalog}
	r.Client = interceptor.NewClient(c, interceptor.Funcs{
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if patch.Type() == types.ApplyPatchType && obj.GetName() == catalog &&
				obj.GetObjectKind().GroupVersionKind().Kind == "Deployment" {
				var live appsv1.Deployment
				if err := cl.Get(ctx, key, &live); err == nil && live.Spec.Strategy.RollingUpdate != nil {
					return errors.New("spec.strategy.rollingUpdate: Forbidden: may not be specified when strategy type is 'Recreate'")
				}
			}
			return cl.Patch(ctx, obj, patch, opts...)
		}})

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: verifyNS, Name: "zaentrum"}})
	require.NoError(t, err)
	var dep appsv1.Deployment
	require.NoError(t, c.Get(context.Background(), key, &dep))
	assert.Equal(t, appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}, dep.Spec.Strategy)
}

// rollingDeployment is a Deployment as it runs before further volumes: rolled.
func rollingDeployment(name string) *appsv1.Deployment {
	surge := intstr.FromInt32(1)
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: verifyNS},
		Spec: appsv1.DeploymentSpec{Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{MaxSurge: &surge}}}}
}

// mergesDeployments records the merge patches of Deployments, which only the
// step before the apply sends, and refuses them with refuse when that is set.
func mergesDeployments(c client.WithWatch, names *[]string, refuse error) client.WithWatch {
	return interceptor.NewClient(c, interceptor.Funcs{
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*appsv1.Deployment); ok && patch.Type() == types.MergePatchType {
				*names = append(*names, obj.GetName())
				if refuse != nil {
					return refuse
				}
			}
			return cl.Patch(ctx, obj, patch, opts...)
		}})
}

// The step before the apply patches the catalog's running Deployment and no
// other, however they are rolled, and once: a pass over what is by Recreate
// already sends nothing.
func TestOnlyTheCatalogsRollingUpdateIsTakenOffAndOnce(t *testing.T) {
	clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	z := verifyCR()
	z.Spec.Storage.LibraryVolumes = volumesOf("archive", "media-archive")
	r, c := reconcileEnv(t, z, &clock, boundClaim("media-archive"),
		rollingDeployment("katalog-manager-api"), rollingDeployment("chino-stream"))
	var patched []string
	r.Client = mergesDeployments(c, &patched, nil)
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: verifyNS, Name: "zaentrum"}}
	_, err := r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, []string{"katalog-manager-api"}, patched, "the first pass")

	patched = nil
	_, err = r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	assert.Empty(t, patched, "the second pass")
}

// A pass that cannot read the catalog's Deployment, or cannot patch it, ends
// with that error: it does not go on to an apply the API server would refuse.
func TestTheStepBeforeTheApplyEndsThePassOnAnError(t *testing.T) {
	const catalog = "katalog-manager-api"
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: verifyNS, Name: "zaentrum"}}
	pass := func(t *testing.T, set func(r *ZaentrumReconciler, c client.WithWatch)) error {
		t.Helper()
		clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		z := verifyCR()
		z.Spec.Storage.LibraryVolumes = volumesOf("archive", "media-archive")
		r, c := reconcileEnv(t, z, &clock, boundClaim("media-archive"), rollingDeployment(catalog))
		set(r, c)
		_, err := r.Reconcile(context.Background(), req)
		return err
	}
	t.Run("unreadable", func(t *testing.T) {
		err := pass(t, func(r *ZaentrumReconciler, c client.WithWatch) {
			r.APIReader = interceptor.NewClient(c, interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*appsv1.Deployment); ok && key.Name == catalog {
						return errors.New("the API server is away")
					}
					return cl.Get(ctx, key, obj, opts...)
				}})
		})
		assert.ErrorContains(t, err, "read Deployment "+catalog+": the API server is away")
	})
	t.Run("refused", func(t *testing.T) {
		var patched []string
		err := pass(t, func(r *ZaentrumReconciler, c client.WithWatch) {
			r.Client = mergesDeployments(c, &patched, errors.New("refused by a webhook"))
		})
		assert.ErrorContains(t, err, "update Deployment "+catalog+" by Recreate: refused by a webhook")
	})
}

// Taking the last volume out updates side by side, on purpose: the new instance
// has no access to that storage, and an old one that hangs on it could never
// end, so waiting for it would keep the catalog down.
func TestTakingTheLastVolumeOutUpdatesSideBySide(t *testing.T) {
	for how, takeOut := range map[string]func(t *testing.T, c client.WithWatch, key types.NamespacedName){
		"taken off the list": func(t *testing.T, c client.WithWatch, key types.NamespacedName) {
			var z zaentrumv1alpha1.Zaentrum
			require.NoError(t, c.Get(context.Background(), key, &z))
			z.Spec.Storage.LibraryVolumes = nil
			require.NoError(t, c.Update(context.Background(), &z))
		},
		"claim gone": func(t *testing.T, c client.WithWatch, _ types.NamespacedName) {
			require.NoError(t, c.Delete(context.Background(), boundClaim("media-archive")))
		},
	} {
		t.Run(how, func(t *testing.T) {
			clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
			z := verifyCR()
			z.Spec.Storage.LibraryVolumes = volumesOf("archive", "media-archive")
			r, c := reconcileEnv(t, z, &clock, boundClaim("media-archive"))
			req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: verifyNS, Name: "zaentrum"}}
			catalog := func() (appsv1.DeploymentStrategyType, int) {
				t.Helper()
				_, err := r.Reconcile(context.Background(), req)
				require.NoError(t, err)
				var dep appsv1.Deployment
				require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: verifyNS, Name: "katalog-manager-api"}, &dep))
				further := 0
				for _, v := range dep.Spec.Template.Spec.Volumes {
					if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "media-archive" {
						further++
					}
				}
				return dep.Spec.Strategy.Type, further
			}
			strategy, further := catalog()
			assert.Equal(t, appsv1.RecreateDeploymentStrategyType, strategy)
			assert.Equal(t, 1, further)

			takeOut(t, c, req.NamespacedName)
			strategy, further = catalog()
			assert.Equal(t, appsv1.RollingUpdateDeploymentStrategyType, strategy, "the update that drops the volume")
			assert.Zero(t, further, "the new instance has no access to that storage")
		})
	}
}

// The schema holds a volume's name and claim to what the chart takes.
func TestLC4TheSchemaOfAVolume(t *testing.T) {
	versions, _ := dig(zaentrumCRDSpec(t, canonicalCRD), "versions").([]any)
	field := dig(versions[0], "schema", "openAPIV3Schema", "properties", "spec", "properties", "storage", "properties", "libraryVolumes")
	require.NotNil(t, field)
	assert.EqualValues(t, 8, dig(field, "maxItems"))
	assert.Equal(t, []any{"name"}, dig(field, "x-kubernetes-list-map-keys"), "each name once")
	assert.Equal(t, []any{map[string]any{"message": "each claim is listed once",
		"rule": "self.all(v, self.exists_one(w, w.claimName == v.claimName))"}}, dig(field, "x-kubernetes-validations"))
	assert.ElementsMatch(t, []any{"name", "claimName"}, dig(field, "items", "required"))

	name := dig(field, "items", "properties", "name")
	assert.EqualValues(t, 30, dig(name, "maxLength"))
	pattern, _ := dig(name, "pattern").(string)
	require.NotEmpty(t, pattern)
	re := regexp.MustCompile(pattern)
	for _, ok := range []string{"a", "archive", "films-2", strings.Repeat("a", 30), strings.Repeat("a", 29) + "9"} {
		assert.True(t, re.MatchString(ok), ok)
	}
	for _, bad := range []string{"", "2films", "-a", "fast-", "Films", "a_b", "a/b", "..", "a.b", "a b", "a\n"} {
		assert.False(t, re.MatchString(bad), "%q", bad)
	}
	for _, f := range []string{"name", "claimName"} {
		rules, _ := dig(field, "items", "properties", f, "x-kubernetes-validations").([]any)
		require.Len(t, rules, 1, f)
		assert.Equal(t, "self != 'media'", dig(rules[0], "rule"), f)
	}
}

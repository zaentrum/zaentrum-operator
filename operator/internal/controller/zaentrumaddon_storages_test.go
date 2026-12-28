package controller

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/addon"
)

// storageCharts is the example chart with a copier that mounts every further
// storage the platform names, and claim, one the chart names by itself.
func storageCharts(t *testing.T, claim string) *staticCharts {
	t.Helper()
	chrt, err := loader.LoadDir("../addon/testdata/example")
	require.NoError(t, err)
	own := ""
	if claim != "" {
		own = "\n        - name: own\n          persistentVolumeClaim: { claimName: " + claim + " }"
	}
	chrt.Templates = append(chrt.Templates, &chart.File{Name: "templates/copier.yaml", Data: []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: copier
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: copier
  template:
    metadata:
      labels:
        app.kubernetes.io/name: copier
    spec:
      containers:
        - name: copier
          image: registry.example.org/example/copier:1.0.0
      volumes:
        - name: tmp
          emptyDir: {}
        {{- range .Values.zaentrum.media.storages }}
        - name: storage-{{ .name }}
          persistentVolumeClaim: { claimName: {{ .claimName | quote }} }
        {{- end }}` + own + "\n")})
	path, err := chartutil.Save(chrt, t.TempDir())
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return &staticCharts{archive: &addon.Archive{Data: data, Digest: addon.Digest(data)}}
}

func addonClaim(name string) *corev1.PersistentVolumeClaim {
	c := boundClaim(name)
	c.Namespace = addonNS
	return c
}

// copierClaims are the claims the applied copier mounts, by the volume's name.
func copierClaims(t *testing.T, c client.Client) map[string]string {
	t.Helper()
	dep, ok := getDeployment(t, c, "copier")
	require.True(t, ok)
	out := map[string]string{}
	for _, v := range dep.Spec.Template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			out[v.Name] = v.PersistentVolumeClaim.ClaimName
		}
	}
	return out
}

// An addon mounts the further storages the platform mounts, and those alone:
// a claim that is not there is not named to it, and one that goes is taken out.
func TestAddonGetsTheStoragesThePlatformMounts(t *testing.T) {
	z := testPlatform()
	z.Spec.Storage.LibraryVolumes = volumesOf("fast", "media-fast", "archive", "media-archive")
	r, c := newAddonReconciler(t, storageCharts(t, ""), z, testAddon(false), testValuesSecret(), addonClaim("media-fast"))

	_, a := reconcileExample(t, r)
	assert.Empty(t, a.Status.Plan.Violations)
	assert.Equal(t, map[string]string{"storage-fast": "media-fast"}, copierClaims(t, c))

	require.NoError(t, c.Create(context.Background(), addonClaim("media-archive")))
	reconcileExample(t, r)
	assert.Equal(t, map[string]string{"storage-archive": "media-archive", "storage-fast": "media-fast"}, copierClaims(t, c))

	require.NoError(t, c.Delete(context.Background(), addonClaim("media-fast")))
	reconcileExample(t, r)
	assert.Equal(t, map[string]string{"storage-archive": "media-archive"}, copierClaims(t, c))
}

// Naming a claim in the chart is allowed for a storage the platform mounts, and
// for no other: neither one that is only listed, nor the claim the running
// database is on, were it listed.
func TestAddonMountsNoClaimThePlatformDoesNot(t *testing.T) {
	database := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: postgresDeployment, Namespace: addonNS},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Volumes: []corev1.Volume{{
			Name: postgresDataVolume, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "old-database"}},
		}}}}}}
	for claim, allowed := range map[string]bool{"media-fast": true, "media-gone": false, "old-database": false} {
		t.Run(claim, func(t *testing.T) {
			z := testPlatform()
			z.Spec.Storage.LibraryVolumes = volumesOf("fast", "media-fast", "gone", "media-gone", "data", "old-database")
			r, _ := newAddonReconciler(t, storageCharts(t, claim), z, testAddon(false), testValuesSecret(),
				addonClaim("media-fast"), addonClaim("old-database"), database.DeepCopy())
			_, a := reconcileExample(t, r)
			if allowed {
				assert.Empty(t, a.Status.Plan.Violations)
				return
			}
			assert.Equal(t, []string{"Deployment/copier: persistentVolumeClaim " + claim + " not allowed (not rendered by the chart)"}, a.Status.Plan.Violations)
		})
	}
}

// An addon that knows nothing of the storages has the same objects with them,
// but for the checksum of its values; without one the checksum is the same too.
func TestAddonThatKnowsNoStoragesIsAsBefore(t *testing.T) {
	const checksum = addon.AnnotationValuesChecksum
	worker := func(objs ...client.Object) (appsv1.DeploymentSpec, string) {
		t.Helper()
		z := testPlatform()
		z.Spec.Storage.LibraryVolumes = volumesOf("fast", "media-fast")
		generated := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: addon.GeneratedSecretName("example"), Namespace: addonNS,
			Labels: map[string]string{addon.LabelAddon: "example"}, OwnerReferences: ownedBy("ZaentrumAddon", "example", "addon-uid")},
			Data: map[string][]byte{"auth.signingKey": []byte("a2V5")}}
		r, c := newAddonReconciler(t, exampleCharts(t), append(objs, z, testAddon(false), testValuesSecret(), generated)...)
		_, a := reconcileExample(t, r)
		require.Empty(t, a.Status.Plan.Violations)
		dep, ok := getDeployment(t, c, "worker")
		require.True(t, ok)
		sum := dep.Spec.Template.Annotations[checksum]
		delete(dep.Spec.Template.Annotations, checksum)
		return dep.Spec, sum
	}
	without, before := worker()
	with, after := worker(addonClaim("media-fast"))
	assert.Equal(t, without, with)
	assert.NotEqual(t, before, after)
	require.NotEmpty(t, before)
	again, same := worker()
	assert.Equal(t, without, again)
	assert.Equal(t, before, same)
}

// While a storage's claim cannot be read, what is applied stays as it is.
func TestAddonKeepsItsStoragesWhileAClaimCannotBeRead(t *testing.T) {
	z := testPlatform()
	z.Spec.Storage.LibraryVolumes = volumesOf("fast", "media-fast")
	r, c := newAddonReconciler(t, storageCharts(t, ""), z, testAddon(false), testValuesSecret(), addonClaim("media-fast"))
	reconcileExample(t, r)

	r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Name == "media-fast" {
				return errors.New("the API server is away")
			}
			return cl.Get(ctx, key, obj, opts...)
		}})
	key := types.NamespacedName{Namespace: addonNS, Name: "example"}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	assert.ErrorContains(t, err, "the claim media-fast of the library volume fast could not be read")
	assert.Equal(t, map[string]string{"storage-fast": "media-fast"}, copierClaims(t, c))
	var a zaentrumv1alpha1.ZaentrumAddon
	require.NoError(t, c.Get(context.Background(), key, &a))
	assert.Contains(t, a.Status.Message, "could not be read")
}

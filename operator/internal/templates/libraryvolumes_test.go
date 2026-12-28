package templates

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// Change L.C4 of the specification: further volumes for the libraries.

// volumesCR is a platform with every workload that mounts the media library.
func volumesCR() *zaentrumv1alpha1.Zaentrum {
	z := measured()
	z.Spec.Features.Pipeline = true
	z.Spec.LiveWorker.Enabled = true
	z.Spec.LiveWorker.Mode = "on"
	return z
}

func renderVolumes(t *testing.T, volumes ...zaentrumv1alpha1.LibraryVolume) []*unstructured.Unstructured {
	t.Helper()
	v := NewValues(volumesCR())
	v.LibraryVolumes = volumes
	objs, err := Render(v)
	require.NoError(t, err)
	return objs
}

// mediaPods are the pods of the Deployments that mount the media claim.
func mediaPods(t *testing.T, objs []*unstructured.Unstructured) map[string]corev1.PodSpec {
	t.Helper()
	out := map[string]corev1.PodSpec{}
	for _, o := range objs {
		if o.GetKind() != "Deployment" {
			continue
		}
		pod := typedDeployment(t, objs, o.GetName()).Spec.Template.Spec
		for _, v := range pod.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "media" {
				out[o.GetName()] = pod
			}
		}
	}
	return out
}

// A platform that lists no further volume is rendered as before there were
// any: one mount of the media library, one root, and nothing of the volumes.
func TestLC4WithoutAFurtherVolumeNothingChanges(t *testing.T) {
	// The operator was told of none, whatever the resource lists: a render
	// never mounts a claim nobody has looked for.
	listed := volumesCR()
	listed.Spec.Storage.LibraryVolumes = []zaentrumv1alpha1.LibraryVolume{{Name: "archive", ClaimName: "media-archive"}}
	full := map[string]interface{}{
		"features": map[string]interface{}{"pipeline": true}, "liveWorker": map[string]interface{}{"enabled": true},
	}
	for name, objs := range map[string][]*unstructured.Unstructured{
		"operator":       renderVolumes(t),
		"operator, told": renderCR(t, listed),
		"helm":           helmRender(t, full),
	} {
		pods := mediaPods(t, objs)
		require.Len(t, pods, 6, name)
		for app, pod := range pods {
			for _, v := range pod.Volumes {
				assert.False(t, strings.HasPrefix(v.Name, "library-"), "%s: %s has the volume %s", name, app, v.Name)
			}
			c := pod.Containers[0]
			assert.NotContains(t, envByName(c), "LIBRARY_VOLUMES", "%s: %s", name, app)
			for _, m := range c.VolumeMounts {
				assert.NotContains(t, m.MountPath, "katalog-volumes", "%s: %s", name, app)
			}
		}
		assert.Equal(t, "/var/lib/katalog", envByName(pods["chino-stream"].Containers[0])["MEDIA_ROOT"].Value, name)
		assert.Equal(t, "/var/lib/katalog", envByName(pods["live-worker"].Containers[0])["LIVE_WORKER_MEDIA_ROOTS"].Value, name)
	}
}

// Every workload that mounts the media claim mounts each further volume,
// read-only where the media claim is; katalog-manager is told their names and
// paths, chino-stream and the live worker every mount, the library's first.
func TestLC4EveryWorkloadOfTheLibraryMountsTheVolumes(t *testing.T) {
	// Names YAML would read as something else, and the longest one.
	longest := "z" + strings.Repeat("-", 28) + "9"
	volumes := []zaentrumv1alpha1.LibraryVolume{
		{Name: "archive", ClaimName: "media-archive"}, {Name: "null", ClaimName: "1234"}, {Name: longest, ClaimName: "nas.films"},
	}
	pods := mediaPods(t, renderVolumes(t, volumes...))
	readOnly := map[string]bool{"chino-stream": true, "live-worker": true,
		"katalog-manager-api": false, "analyzer": false, "packager": false, "transcoder": false}
	require.Len(t, pods, len(readOnly))
	for app, ro := range readOnly {
		require.Contains(t, pods, app)
		pod := pods[app]
		sources, mounts := map[string]corev1.Volume{}, map[string]corev1.VolumeMount{}
		for _, v := range pod.Volumes {
			assert.Empty(t, validation.IsDNS1123Label(v.Name), "%s: the volume %s", app, v.Name)
			assert.NotContains(t, sources, v.Name, app)
			sources[v.Name] = v
		}
		for _, m := range pod.Containers[0].VolumeMounts {
			mounts[m.MountPath] = m
		}
		media := mounts["/var/lib/katalog"]
		assert.Equal(t, ro, media.ReadOnly, "%s: the media library", app)
		for _, v := range volumes {
			m, ok := mounts["/var/lib/katalog-volumes/"+v.Name]
			require.True(t, ok, "%s does not mount %s", app, v.Name)
			assert.Equal(t, media.ReadOnly, m.ReadOnly, "%s: %s", app, v.Name)
			claim := sources[m.Name].PersistentVolumeClaim
			require.NotNil(t, claim, "%s: %s", app, v.Name)
			assert.Equal(t, corev1.PersistentVolumeClaimVolumeSource{ClaimName: v.ClaimName, ReadOnly: ro}, *claim, "%s: %s", app, v.Name)
		}
	}

	at := "/var/lib/katalog-volumes/"
	roots := "/var/lib/katalog:" + at + "archive:" + at + "null:" + at + longest
	assert.Equal(t, roots, envByName(pods["chino-stream"].Containers[0])["MEDIA_ROOT"].Value)
	assert.Equal(t, roots, envByName(pods["live-worker"].Containers[0])["LIVE_WORKER_MEDIA_ROOTS"].Value)
	for app, pod := range pods {
		want := ""
		if app == "katalog-manager-api" {
			want = "archive=" + at + "archive,null=" + at + "null," + longest + "=" + at + longest
		}
		assert.Equal(t, want, envByName(pod.Containers[0])["LIBRARY_VOLUMES"].Value, app)
	}
}

// With a further volume one instance of the catalog runs at a time: its API's
// Deployment is updated by Recreate. Without one it is rolled as before, and
// no other Deployment changes with the volumes.
func TestTheCatalogRunsOnceAtATimeWithFurtherVolumes(t *testing.T) {
	volume := zaentrumv1alpha1.LibraryVolume{Name: "archive", ClaimName: "media-archive"}
	one, two := renderVolumes(t), renderVolumes(t, volume)
	surge, unavailable := intstr.FromInt32(1), intstr.FromInt32(0)
	rolling := appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType,
		RollingUpdate: &appsv1.RollingUpdateDeployment{MaxSurge: &surge, MaxUnavailable: &unavailable}}
	recreate := appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	assert.Equal(t, rolling, typedDeployment(t, one, "katalog-manager-api").Spec.Strategy)
	assert.Equal(t, recreate, typedDeployment(t, two, "katalog-manager-api").Spec.Strategy)
	assert.Equal(t, recreate, typedDeployment(t, helmRender(t, map[string]interface{}{"storage": map[string]interface{}{
		"libraryVolumes": []interface{}{map[string]interface{}{"name": "archive", "claimName": "media-archive"}}}}),
		"katalog-manager-api").Spec.Strategy, "helm")
	for _, o := range one {
		if o.GetKind() != "Deployment" || o.GetName() == "katalog-manager-api" {
			continue
		}
		assert.Equal(t, typedDeployment(t, one, o.GetName()).Spec.Strategy, typedDeployment(t, two, o.GetName()).Spec.Strategy, o.GetName())
	}
}

// The measuring Job of the media library mounts that claim alone, and the
// chart makes no claim for a further volume.
func TestLC4AFurtherVolumeIsNeitherMadeNorMeasured(t *testing.T) {
	objs := renderVolumes(t, zaentrumv1alpha1.LibraryVolume{Name: "archive", ClaimName: "media-archive"})
	assert.Nil(t, find(t, objs, "PersistentVolumeClaim", "media-archive"))
	_, hooks := SplitHooks(objs)
	job := measureJobOf(t, hooks, "media")
	require.NotNil(t, job)
	for _, v := range job.Spec.Template.Spec.Volumes {
		assert.True(t, v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName == "media", v.Name)
	}
}

// Under plain Helm too a volume's name is a folder of its own, and no claim is
// mounted twice in one pod.
func TestLC4TheChartRefusesAVolumeItCannotMount(t *testing.T) {
	volume := func(name, claim string) interface{} {
		return map[string]interface{}{"name": name, "claimName": claim}
	}
	nine := make([]interface{}, 0, 9)
	for i := range 9 {
		nine = append(nine, volume(fmt.Sprintf("v%d", i), fmt.Sprintf("c%d", i)))
	}
	for says, volumes := range map[string][]interface{}{
		`"media" is no volume's name`:                 {volume("media", "archive")},
		`"../x" is no volume's name`:                  {volume("../x", "archive")},
		`"Films" is no volume's name`:                 {volume("Films", "archive")},
		`"a\n" is no volume's name`:                   {volume("a\n", "archive")},
		`"fast-" is no volume's name`:                 {volume("fast-", "archive")},
		`"" is no volume's name`:                      {volume("", "archive")},
		`is no volume's name: 1 to 30`:                {volume("a"+strings.Repeat("b", 30), "archive")},
		"the volume a is listed twice":                {volume("a", "one"), volume("a", "two")},
		"the volume a names no claim":                 {volume("a", "")},
		"the volume b: the claim one is mounted alr":  {volume("a", "one"), volume("b", "one")},
		"the volume a: the claim media is the platfo": {volume("a", "media")},
		"9 volumes, and 8 is the most":                nine,
	} {
		_, err := render(map[string]interface{}{"storage": map[string]interface{}{"libraryVolumes": volumes}}, "zaentrum", false, nil)
		assert.ErrorContains(t, err, says)
	}
	_, err := render(map[string]interface{}{"storage": map[string]interface{}{"libraryVolumes": nine[:8]}}, "zaentrum", false, nil)
	assert.NoError(t, err)
}

// claimsOf are the claims the objects make or a pod of theirs mounts.
func claimsOf(objs []*unstructured.Unstructured) map[string]bool {
	out := map[string]bool{}
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch v := v.(type) {
		case map[string]interface{}:
			if pvc, ok := v["persistentVolumeClaim"].(map[string]interface{}); ok {
				out[fmt.Sprint(pvc["claimName"])] = true
			}
			for _, child := range v {
				walk(child)
			}
		case []interface{}:
			for _, child := range v {
				walk(child)
			}
		}
	}
	for _, o := range objs {
		if o.GetKind() == "PersistentVolumeClaim" {
			out[o.GetName()] = true
		}
		walk(o.Object)
	}
	return out
}

// No claim the platform keeps its own data on is a library's volume: the chart
// refuses each, and none that it makes or mounts is missing among them.
func TestLC4NoClaimOfThePlatformsIsALibrarysVolume(t *testing.T) {
	provisioned := NewValues(volumesCR())
	named := volumesCR()
	named.Spec.Storage.KafkaPVC = "my-events"
	named.Spec.Storage.Postgres.ClaimName = "my-database"
	named.Spec.Backup.ClaimName = "my-dumps"
	moving := NewValues(named)
	moving.PostgresVolume, moving.PostgresMigrate = "old-database", true
	restoring := NewValues(named)
	restoring.PostgresVolume, restoring.RestoreDump = "my-database", "zaentrum-20261222.dump"
	emptyDir := NewValues(volumesCR())
	emptyDir.PostgresVolume = "emptyDir"

	own := map[string]string{"media": "media library", "postgres-data": "database", "backups": "backups"}
	all := map[string]string{"media": "media library", "postgres-data": "database", "my-database": "database",
		"backups": "backups", "my-dumps": "backups", "my-events": "event broker"}
	withOld := map[string]string{"old-database": "database"}
	for claim, holds := range all {
		withOld[claim] = holds
	}
	for name, c := range map[string]struct {
		vals Values
		want map[string]string
	}{
		"provisioned": {provisioned, own}, "on an emptyDir": {emptyDir, own},
		"named, and moving": {moving, withOld}, "named, and restoring": {restoring, all},
	} {
		got, err := PlatformClaims(c.vals)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, got, name)

		objs, err := Render(c.vals)
		require.NoError(t, err, name)
		used := claimsOf(objs)
		require.NotEmpty(t, used, name)
		for claim := range used {
			assert.Contains(t, got, claim, "%s: the platform's claim %s", name, claim)
		}
		for claim, holds := range c.want {
			vals := c.vals
			vals.LibraryVolumes = []zaentrumv1alpha1.LibraryVolume{{Name: "archive", ClaimName: claim}}
			_, err := Render(vals)
			assert.ErrorContains(t, err, "the claim "+claim+" is the platform's own ("+holds+")", name)
		}
	}
}

// A backup's record holds the resource as it is: one without further volumes
// reads as before the field was there.
func TestLC4ABackupsRecordOfAPlatformWithoutVolumes(t *testing.T) {
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(volumesCR())
	require.NoError(t, err)
	_, there, err := unstructured.NestedFieldNoCopy(raw, "spec", "storage", "libraryVolumes")
	require.NoError(t, err)
	assert.False(t, there)
}

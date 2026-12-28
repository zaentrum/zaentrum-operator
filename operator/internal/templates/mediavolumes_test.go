package templates

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// MEDIA_VOLUMES tells every workload that opens the library's files where it
// has each volume, so that a file named by its volume and its path on it is
// found there.

// mountedClaims are the claims a pod's first container mounts, by the folder.
func mountedClaims(pod corev1.PodSpec) map[string]string {
	claims := map[string]string{}
	for _, v := range pod.Volumes {
		if v.PersistentVolumeClaim != nil {
			claims[v.Name] = v.PersistentVolumeClaim.ClaimName
		}
	}
	out := map[string]string{}
	for _, m := range pod.Containers[0].VolumeMounts {
		if claim, ok := claims[m.Name]; ok {
			out[m.MountPath] = claim
		}
	}
	return out
}

// With one storage, two and three, through the operator and plain Helm: in
// every workload that mounts the library the table names each of its claims at
// the folder it is mounted at, and nothing else; and it is the same table in
// all of them, in the order the volumes are listed.
func TestMediaVolumesAreTheMounts(t *testing.T) {
	const further = "/var/lib/katalog-volumes/"
	for name, c := range map[string]struct {
		volumes []zaentrumv1alpha1.LibraryVolume
		want    string
	}{
		"one": {want: "media=/var/lib/katalog"},
		"two": {volumes: []zaentrumv1alpha1.LibraryVolume{{Name: "fast", ClaimName: "media-fast"}},
			want: "media=/var/lib/katalog,fast=" + further + "fast"},
		"three": {volumes: []zaentrumv1alpha1.LibraryVolume{{Name: "null", ClaimName: "1234"}, {Name: "archive-2", ClaimName: "nas.films"}},
			want: "media=/var/lib/katalog,null=" + further + "null,archive-2=" + further + "archive-2"},
	} {
		listed := make([]interface{}, 0, len(c.volumes))
		claims := map[string]string{"media": "media"}
		for _, v := range c.volumes {
			listed = append(listed, map[string]interface{}{"name": v.Name, "claimName": v.ClaimName})
			claims[v.Name] = v.ClaimName
		}
		for how, objs := range map[string][]*unstructured.Unstructured{
			"operator": renderVolumes(t, c.volumes...),
			"helm": helmRender(t, map[string]interface{}{
				"features":   map[string]interface{}{"pipeline": true},
				"liveWorker": map[string]interface{}{"enabled": true},
				"storage":    map[string]interface{}{"libraryVolumes": listed},
			}),
		} {
			pods := mediaPods(t, objs)
			require.Len(t, pods, 6, "%s, %s", name, how)
			for app, pod := range pods {
				label := name + ", " + how + ": " + app
				value := envByName(pod.Containers[0])["MEDIA_VOLUMES"].Value
				assert.Equal(t, c.want, value, label)
				table := map[string]string{}
				for _, entry := range strings.Split(value, ",") {
					volume, path, found := strings.Cut(entry, "=")
					require.True(t, found, "%s: %q", label, entry)
					table[path] = claims[volume]
				}
				assert.Equal(t, mountedClaims(pod), table, label)
			}
		}
	}
}

// A workload that mounts nothing of the library has no table, and the
// settings that name the volumes' folders otherwise stay beside it.
func TestMediaVolumesOnlyWhereTheLibraryIsMounted(t *testing.T) {
	objs := renderVolumes(t, zaentrumv1alpha1.LibraryVolume{Name: "fast", ClaimName: "media-fast"})
	pods := mediaPods(t, objs)
	for _, o := range objs {
		if o.GetKind() != "Deployment" {
			continue
		}
		if _, ok := pods[o.GetName()]; ok {
			continue
		}
		for _, c := range typedDeployment(t, objs, o.GetName()).Spec.Template.Spec.Containers {
			assert.NotContains(t, envByName(c), "MEDIA_VOLUMES", o.GetName())
		}
	}
	catalog := envByName(pods["katalog-manager-api"].Containers[0])
	assert.Equal(t, "/var/lib/katalog/media", catalog["NFS_ROOT"].Value)
	assert.Equal(t, "fast=/var/lib/katalog-volumes/fast", catalog["LIBRARY_VOLUMES"].Value)
}

// An addon gets the further volumes' claims with their names beside the first
// one's, as many as the platform mounts; without one its values are what they
// were, key for key, so that nothing of it starts again.
func TestAddonPlatformValuesStorages(t *testing.T) {
	media := func(volumes ...zaentrumv1alpha1.LibraryVolume) interface{} {
		t.Helper()
		// What the resource lists says nothing: only what is mounted is told.
		z := volumesCR()
		z.Spec.Storage.LibraryVolumes = []zaentrumv1alpha1.LibraryVolume{{Name: "listed", ClaimName: "media-listed"}}
		vals, err := AddonPlatformValues(z, volumes...)
		require.NoError(t, err)
		return vals["media"]
	}
	storage := func(name, claim string) interface{} {
		return map[string]interface{}{"name": name, "claimName": claim}
	}
	fast := zaentrumv1alpha1.LibraryVolume{Name: "fast", ClaimName: "media-fast"}
	assert.Equal(t, map[string]interface{}{"claimName": "media"}, media())
	assert.Equal(t, map[string]interface{}{"claimName": "media", "storages": []interface{}{storage("fast", "media-fast")}}, media(fast))
	assert.Equal(t, map[string]interface{}{"claimName": "media", "storages": []interface{}{storage("fast", "media-fast"), storage("null", "1234")}},
		media(fast, zaentrumv1alpha1.LibraryVolume{Name: "null", ClaimName: "1234"}))

	_, err := AddonPlatformValues(volumesCR(), zaentrumv1alpha1.LibraryVolume{Name: "Fast", ClaimName: "media-fast"})
	assert.ErrorContains(t, err, `"Fast" is no volume's name`)
}

package templates

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// MEDIA_ROOTS tells the pipeline's workers where the originals lie, so that
// they wait for a disk that is away instead of failing its titles.

// assertOriginalRoots checks the roots of the three workers, and that each
// names only folders its pod mounts.
func assertOriginalRoots(t *testing.T, objs []*unstructured.Unstructured, want, label string) {
	t.Helper()
	pods := mediaPods(t, objs)
	for _, app := range []string{"analyzer", "packager", "transcoder"} {
		require.Contains(t, pods, app, label)
		c := pods[app].Containers[0]
		assert.Equal(t, want, envByName(c)["MEDIA_ROOTS"].Value, "%s: %s", label, app)
	}
	for app, pod := range pods {
		if app != "analyzer" && app != "packager" && app != "transcoder" {
			assert.NotContains(t, envByName(pod.Containers[0]), "MEDIA_ROOTS", "%s: %s", label, app)
		}
	}
}

// The legacy originals' folder, and the media volume's own root for what lies
// elsewhere on it (the v2 layout, a library's folder): a file is judged by the
// deeper of the two, so the packages beside media/ do not hide that media/ is
// empty.
func TestOriginalRootsWithoutAFurtherVolume(t *testing.T) {
	const want = "/var/lib/katalog/media:/var/lib/katalog"
	full := map[string]interface{}{"features": map[string]interface{}{"pipeline": true}}
	empty := map[string]interface{}{
		"features": map[string]interface{}{"pipeline": true},
		"storage":  map[string]interface{}{"libraryVolumes": []interface{}{}},
	}
	for name, objs := range map[string][]*unstructured.Unstructured{
		"operator":                 renderVolumes(t),
		"operator, cpu":            renderCR(t, pipelineCR("cpu")),
		"helm":                     helmRender(t, full),
		"helm, the list set empty": helmRender(t, empty),
	} {
		assertOriginalRoots(t, objs, want, name)
	}
}

// Each further volume is a root of its own, in the order it is listed, and the
// workers mount every one of them.
func TestOriginalRootsNameEveryFurtherVolume(t *testing.T) {
	volumes := []zaentrumv1alpha1.LibraryVolume{
		{Name: "archive", ClaimName: "media-archive"}, {Name: "films", ClaimName: "media-films"},
	}
	objs := renderVolumes(t, volumes...)
	assertOriginalRoots(t, objs, "/var/lib/katalog/media:/var/lib/katalog:"+
		"/var/lib/katalog-volumes/archive:/var/lib/katalog-volumes/films", "operator")
	for _, app := range []string{"analyzer", "packager", "transcoder"} {
		mounted := map[string]bool{}
		for _, m := range mediaPods(t, objs)[app].Containers[0].VolumeMounts {
			mounted[m.MountPath] = true
		}
		for _, p := range []string{"/var/lib/katalog", "/var/lib/katalog-volumes/archive", "/var/lib/katalog-volumes/films"} {
			assert.True(t, mounted[p], "%s does not mount %s", app, p)
		}
	}
}

// The v2 layout is a setting of the catalog's, which no render knows: the
// roots are the same in both, and name neither the arrivals nor the library's
// folders, which are empty where nothing is wrong.
func TestOriginalRootsNameNoFolderTheV2LayoutEmpties(t *testing.T) {
	v := NewValues(volumesCR())
	objs, err := Render(v)
	require.NoError(t, err)
	got := envByName(mediaPods(t, objs)["analyzer"].Containers[0])["MEDIA_ROOTS"].Value
	for _, folder := range []string{".work", "movies", "series", "packages"} {
		assert.NotContains(t, got, folder)
	}
}

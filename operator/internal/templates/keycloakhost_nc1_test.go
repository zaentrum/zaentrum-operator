package templates

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// keycloakPodAnnotations are the annotations of the identity provider's pod
// template.
func keycloakPodAnnotations(t *testing.T, objs []*unstructured.Unstructured) map[string]string {
	t.Helper()
	d := find(t, objs, "Deployment", "keycloak")
	require.NotNil(t, d)
	a, _, err := unstructured.NestedStringMap(d.Object, "spec", "template", "metadata", "annotations")
	require.NoError(t, err)
	return a
}

// N.C1: Keycloak reads its hostname as it starts, so its Deployment carries it
// in its pod template: a change of the host, or of the scheme it is served
// with, changes the template, and Keycloak starts anew. It is the value the
// ConfigMap gives it.
func TestNC1AChangeOfHostStartsTheIdentityProviderAnew(t *testing.T) {
	tls := hostCR("media.example.org")
	tls.Spec.TLS = &zaentrumv1alpha1.TLSSpec{}
	for name, c := range map[string]struct {
		z    *zaentrumv1alpha1.Zaentrum
		want string
	}{
		"a name":        {hostCR("media.example.org"), "http://media.example.org/auth"},
		"another name":  {hostCR("tv.example.org"), "http://tv.example.org/auth"},
		"an address":    {hostCR("192.168.1.50"), "http://192.168.1.50/auth"},
		"a certificate": {tls, "https://media.example.org/auth"},
	} {
		objs := renderCR(t, c.z)
		assert.Equal(t, c.want, keycloakPodAnnotations(t, objs)["zaentrum.io/kc-hostname"], name)
		cm := find(t, objs, "ConfigMap", "zaentrum-keycloak-config")
		require.NotNil(t, cm, name)
		kc, _, _ := unstructured.NestedString(cm.Object, "data", "KC_HOSTNAME")
		assert.Equal(t, c.want, kc, "%s: as Keycloak is given it", name)
	}
}

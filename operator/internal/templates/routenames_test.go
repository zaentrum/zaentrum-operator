package templates

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// routeNames are the names of the rendered Routes, sorted.
func routeNames(objs []*unstructured.Unstructured) []string {
	var out []string
	for _, o := range objs {
		if o.GetKind() == "Route" {
			out = append(out, o.GetName())
		}
	}
	sort.Strings(out)
	return out
}

// #33: the OpenShift Routes are named for the product, not for the reference
// demo, in every install that has them: path-routed, with chino on a host of
// its own, and through a plain helm install.
func TestTheRoutesCarryNoInstallsName(t *testing.T) {
	yes := true
	routed := func(edit func(*zaentrumv1alpha1.Zaentrum)) *zaentrumv1alpha1.Zaentrum {
		z := base("media")
		z.Spec.Hostname = "media.example.org"
		z.Spec.Routing.ProvisionRoutes = &yes
		if edit != nil {
			edit(z)
		}
		return z
	}
	main := []string{"zaentrum-api", "zaentrum-auth", "zaentrum-auth-callback", "zaentrum-auth-resources", "zaentrum-chino",
		"zaentrum-katalog", "zaentrum-katalog-manage", "zaentrum-manage-api", "zaentrum-portal", "zaentrum-portal-api", "zaentrum-root"}
	sub := []string{"chino-sub-api", "chino-sub-auth-callback", "chino-sub-contributions", "chino-sub-root"}
	subdomains := []string{}
	for _, n := range append(append([]string{}, main...), sub...) {
		if n != "zaentrum-chino" {
			subdomains = append(subdomains, n)
		}
	}
	sort.Strings(subdomains)
	for name, c := range map[string]struct {
		objs []*unstructured.Unstructured
		want []string
	}{
		"path-routed": {renderCR(t, routed(nil)), main},
		"chino on a host of its own": {renderCR(t, routed(func(z *zaentrumv1alpha1.Zaentrum) {
			z.Spec.Routing.Mode = "subdomains"
			z.Spec.Routing.Hosts.Chino = "chino.example.org"
		})), subdomains},
		"the reference demo's profile": {renderCR(t, demoCR("zaentrum-demo")), main},
		"helm install":                 {helmRender(t, map[string]interface{}{"routing": map[string]interface{}{"provisionRoutes": true}}), main},
	} {
		require.Equal(t, c.want, routeNames(c.objs), name)
		for _, n := range routeNames(c.objs) {
			assert.False(t, strings.Contains(n, "demo"), "%s: %s", name, n)
		}
	}
}

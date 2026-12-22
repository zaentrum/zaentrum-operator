package templates

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// N.C1: the portal's web server and portal-api are given the origin the chart
// derives, as PUBLIC_ORIGIN.
func TestNC1ThePortalAndPortalAPIAreGivenTheOrigin(t *testing.T) {
	proxy := hostCR("media.example.org")
	proxy.Spec.Identity.IssuerScheme = "https"
	tls := hostCR("media.example.org")
	tls.Spec.TLS = &zaentrumv1alpha1.TLSSpec{}
	sub := hostCR("media.example.org")
	sub.Spec.Routing.Mode = "subdomains"
	sub.Spec.Routing.Hosts.Chino = "chino.example.org"
	yes := true
	routes := hostCR("media.example.org")
	routes.Spec.Routing.ProvisionRoutes = &yes
	ext := hostCR("192.168.1.50")
	ext.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
	ext.Spec.Identity.Issuer = "https://sso.example.org/realms/x"
	for name, c := range map[string]struct {
		objs []*unstructured.Unstructured
		want string
	}{
		"an address":                {renderCR(t, hostCR("192.168.1.50")), "http://192.168.1.50"},
		"a name":                    {renderCR(t, hostCR("media.example.org")), "http://media.example.org"},
		"https proxy":               {renderCR(t, proxy), "https://media.example.org"},
		"spec.tls":                  {renderCR(t, tls), "https://media.example.org"},
		"routes":                    {renderCR(t, routes), "https://media.example.org"},
		"chino's own host":          {renderCR(t, sub), "http://media.example.org"},
		"outside identity provider": {renderCR(t, ext), "http://192.168.1.50"},
		"helm install":              {helmRender(t, map[string]interface{}{"global": map[string]interface{}{"hostname": "192.168.1.50"}}), "http://192.168.1.50"},
	} {
		for _, deployment := range []string{"zaentrum-portal", "portal-api"} {
			assert.Equal(t, c.want, envByName(container(t, c.objs, deployment))["PUBLIC_ORIGIN"].Value, "%s: %s", name, deployment)
		}
	}
}

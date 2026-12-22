package templates

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

func hostCR(host string) *zaentrumv1alpha1.Zaentrum {
	z := base("zaentrum")
	z.Spec.Hostname = host
	return z
}

// ruleHosts are the hosts of the platform Ingress's rules, "" for a rule that
// names none.
func ruleHosts(t *testing.T, objs []*unstructured.Unstructured) []string {
	t.Helper()
	var out []string
	for _, r := range typedIngress(t, objs, "zaentrum").Spec.Rules {
		out = append(out, r.Host)
	}
	return out
}

// N.C1: Kubernetes allows no rule's host that is an address, so where the
// platform's host is an IPv4 address the one rule names none, with the paths a
// name's rule has; a name keeps its host.
func TestNC1AnAddressHostNamesNoHostInTheIngresssRule(t *testing.T) {
	paths := ingressPaths(typedIngress(t, renderCR(t, hostCR("media.example.org")), "zaentrum"))
	require.NotEmpty(t, paths)

	for _, address := range []string{"192.168.1.50", "10.0.0.7", "172.20.4.255", "169.254.10.20", "127.0.0.1", "203.0.113.7"} {
		objs := renderCR(t, hostCR(address))
		assert.Equal(t, []string{""}, ruleHosts(t, objs), address)
		assert.Equal(t, paths, ingressPaths(typedIngress(t, objs, "zaentrum")), "%s: the same paths", address)
		helm := helmRender(t, map[string]interface{}{"global": map[string]interface{}{"hostname": address}})
		assert.Equal(t, []string{""}, ruleHosts(t, helm), "%s: helm install", address)
	}

	// Everything that is not a whole IPv4 address is a name, also one that
	// holds or starts like an address.
	for _, name := range []string{"media.example.org", "zaentrum.local", "zaentrum.localhost", "192.168.1.50.example.org",
		"host-192.168.1.50", "192.168.1", "192.168.1.256"} {
		assert.Equal(t, []string{name}, ruleHosts(t, renderCR(t, hostCR(name))), name)
	}
}

// N.C1: chino's own host of subdomains routing keeps its rule's host, and the
// platform's address takes what no other Ingress names.
func TestNC1ChinosOwnHostKeepsItsRuleBesideAnAddress(t *testing.T) {
	z := hostCR("192.168.1.50")
	z.Spec.Routing.Mode = "subdomains"
	z.Spec.Routing.Hosts.Chino = "chino.local"
	objs := renderCR(t, z)
	assert.Equal(t, []string{""}, ruleHosts(t, objs))
	assert.Equal(t, "chino.local", typedIngress(t, objs, "chino-subdomain").Spec.Rules[0].Host)
}

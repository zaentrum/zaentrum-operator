package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// N.C1: what the TLS condition says of plain http, by the host as it is
// written (spec/platform/home.md, Home addresses): a home address, a host only
// this machine reaches, or any other, each with the bundled identity provider
// and with an external one.

// conditionAt is the TLS condition of a platform without a certificate, at host.
func conditionAt(t *testing.T, host string, mode zaentrumv1alpha1.IdentityMode) metav1.Condition {
	t.Helper()
	z := verifyCR()
	z.Spec.Hostname = host
	z.Spec.Identity.IssuerScheme = "http"
	z.Spec.Identity.Mode = mode
	tlsReconciler(t, false).reportTLS(context.Background(), z, nil, false)
	got := meta.FindStatusCondition(z.Status.Conditions, condTypeTLS)
	require.NotNil(t, got, host)
	assert.Equal(t, metav1.ConditionFalse, got.Status, host)
	return *got
}

var everyIdentityMode = []zaentrumv1alpha1.IdentityMode{"", zaentrumv1alpha1.IdentityBundled, zaentrumv1alpha1.IdentityExternal}

func TestNC1PlainHTTPAtAHomeAddress(t *testing.T) {
	for _, host := range []string{
		"10.0.0.1", "10.255.255.254", "172.16.0.0", "172.31.255.1", "192.168.1.50", "169.254.3.4",
		"[fe80::1]", "[fd12:3456::1]", "[fc00::1]",
		"zaentrum.local", "Zaentrum.LOCAL",
	} {
		for _, mode := range everyIdentityMode {
			got := conditionAt(t, host, mode)
			assert.Equal(t, "HomeNetwork", got.Reason, host)
			assert.Equal(t, "address: http://"+host+", plain http. sign-in: from the home network only.", got.Message, host)
		}
	}
}

func TestNC1PlainHTTPAtAHostOnlyThisMachineReaches(t *testing.T) {
	for _, host := range []string{"localhost", "zaentrum.localhost", "Media.LocalHost", "127.0.0.1", "127.255.0.3", "[::1]"} {
		for _, mode := range everyIdentityMode {
			got := conditionAt(t, host, mode)
			assert.Equal(t, "HomeNetwork", got.Reason, host)
			assert.Equal(t, "address: http://"+host+", plain http. sign-in: on this machine only.", got.Message, host)
		}
	}
}

// Any other host is PlainHTTP. The clause about private addresses is the
// bundled identity provider's rule, and a name alone can be given a
// certificate.
func TestNC1PlainHTTPAtAnyOtherHost(t *testing.T) {
	const (
		apps        = ", plain http, not a home address. apps: refuse it."
		signIn      = " sign-in: refused from a device that is not on a private address."
		certificate = " certificate: none, set spec.tls."
		needsName   = " https: needs a name in spec.hostname."
	)
	for advice, hosts := range map[string][]string{
		certificate: {"media.example.org", "local.example.org", "zaentrum.localdomain", "mylocal", "192.168.1.50.example.org"},
		needsName:   {"203.0.113.7", "8.8.8.8", "172.15.0.1", "172.32.0.1", "192.169.0.1", "100.64.0.1", "[2001:db8::1]"},
	} {
		for _, host := range hosts {
			for _, mode := range everyIdentityMode {
				want := "address: http://" + host + apps + signIn + advice
				if mode == zaentrumv1alpha1.IdentityExternal {
					want = "address: http://" + host + apps + advice
				}
				got := conditionAt(t, host, mode)
				assert.Equal(t, "PlainHTTP", got.Reason, host)
				assert.Equal(t, want, got.Message, "%s, identity %q", host, mode)
			}
		}
	}
}

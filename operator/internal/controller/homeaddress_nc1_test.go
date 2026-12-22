package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
)

// N.C1: an address takes no certificate (spec/platform/home.md, The home
// profile), so where the host is an IPv4 address the TLS condition's sentence
// for plain http does not say to give it one. A name keeps the advice.
func TestNC1AnAddressIsNotToldToGetACertificate(t *testing.T) {
	const served = "the platform answers over plain http at http://"
	const signIn = ": a browser signs in only on a localhost name, phones and TVs not at all; "
	for host, advice := range map[string]string{
		"192.168.1.50":      "an address takes no certificate, https needs a name in spec.hostname",
		"203.0.113.7":       "an address takes no certificate, https needs a name in spec.hostname",
		"media.example.org": "give it a certificate with spec.tls",
	} {
		z := verifyCR()
		z.Spec.Hostname = host
		tlsReconciler(t, false).reportTLS(context.Background(), z, nil, false)
		got := meta.FindStatusCondition(z.Status.Conditions, condTypeTLS)
		require.NotNil(t, got, host)
		assert.Equal(t, "PlainHTTP", got.Reason, host)
		assert.Equal(t, served+host+signIn+advice, got.Message, host)
	}
}

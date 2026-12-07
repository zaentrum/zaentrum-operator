package controller

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// passKeyOf reads the key of Secret zaentrum-portal-pass as portal-api does:
// an ECDSA key on P-256, PKCS #8 in PEM.
func passKeyOf(t *testing.T, sec *corev1.Secret) *ecdsa.PrivateKey {
	t.Helper()
	require.NotNil(t, sec, "Secret %s", passSecretName)
	block, rest := pem.Decode(sec.Data[passKeyName])
	require.NotNil(t, block, "the key is PEM")
	assert.Empty(t, rest, "one PEM block")
	assert.Equal(t, "PRIVATE KEY", block.Type)
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	require.NoError(t, err)
	priv, ok := k.(*ecdsa.PrivateKey)
	require.True(t, ok, "an ECDSA key, not %T", k)
	assert.Equal(t, elliptic.P256(), priv.Curve, "ES256 signs with P-256")
	return priv
}

// 19.C5: the operator makes the key portal-api signs an addon's passes with,
// once, at install — with the bundled identity provider and with an outside
// one, since a pass works with any — owned by the Zaentrum, marked as made,
// and never rotated by a reconcile. Two platforms, two keys. A key that goes
// missing is made anew: deleting it is how it is replaced. With external
// Secrets it is someone else's to make.
func TestRC19C5TheOperatorMakesThePassKeyOnce(t *testing.T) {
	ctx := context.Background()
	var keys []*ecdsa.PrivateKey
	for _, mode := range []zaentrumv1alpha1.IdentityMode{zaentrumv1alpha1.IdentityBundled, zaentrumv1alpha1.IdentityExternal} {
		z := verifyCR()
		z.Spec.Identity.Mode = mode
		r, c := secretsEnv(t, z, nil)
		require.NoError(t, r.ensureSecrets(ctx, z))
		sec := liveSecret(t, c, passSecretName)
		key := passKeyOf(t, sec)
		assert.True(t, metav1.IsControlledBy(sec, z), "%s: the key goes with the platform", mode)
		assert.Equal(t, "true", sec.Labels[labelGenerated], mode)
		assert.Equal(t, corev1.SecretTypeOpaque, sec.Type, mode)
		for i := 0; i < 3; i++ {
			require.NoError(t, r.ensureSecrets(ctx, z))
		}
		assert.Equal(t, sec.Data, liveSecret(t, c, passSecretName).Data, "%s: the key is never rotated", mode)
		assert.NotContains(t, secretsCond(z).Message, string(sec.Data[passKeyName]), "status names where, never what")
		keys = append(keys, key)

		// The key deleted from the Secret: a new one is made.
		sec = liveSecret(t, c, passSecretName)
		delete(sec.Data, passKeyName)
		require.NoError(t, c.Update(ctx, sec))
		require.NoError(t, r.ensureSecrets(ctx, z))
		again := passKeyOf(t, liveSecret(t, c, passSecretName))
		assert.False(t, again.Equal(key), "%s: a key made anew is another", mode)
	}
	assert.False(t, keys[0].Equal(keys[1]), "two platforms share no key")

	ext := verifyCR()
	ext.Spec.Secrets.External = true
	r, c := secretsEnv(t, ext, nil)
	require.NoError(t, r.ensureSecrets(ctx, ext))
	assert.Nil(t, liveSecret(t, c, passSecretName), "external Secrets are CI's")
}

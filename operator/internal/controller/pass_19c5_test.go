package controller

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/addon"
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

// chartRendering is the example chart and one more template of its own.
func chartRendering(t *testing.T, template string) *staticCharts {
	t.Helper()
	chrt, err := loader.LoadDir("../addon/testdata/example")
	require.NoError(t, err)
	chrt.Templates = append(chrt.Templates, &chart.File{Name: "templates/extra.yaml", Data: []byte(template)})
	path, err := chartutil.Save(chrt, t.TempDir())
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return &staticCharts{archive: &addon.Archive{Data: data, Digest: addon.Digest(data)}}
}

// 19.C5, after the security review: no addon renders an object named after
// one of the platform's own Secrets, whether that Secret is there or not. An
// addon that made zaentrum-portal-pass while it is gone — deleted, to be made
// anew — would have portal-api sign every addon's passes with its key.
func TestRC19C5NoAddonRendersThePlatformsSecrets(t *testing.T) {
	names := platformSecretNames()
	for _, want := range []string{passSecretName, "zaentrum-db", "zaentrum-stream-signing", peopleSecretName} {
		assert.Contains(t, names, want)
	}
	for _, rendered := range []string{
		"apiVersion: v1\nkind: Secret\nmetadata: {name: zaentrum-portal-pass}\ntype: Opaque\nstringData: {key: mine}\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: zaentrum-portal-pass}\n",
		"apiVersion: v1\nkind: Secret\nmetadata: {name: zaentrum-stream-signing}\ntype: Opaque\n",
	} {
		r, c := newAddonReconciler(t, chartRendering(t, rendered), testPlatform(), testAddon(false), testValuesSecret())
		_, got := reconcileExample(t, r)
		assert.Equal(t, zaentrumv1alpha1.AddonFailed, got.Status.Phase, rendered)
		require.NotNil(t, got.Status.Plan)
		found := false
		for _, v := range got.Status.Plan.Violations {
			found = found || strings.Contains(v, "the name of one of the platform's own Secrets")
		}
		assert.True(t, found, "%s: %v", rendered, got.Status.Plan.Violations)
		err := c.Get(context.Background(), types.NamespacedName{Namespace: addonNS, Name: passSecretName}, &corev1.Secret{})
		assert.True(t, apierrors.IsNotFound(err), "nothing was applied")
	}
}

// 19.C5, after the security review: a pass key's Secret the operator did not
// make — no controller reference to this Zaentrum, or not its label — is not
// adopted: the operator writes no key into it, even one that is missing, and
// says so in the condition PassKey. Deleted, the operator makes its own, and
// the condition goes.
func TestRC19C5AForeignPassKeyIsNotAdopted(t *testing.T) {
	ctx := context.Background()
	for name, foreign := range map[string]*corev1.Secret{
		"made by hand": {ObjectMeta: metav1.ObjectMeta{Name: passSecretName, Namespace: verifyNS},
			Data: map[string][]byte{"other": []byte("x")}},
		"labelled, not owned": {ObjectMeta: metav1.ObjectMeta{Name: passSecretName, Namespace: verifyNS,
			Labels: map[string]string{labelGenerated: "true"}}, Data: map[string][]byte{passKeyName: []byte("someone's key")}},
	} {
		z := verifyCR()
		r, c := secretsEnv(t, z, nil, foreign)
		require.NoError(t, r.ensureSecrets(ctx, z), name)
		sec := liveSecret(t, c, passSecretName)
		require.NotNil(t, sec)
		assert.Equal(t, foreign.Data, sec.Data, "%s: nothing is written into it", name)
		assert.Empty(t, sec.OwnerReferences, "%s: not adopted", name)
		cond := meta.FindStatusCondition(z.Status.Conditions, condTypePassKey)
		require.NotNil(t, cond, name)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, "NotTheOperators", cond.Reason)
		assert.Contains(t, cond.Message, passSecretName)
		assert.NotContains(t, cond.Message, "someone's key")
		assert.NotNil(t, liveSecret(t, c, "zaentrum-db"), "%s: the other Secrets are made", name)

		require.NoError(t, c.Delete(ctx, sec))
		require.NoError(t, r.ensureSecrets(ctx, z))
		passKeyOf(t, liveSecret(t, c, passSecretName))
		assert.Nil(t, meta.FindStatusCondition(z.Status.Conditions, condTypePassKey), "%s: the operator's own, the condition goes", name)
	}
}

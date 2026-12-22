package templates

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// portalAPIPod is portal-api's pod as rendered.
func portalAPIPod(t *testing.T, objs []*unstructured.Unstructured) corev1.PodSpec {
	t.Helper()
	u := find(t, objs, "Deployment", "portal-api")
	require.NotNil(t, u)
	var d appsv1.Deployment
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &d))
	return d.Spec.Template.Spec
}

// 19.C5: every replica of portal-api reads the key it signs an addon's
// passes with from the Secret zaentrum-portal-pass, mounted — so a key
// replaced there reaches a running replica — and optionally, so that a
// platform whose Secrets someone else makes starts without it: then no pass
// is signed. However the platform is installed, with either identity
// provider, and beside the event bus's certificate where there is one.
func TestRC19C5PortalAPIReadsThePassKeyFromItsSecret(t *testing.T) {
	ext := base("zaentrum")
	ext.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
	ext.Spec.Identity.Issuer = "https://sso.example.org/realms/x"
	kafka := helmRender(t, map[string]interface{}{"eventStreaming": map[string]interface{}{"mode": "external", "bootstrap": "kafka.example.org:9093", "certSecret": "kafka-user"}})
	for name, objs := range map[string][]*unstructured.Unstructured{
		"operator":                   renderCR(t, base("zaentrum")),
		"demo":                       renderCR(t, demoCR("zaentrum-demo")),
		"outside identity provider":  renderCR(t, ext),
		"helm install":               helmRender(t, nil),
		"helm install, a bus's cert": kafka,
	} {
		pod := portalAPIPod(t, objs)
		c := pod.Containers[0]
		assert.Equal(t, "/var/run/secrets/zaentrum/pass/key", envByName(c)["PORTAL_PASS_KEY_FILE"].Value, name)
		var mount *corev1.VolumeMount
		for i := range c.VolumeMounts {
			if c.VolumeMounts[i].Name == "pass-key" {
				mount = &c.VolumeMounts[i]
			}
		}
		require.NotNil(t, mount, "%s: the key is mounted", name)
		assert.Equal(t, "/var/run/secrets/zaentrum/pass", mount.MountPath, name)
		assert.True(t, mount.ReadOnly, name)
		assert.Empty(t, mount.SubPath, "%s: a subPath mount never sees a replaced key", name)
		var vol *corev1.Volume
		for i := range pod.Volumes {
			if pod.Volumes[i].Name == "pass-key" {
				vol = &pod.Volumes[i]
			}
		}
		require.NotNil(t, vol, name)
		require.NotNil(t, vol.Secret, name)
		assert.Equal(t, "zaentrum-portal-pass", vol.Secret.SecretName, name)
		require.NotNil(t, vol.Secret.Optional, name)
		assert.True(t, *vol.Secret.Optional, "%s: without the Secret portal-api starts", name)
		for _, e := range c.Env {
			assert.False(t, e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == "zaentrum-portal-pass",
				"%s: the key is no environment variable, which a replaced key would not reach", name)
		}
	}
	// The bus's certificate is still mounted beside it.
	c := portalAPIPod(t, kafka).Containers[0]
	assert.Len(t, c.VolumeMounts, 2)
}

// 19.C5: a plain Helm install makes the key itself — an ECDSA key on P-256 in
// PEM, another for each install — and reads it back on an upgrade, never
// rotating it; the operator's render carries none, as it makes the key.
func TestRC19C5APlainHelmInstallMakesThePassKey(t *testing.T) {
	read := func(objs []*unstructured.Unstructured) *ecdsa.PrivateKey {
		t.Helper()
		block, _ := pem.Decode([]byte(secretData(t, objs, "zaentrum-portal-pass")["key"]))
		require.NotNil(t, block)
		assert.Equal(t, "EC PRIVATE KEY", block.Type)
		k, err := x509.ParseECPrivateKey(block.Bytes)
		require.NoError(t, err)
		assert.Equal(t, elliptic.P256(), k.Curve)
		return k
	}
	first, second := read(helmRender(t, nil)), read(helmRender(t, nil))
	assert.False(t, first.Equal(second), "two installs share no key")

	der, err := x509.MarshalECPrivateKey(first)
	require.NoError(t, err)
	kept := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	live := newCluster(t, &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: "zaentrum-portal-pass", Namespace: "zaentrum"},
		Data:       map[string][]byte{"key": []byte(kept)},
	})
	objs, err := render(map[string]interface{}{}, "zaentrum", false, live)
	require.NoError(t, err)
	assert.Equal(t, kept, secretData(t, objs, "zaentrum-portal-pass")["key"], "an upgrade keeps the key")

	for _, cr := range []*zaentrumv1alpha1.Zaentrum{base("zaentrum"), demoCR("zaentrum-demo")} {
		assert.Nil(t, find(t, renderCR(t, cr), "Secret", "zaentrum-portal-pass"), "the operator makes the key, not its render")
	}
}

// publicURLOf is portal-api's PORTAL_PUBLIC_URL as rendered, "" where it is
// given none.
func publicURLOf(t *testing.T, objs []*unstructured.Unstructured) string {
	t.Helper()
	return envByName(container(t, objs, "portal-api"))["PORTAL_PUBLIC_URL"].Value
}

// 19.C5: portal-api is given the platform's public address, PORTAL_PUBLIC_URL,
// mail or not — the origin users reach the platform at, from the resource's
// hostname — so that a pass names it as its issuer and nothing of a request
// chooses it: with and without mail, either identity provider, behind a proxy
// that terminates TLS, with a certificate of its own, with OpenShift's
// Routes, and from the chart's values alone.
func TestRC19C5PortalAPIIsAlwaysGivenThePublicAddress(t *testing.T) {
	withHost := func(z *zaentrumv1alpha1.Zaentrum) *zaentrumv1alpha1.Zaentrum {
		z.Spec.Hostname = "media.example.org"
		return z
	}
	ext := withHost(base("zaentrum"))
	ext.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
	ext.Spec.Identity.Issuer = "https://sso.example.org/realms/x"
	proxy := withHost(base("zaentrum"))
	proxy.Spec.Identity.IssuerScheme = "https"
	tls := withHost(base("zaentrum"))
	tls.Spec.TLS = &zaentrumv1alpha1.TLSSpec{}
	mail := withHost(mailCR(zaentrumv1alpha1.MailSpec{Host: "smtp.example.org", From: "noreply@example.org"}))
	for name, c := range map[string]struct {
		objs []*unstructured.Unstructured
		want string
	}{
		"no mail":                   {renderCR(t, withHost(base("zaentrum"))), "http://media.example.org"},
		"mail":                      {renderCR(t, mail), "http://media.example.org"},
		"outside identity provider": {renderCR(t, ext), "http://media.example.org"},
		"https proxy":               {renderCR(t, proxy), "https://media.example.org"},
		"spec.tls":                  {renderCR(t, tls), "https://media.example.org"},
		"routes":                    {renderCR(t, withHost(demoCR("zaentrum-demo"))), "https://media.example.org"},
		"helm install":              {helmRender(t, map[string]interface{}{"global": map[string]interface{}{"hostname": "media.example.org"}}), "http://media.example.org"},
	} {
		assert.Equal(t, c.want, publicURLOf(t, c.objs), name)
		assert.Equal(t, name == "mail", portalMailEnv(t, c.objs)["PORTAL_MAIL_HOST"].Value != "", "%s: mail is given where it is set up, and the address either way", name)
	}
}

// #38: an addon is told the platform's public address as zaentrum.publicURL,
// exactly portal-api's PORTAL_PUBLIC_URL, which a pass's issuer starts with:
// in each setup portal-api is given it in, and with an issuer of the
// platform's own whose scheme differs from the platform's.
func TestAnAddonIsToldThePublicAddressPortalAPIIs(t *testing.T) {
	withHost := func(z *zaentrumv1alpha1.Zaentrum) *zaentrumv1alpha1.Zaentrum {
		z.Spec.Hostname = "media.example.org"
		return z
	}
	ext := withHost(base("zaentrum"))
	ext.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
	ext.Spec.Identity.Issuer = "https://sso.example.org/realms/x"
	own := withHost(base("zaentrum"))
	own.Spec.Identity.Issuer = "https://media.example.org/auth/realms/zaentrum"
	proxy := withHost(base("zaentrum"))
	proxy.Spec.Identity.IssuerScheme = "https"
	tls := withHost(base("zaentrum"))
	tls.Spec.TLS = &zaentrumv1alpha1.TLSSpec{}
	mail := withHost(mailCR(zaentrumv1alpha1.MailSpec{Host: "smtp.example.org", From: "noreply@example.org"}))
	for name, c := range map[string]struct {
		z    *zaentrumv1alpha1.Zaentrum
		want string
	}{
		"no mail":                   {withHost(base("zaentrum")), "http://media.example.org"},
		"mail":                      {mail, "http://media.example.org"},
		"outside identity provider": {ext, "http://media.example.org"},
		"an issuer of its own":      {own, "http://media.example.org"},
		"https proxy":               {proxy, "https://media.example.org"},
		"spec.tls":                  {tls, "https://media.example.org"},
		"routes":                    {withHost(demoCR("zaentrum-demo")), "https://media.example.org"},
	} {
		vals, err := AddonPlatformValues(c.z)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, vals["publicURL"], name)
		assert.Equal(t, publicURLOf(t, renderCR(t, c.z)), vals["publicURL"], "%s: as portal-api is given it", name)
	}
}

// 19.C5: a restore clears the pass keys of portal-api's restored database, so
// that no key of the dump's day is served again, whatever the database is
// called; it names it by PGDATABASE alone. The restore Job is told which
// database is portal-api's.
func TestRC19C5ARestoreClearsThePassKeys(t *testing.T) {
	for _, portal := range []string{"portal", "kat'a log;x"} {
		names := []string{"chino", "katalog", "keycloak", portal}
		run := runRestore(t, names, "PORTAL_DATABASE="+portal)
		require.Equal(t, 0, run.exit, run.output())
		cleared := psqlCalls(run.calls, "DELETE FROM pass_keys")
		require.Len(t, cleared, 1, run.output())
		assert.Equal(t, portal, cleared[0].PGDatabase, "the restored portal-api's database, by PGDATABASE")
		assert.Equal(t, portal, cleared[0].Database)
		assert.NotContains(t, cleared[0].SQL, portal)
		namesOnlyAsValues(t, run.calls, names)
	}
	run := runRestore(t, platformDatabases("katalog"))
	require.Equal(t, 0, run.exit, run.output())
	assert.Empty(t, psqlCalls(run.calls, "pass_keys"), "told no database of portal-api's, the restore clears none")

	job := find(t, helmRender(t, map[string]interface{}{"backup": map[string]interface{}{"restore": "2026-10-04T00-00-05Z"},
		"databases": map[string]interface{}{"portal": "portal_beta"}}), "Job", "postgres-restore")
	require.NotNil(t, job)
	var j batchv1.Job
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(job.Object, &j))
	assert.Equal(t, "portal_beta", envByName(j.Spec.Template.Spec.InitContainers[0])["PORTAL_DATABASE"].Value)
}

// 19.C5: the pass key's file is 0440, and portal-api's pod reads it by its
// group: off OpenShift the group 65532 owns the pod's volumes; on OpenShift
// the SCC gives the pod a group, and the chart names none, as it names no
// user there.
func TestRC19C5ThePassKeyIsReadByThePodsGroupAlone(t *testing.T) {
	for _, openShift := range []bool{false, true} {
		v := NewValues(base("zaentrum"))
		v.OpenShift = openShift
		objs, err := Render(v)
		require.NoError(t, err)
		pod := portalAPIPod(t, objs)
		var vol *corev1.Volume
		for i := range pod.Volumes {
			if pod.Volumes[i].Name == "pass-key" {
				vol = &pod.Volumes[i]
			}
		}
		require.NotNil(t, vol)
		require.NotNil(t, vol.Secret.DefaultMode, "openShift=%v", openShift)
		assert.Equal(t, int32(0o440), *vol.Secret.DefaultMode, "openShift=%v", openShift)
		require.NotNil(t, pod.SecurityContext)
		if openShift {
			assert.Nil(t, pod.SecurityContext.FSGroup, "the SCC gives the group")
			assert.Nil(t, pod.SecurityContext.RunAsUser)
		} else {
			require.NotNil(t, pod.SecurityContext.FSGroup)
			assert.Equal(t, int64(65532), *pod.SecurityContext.FSGroup)
			assert.Equal(t, int64(65532), *pod.SecurityContext.RunAsUser)
		}
		assert.True(t, *pod.SecurityContext.RunAsNonRoot)
	}
}

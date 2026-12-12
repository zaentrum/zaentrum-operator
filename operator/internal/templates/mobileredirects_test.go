package templates

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// The redirect URIs of the phone apps (3.C21 of the specification): the
// published app's own, the one every build had before it, and a fork's.
const (
	ownRedirect     = "io.github.zaentrum.chino:/oauth/callback"
	earlierRedirect = "cloud.nalet.chino:/oauth/callback"
	forkRedirect    = "org.example.films:/oauth/callback"
)

// namedRedirects is what chino-api is told to name in /api/config; nil where
// it is told nothing, and then it leaves the field out.
func namedRedirects(t *testing.T, objs []*unstructured.Unstructured) []string {
	t.Helper()
	v, ok := chinoAPIEnv(t, objs)["OIDC_REDIRECT_URIS_MOBILE"]
	if !ok {
		return nil
	}
	assert.NotEmpty(t, v, "nothing to name: no variable")
	return strings.Split(v, ",")
}

// 3.C21: with the bundled realm chino-api names exactly the redirect URIs its
// client chino-mobile has, in a new realm and in one the realm Job keeps: the
// published app's own, the earlier one, and a fork's that
// identity.mobileRedirectUris adds, each once.
func Test3C21TheBundledRealmsRedirectsAreTheOnesNamed(t *testing.T) {
	fork := base("zaentrum")
	fork.Spec.Identity.MobileRedirectURIs = []string{forkRedirect, ownRedirect, forkRedirect}
	itself := base("zaentrum")
	itself.Spec.Identity.MobileClientID = "chino-mobile"
	for name, c := range map[string]struct {
		z    *zaentrumv1alpha1.Zaentrum
		want []string
	}{
		"nothing set":                {base("zaentrum"), []string{ownRedirect, earlierRedirect}},
		"a fork's":                   {fork, []string{ownRedirect, earlierRedirect, forkRedirect}},
		"the realm's client by name": {itself, []string{ownRedirect, earlierRedirect}},
	} {
		objs := renderCR(t, c.z)
		assert.Equal(t, c.want, realmClients(t, objs)["chino-mobile"].RedirectURIs, "%s: a new realm", name)
		assert.Equal(t, c.want, jobClients(t, realmJob(t, c.z))["chino-mobile"].RedirectURIs, "%s: a realm that exists", name)
		assert.Equal(t, c.want, namedRedirects(t, objs), "%s: chino-api", name)
	}
	assert.Equal(t, []string{ownRedirect, earlierRedirect}, namedRedirects(t, helmRender(t, nil)), "a helm install")
}

// 3.C21: what is registered at an external provider, or for a client the admin
// made in the bundled realm, the chart can't know: chino-api names what
// identity.mobileRedirectUris says and nothing else, not the published app's
// either, and without it has no variable at all.
func Test3C21AClientOfTheAdminsIsNamedOnlyWhatTheAdminSays(t *testing.T) {
	external := func() *zaentrumv1alpha1.Zaentrum {
		z := base("zaentrum-beta")
		z.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
		z.Spec.Identity.Issuer = "https://sso.example.org/realms/example"
		return z
	}
	theirs := func() *zaentrumv1alpha1.Zaentrum {
		z := base("zaentrum")
		z.Spec.Identity.MobileClientID = "pocket"
		return z
	}
	for name, cr := range map[string]func() *zaentrumv1alpha1.Zaentrum{"external": external, "a client of their own": theirs} {
		assert.Nil(t, namedRedirects(t, renderCR(t, cr())), "%s: nothing said, nothing named", name)
		z := cr()
		z.Spec.Identity.MobileRedirectURIs = []string{ownRedirect}
		assert.Equal(t, []string{ownRedirect}, namedRedirects(t, renderCR(t, z)), name)
	}
}

// 3.C21: a redirect URI is an app's id and ":/oauth/callback". A wildcard, a
// web address or a name without a dot would let a sign-in's code go elsewhere,
// and a space, a bar or a comma would break the lists it is written into. The
// resource refuses them, and so does the chart, for a helm install.
func Test3C21OnlyAnAppsOwnRedirectIsTaken(t *testing.T) {
	raw, err := os.ReadFile("../../config/crd/zaentrum.io_zaentrums.yaml")
	require.NoError(t, err)
	b, err := yaml.YAMLToJSON(raw)
	require.NoError(t, err)
	var crd map[string]any
	require.NoError(t, json.Unmarshal(b, &crd))
	versions, _, _ := unstructured.NestedSlice(crd, "spec", "versions")
	require.Len(t, versions, 1)
	field, ok, _ := unstructured.NestedMap(versions[0].(map[string]any), "schema", "openAPIV3Schema", "properties",
		"spec", "properties", "identity", "properties", "mobileRedirectUris")
	require.True(t, ok)
	assert.EqualValues(t, 8, field["maxItems"])
	pattern := regexp.MustCompile(field["items"].(map[string]any)["pattern"].(string))

	renders := func(uri string) error {
		_, err := render(map[string]interface{}{"identity": map[string]interface{}{"mobileRedirectUris": []interface{}{uri}}}, "zaentrum", false, nil)
		return err
	}
	for _, uri := range []string{ownRedirect, earlierRedirect, forkRedirect, "org.example.my-films2:/oauth/callback", "a.b:/oauth/callback"} {
		assert.True(t, pattern.MatchString(uri), "the resource takes %q", uri)
		assert.NoError(t, renders(uri), "the chart takes %q", uri)
	}
	for _, uri := range []string{"", "*", "org.example.films:/*", "https://example.org/oauth/callback", "https:/oauth/callback",
		"films:/oauth/callback", "javascript:/oauth/callback", "org.example.films://oauth/callback", "org.example.films:/oauth/callback/",
		"org.example.films:/oauth/callback?x=1", "org.example.films.debug:/oauth", "Org.Example.Films:/oauth/callback", "org.example_films:/oauth/callback",
		"org..films:/oauth/callback", ".org.films:/oauth/callback", "1.films:/oauth/callback", forkRedirect + " " + ownRedirect, forkRedirect + "," + ownRedirect,
		forkRedirect + "|x", forkRedirect + "\n", "\n" + forkRedirect} {
		assert.False(t, pattern.MatchString(uri), "the resource refuses %q", uri)
		assert.Error(t, renders(uri), "the chart refuses %q", uri)
	}
}

// 3.C21: a helm install is held to the resource's limits too: at most 8
// redirect URIs, each at most 255 characters, and a refusal that says which
// limit it is.
func Test3C21TheChartHoldsTheResourcesLimits(t *testing.T) {
	raw, err := os.ReadFile("../../config/crd/zaentrum.io_zaentrums.yaml")
	require.NoError(t, err)
	b, err := yaml.YAMLToJSON(raw)
	require.NoError(t, err)
	var crd map[string]any
	require.NoError(t, json.Unmarshal(b, &crd))
	versions, _, _ := unstructured.NestedSlice(crd, "spec", "versions")
	require.Len(t, versions, 1)
	field, ok, _ := unstructured.NestedMap(versions[0].(map[string]any), "schema", "openAPIV3Schema", "properties",
		"spec", "properties", "identity", "properties", "mobileRedirectUris")
	require.True(t, ok)
	require.EqualValues(t, 8, field["maxItems"])
	require.EqualValues(t, 255, field["items"].(map[string]any)["maxLength"])

	renders := func(uris ...string) error {
		list := make([]interface{}, 0, len(uris))
		for _, u := range uris {
			list = append(list, u)
		}
		_, err := render(map[string]interface{}{"identity": map[string]interface{}{"mobileRedirectUris": list}}, "zaentrum", false, nil)
		return err
	}
	apps := func(n int) []string {
		var out []string
		for i := 0; i < n; i++ {
			out = append(out, fmt.Sprintf("org.example.app%d:/oauth/callback", i))
		}
		return out
	}
	assert.NoError(t, renders(apps(8)...), "8")
	err = renders(apps(9)...)
	require.Error(t, err, "9")
	assert.Contains(t, err.Error(), "at most 8 redirect URIs, and 9 are given")
	err = renders(append(apps(8), apps(1)...)...)
	require.Error(t, err, "9, one of them twice: the resource counts them as given")
	assert.Contains(t, err.Error(), "at most 8 redirect URIs")

	const suffix = ":/oauth/callback"
	longest := "org." + strings.Repeat("a", 255-len("org.")-len(suffix)) + suffix
	require.Len(t, longest, 255)
	assert.True(t, regexp.MustCompile(field["items"].(map[string]any)["pattern"].(string)).MatchString(longest), "the resource takes it")
	assert.NoError(t, renders(longest), "255 characters")
	tooLong := "org.a" + longest[len("org."):]
	require.Len(t, tooLong, 256)
	err = renders(tooLong)
	require.Error(t, err, "256 characters")
	assert.Contains(t, err.Error(), "a redirect URI has at most 255 characters")
	assert.Contains(t, err.Error(), "has 256")
}

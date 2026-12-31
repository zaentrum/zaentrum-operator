package templates

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// signingKeyOf is the Secret and the key a Deployment's STREAM_SIGNING_KEY comes
// from; "" where it names none.
func signingKeyOf(t *testing.T, objs []*unstructured.Unstructured, name string) string {
	t.Helper()
	d := find(t, objs, "Deployment", name)
	require.NotNil(t, d, name)
	containers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "containers")
	for _, c := range containers {
		env, _, _ := unstructured.NestedSlice(c.(map[string]any), "env")
		for _, e := range env {
			m := e.(map[string]any)
			if m["name"] != "STREAM_SIGNING_KEY" {
				continue
			}
			assert.NotContains(t, m, "value", "%s: the key stands in the file", name)
			secret, _, _ := unstructured.NestedString(m, "valueFrom", "secretKeyRef", "name")
			key, _, _ := unstructured.NestedString(m, "valueFrom", "secretKeyRef", "key")
			return secret + "/" + key
		}
	}
	return ""
}

// K.C52: chino-api signs what it tells katalog-manager of how many people say that
// a title is the wrong one, with a key both derive from the stream signing key: in
// every profile both read the same Secret, chino-api knows where katalog-manager
// is, and it is given no account of its own at the identity provider.
func TestKC52BothEndsOfTheWrongCountReadOneKey(t *testing.T) {
	external := base("zaentrum-beta")
	external.Spec.Identity.Mode = zaentrumv1alpha1.IdentityExternal
	external.Spec.Identity.Issuer = "https://sso.example.org/realms/example"
	external.Spec.Databases.Mode = "external"
	external.Spec.Databases.External.Host = "postgres.example.org"
	given := base("zaentrum")
	given.Spec.Secrets.External = true
	yes := true
	for name, objs := range map[string][]*unstructured.Unstructured{
		"operator":                renderCR(t, base("zaentrum")),
		"demo":                    renderCR(t, demoCR("zaentrum-demo")),
		"external":                renderCR(t, external),
		"Secrets given":           renderCR(t, given),
		"with automations":        renderCR(t, automationsCR(&zaentrumv1alpha1.AutomationsSpec{Enabled: &yes})),
		"helm install":            helmRender(t, nil),
		"helm with a live worker": helmRender(t, map[string]interface{}{"liveWorker": map[string]interface{}{"enabled": true}}),
	} {
		assert.Equal(t, "zaentrum-stream-signing/key", signingKeyOf(t, objs, "chino-api"), name)
		assert.Equal(t, "zaentrum-stream-signing/key", signingKeyOf(t, objs, "katalog-manager-api"), name)
		env := chinoAPIEnv(t, objs)
		assert.Equal(t, "http://katalog-manager-api", env["KATALOG_MANAGER_URL"], name)
		for of := range env {
			assert.False(t, strings.Contains(of, "CLIENT_SECRET"), "%s: chino-api is given %s", name, of)
		}
		// The key's value is in its Secret alone.
		for _, o := range objs {
			if o.GetKind() != "Secret" || o.GetName() != "zaentrum-stream-signing" {
				continue
			}
			value := secretData(t, objs, "zaentrum-stream-signing")["key"]
			raw, err := base64.StdEncoding.DecodeString(value)
			require.NoError(t, err, name)
			assert.GreaterOrEqual(t, len(raw), 16, "%s: the services take no shorter key", name)
			for _, other := range objs {
				if other.GetKind() == "Secret" && other.GetName() == "zaentrum-stream-signing" {
					continue
				}
				text, err := yaml.Marshal(other.Object)
				require.NoError(t, err)
				assert.False(t, strings.Contains(string(text), value), "%s: %s %s holds the key", name, other.GetKind(), other.GetName())
			}
		}
	}
}

// K.C52: the older ways to install give both the key, too, and chino-api
// katalog-manager's address where the default, port 80, is not it.
func TestKC52TheOlderProfilesGiveBothTheKey(t *testing.T) {
	text, err := os.ReadFile("../../../deploy/compose/docker-compose.yml")
	require.NoError(t, err)
	var compose struct {
		Services map[string]struct {
			Environment map[string]any `json:"environment"`
		} `json:"services"`
	}
	require.NoError(t, yaml.Unmarshal(text, &compose))
	chino, manager := compose.Services["chino-api"].Environment, compose.Services["katalog-manager-api"].Environment
	assert.NotEmpty(t, chino["STREAM_SIGNING_KEY"])
	assert.Equal(t, manager["STREAM_SIGNING_KEY"], chino["STREAM_SIGNING_KEY"])
	assert.Equal(t, "http://katalog-manager-api:8080", chino["KATALOG_MANAGER_URL"])

	var objs []*unstructured.Unstructured
	for _, file := range []string{"chino.yaml", "manage.yaml"} {
		text, err := os.ReadFile("../../../deploy/base/" + file)
		require.NoError(t, err)
		for _, doc := range strings.Split(string(text), "\n---\n") {
			o := &unstructured.Unstructured{}
			require.NoError(t, yaml.Unmarshal([]byte(doc), &o.Object), file)
			objs = append(objs, o)
		}
	}
	assert.Equal(t, "zaentrum-stream-signing/key", signingKeyOf(t, objs, "chino-api"))
	assert.Equal(t, "zaentrum-stream-signing/key", signingKeyOf(t, objs, "katalog-manager-api"))
	assert.NotNil(t, find(t, objs, "Service", "katalog-manager-api"), "chino-api's default address")
}

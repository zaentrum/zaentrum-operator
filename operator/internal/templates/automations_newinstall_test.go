package templates

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// A new install has automations on: the sample resource, the appliance's,
// which is made from it, and the example OperatorHub's form starts from say
// enabled: true. The chart's own values say nothing, as they reach an updated
// release too.
func TestRC41ANewInstallHasAutomationsOn(t *testing.T) {
	read := func(file string) []byte {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		return raw
	}
	resources := map[string][]byte{
		"the sample":    read("../../config/samples/zaentrum_v1alpha1_zaentrum.yaml"),
		"the appliance": read("../../../deploy/allinone/manifests/20-zaentrum.yaml"),
	}
	var csv struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	require.NoError(t, yaml.Unmarshal(read("../../bundle/manifests/zaentrum-operator.clusterserviceversion.yaml"), &csv))
	var examples []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(csv.Metadata.Annotations["alm-examples"]), &examples))
	for _, e := range examples {
		var kind struct {
			Kind string `json:"kind"`
		}
		require.NoError(t, json.Unmarshal(e, &kind))
		if kind.Kind == "Zaentrum" {
			resources["OperatorHub's example"] = e
		}
	}
	require.Len(t, resources, 3)

	for name, raw := range resources {
		var z zaentrumv1alpha1.Zaentrum
		require.NoError(t, yaml.Unmarshal(raw, &z), name)
		require.NotNil(t, z.Spec.Automations, "%s: spec.automations", name)
		require.NotNil(t, z.Spec.Automations.Enabled, "%s: spec.automations.enabled", name)
		assert.True(t, *z.Spec.Automations.Enabled, name)
		assert.Zero(t, z.Spec.Automations.RunsKeptDays, "%s: the days are the default", name)
		if strings.TrimSpace(string(z.Spec.Identity.Mode)) == "" {
			z.Spec.Identity.Mode = zaentrumv1alpha1.IdentityBundled
		}
		assert.Equal(t, map[string]string{"PORTAL_AUTOMATIONS_ENABLED": "true"},
			portalAutomationsEnv(t, renderCR(t, &z)), name)
	}
	assert.Empty(t, portalAutomationsEnv(t, helmRender(t, nil)))
}

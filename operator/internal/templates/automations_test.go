package templates

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// The switch of the platform's automations (spec/portal/operations.md, The
// switch, in the resource; R.C41 without the floor): spec.automations, the
// chart's automations values of the same names, and what portal-api is given.

func automationsCR(a *zaentrumv1alpha1.AutomationsSpec) *zaentrumv1alpha1.Zaentrum {
	z := base("zaentrum")
	// With a uid, as the cluster's has, so that the record of what makes the
	// backups' sets is rendered.
	z.UID = "z-uid"
	z.Spec.Automations = a
	return z
}

// portalAutomationsEnv is portal-api's environment that is the switch:
// PORTAL_AUTOMATIONS_*, by name and value.
func portalAutomationsEnv(t *testing.T, objs []*unstructured.Unstructured) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name, e := range envByName(container(t, objs, "portal-api")) {
		if strings.HasPrefix(name, "PORTAL_AUTOMATIONS_") {
			out[name] = e.Value
		}
	}
	return out
}

// A platform whose resource, or whose release's values, say nothing of
// automations renders what it rendered before there was the field, so nothing
// starts again on an update: portal-api is byte for byte the render of the
// chart without it (testdata/portal-api-before-automations.yaml), and neither
// it nor the backups' record names automations.
func TestRC41WithoutAutomationsNothingChanges(t *testing.T) {
	want, err := os.ReadFile("testdata/portal-api-before-automations.yaml")
	require.NoError(t, err)

	for name, objs := range map[string][]*unstructured.Unstructured{
		"no spec.automations":    renderCR(t, automationsCR(nil)),
		"an empty one":           renderCR(t, automationsCR(&zaentrumv1alpha1.AutomationsSpec{})),
		"the values as they are": renderCR(t, base("zaentrum")),
	} {
		got, err := yaml.Marshal(find(t, objs, "Deployment", "portal-api").Object)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s: portal-api changed, and would start again", name)
	}
	record := find(t, renderCR(t, automationsCR(nil)), "ConfigMap", BackupRecordName)
	require.NotNil(t, record)
	assert.NotContains(t, record.Object["data"].(map[string]interface{})["resource"], "automations")

	for name, vals := range map[string]map[string]interface{}{
		"helm install":          nil,
		"helm, an empty map":    {"automations": map[string]interface{}{}},
		"helm, both null":       {"automations": map[string]interface{}{"enabled": nil, "runsKeptDays": nil}},
		"helm, the map is null": {"automations": nil},
	} {
		assert.Empty(t, portalAutomationsEnv(t, helmRender(t, vals)), name)
	}
}

// portal-api is given what is set and nothing else: enabled false is set, and
// written; a setting left out is not written.
func TestRC41PortalAPIIsGivenWhatIsSet(t *testing.T) {
	yes, no := true, false
	for name, c := range map[string]struct {
		spec zaentrumv1alpha1.AutomationsSpec
		want map[string]string
	}{
		"on":   {zaentrumv1alpha1.AutomationsSpec{Enabled: &yes}, map[string]string{"PORTAL_AUTOMATIONS_ENABLED": "true"}},
		"off":  {zaentrumv1alpha1.AutomationsSpec{Enabled: &no}, map[string]string{"PORTAL_AUTOMATIONS_ENABLED": "false"}},
		"days": {zaentrumv1alpha1.AutomationsSpec{RunsKeptDays: 7}, map[string]string{"PORTAL_AUTOMATIONS_RUNS_KEPT_DAYS": "7"}},
		"both": {zaentrumv1alpha1.AutomationsSpec{Enabled: &yes, RunsKeptDays: 365},
			map[string]string{"PORTAL_AUTOMATIONS_ENABLED": "true", "PORTAL_AUTOMATIONS_RUNS_KEPT_DAYS": "365"}},
	} {
		assert.Equal(t, c.want, portalAutomationsEnv(t, renderCR(t, automationsCR(&c.spec))), "operator, %s", name)

		// The chart's values have the same names.
		raw, err := json.Marshal(map[string]interface{}{"automations": c.spec})
		require.NoError(t, err)
		var vals map[string]interface{}
		require.NoError(t, json.Unmarshal(raw, &vals))
		assert.Equal(t, c.want, portalAutomationsEnv(t, helmRender(t, vals)), "helm, %s", name)
	}
	// As --set gives a number.
	assert.Equal(t, map[string]string{"PORTAL_AUTOMATIONS_RUNS_KEPT_DAYS": "30"},
		portalAutomationsEnv(t, helmRender(t, map[string]interface{}{"automations": map[string]interface{}{"runsKeptDays": int64(30)}})))
}

// A change of one of the two starts portal-api again and nothing else: every
// other object of the platform and every hook renders the same, but the
// ConfigMap that says what made the backups' sets, which holds the resource as
// it is and no pod reads at its start.
func TestRC41AChangeStartsPortalAPIAndNothingElse(t *testing.T) {
	yes, no := true, false
	before := renderCR(t, automationsCR(&zaentrumv1alpha1.AutomationsSpec{Enabled: &yes, RunsKeptDays: 90}))
	for name, spec := range map[string]zaentrumv1alpha1.AutomationsSpec{
		"switched off": {Enabled: &no, RunsKeptDays: 90},
		"other days":   {Enabled: &yes, RunsKeptDays: 30},
	} {
		after := renderCR(t, automationsCR(&spec))
		require.Len(t, after, len(before), name)
		var changed []string
		for _, o := range before {
			got := find(t, after, o.GetKind(), o.GetName())
			require.NotNil(t, got, "%s: %s %s", name, o.GetKind(), o.GetName())
			if !assert.ObjectsAreEqual(o.Object, got.Object) {
				changed = append(changed, o.GetKind()+"/"+o.GetName())
			}
		}
		assert.ElementsMatch(t, []string{"ConfigMap/" + BackupRecordName, "Deployment/portal-api"}, changed, name)
		assert.NotEqual(t, container(t, before, "portal-api"), container(t, after, "portal-api"), "%s: portal-api's pod", name)
	}
}

// The chart's values refuse what the resource refuses: a value outside its
// range, and one of another kind.
func TestRC41TheChartRefusesWhatTheResourceRefuses(t *testing.T) {
	for field, bad := range map[string][]interface{}{
		"runsKeptDays": {0, 6, 366, -7, 7.5, float64(1e30), "30", "", true},
		"enabled":      {"true", "false", "yes", 0, 1},
	} {
		for _, v := range bad {
			_, err := render(map[string]interface{}{"automations": map[string]interface{}{field: v}}, "zaentrum", false, nil)
			if assert.Error(t, err, "automations.%s: %#v", field, v) {
				assert.Contains(t, err.Error(), "automations."+field)
			}
		}
	}
	for _, v := range []interface{}{"on", true, []interface{}{}} {
		_, err := render(map[string]interface{}{"automations": v}, "zaentrum", false, nil)
		if assert.Error(t, err, "automations: %#v", v) {
			assert.Contains(t, err.Error(), "automations is a map")
		}
	}
	for _, days := range []interface{}{7, 365, float64(90)} {
		helmRender(t, map[string]interface{}{"automations": map[string]interface{}{"runsKeptDays": days}})
	}
}

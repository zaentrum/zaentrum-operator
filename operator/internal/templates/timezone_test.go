package templates

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// The platform's time zone (spec/portal/operations.md, The switch, in the
// resource; R.C41): spec.timeZone, the chart's value timeZone, and
// PORTAL_TIME_ZONE of portal-api.

// A platform without a zone renders what it rendered before there was the
// field: portal-api byte for byte.
func TestRC41WithoutATimeZoneNothingChanges(t *testing.T) {
	want, err := os.ReadFile("testdata/portal-api-before-automations.yaml")
	require.NoError(t, err)
	got, err := yaml.Marshal(find(t, renderCR(t, automationsCR(nil)), "Deployment", "portal-api").Object)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))

	for name, vals := range map[string]map[string]interface{}{
		"helm install": nil,
		"empty":        {"timeZone": ""},
		"null":         {"timeZone": nil},
	} {
		assert.NotContains(t, envByName(container(t, helmRender(t, vals), "portal-api")), "PORTAL_TIME_ZONE", name)
	}
}

// A zone that is set is given to portal-api as it is written, one the
// database does not hold too: portal-api judges that.
func TestRC41PortalAPIIsGivenTheTimeZone(t *testing.T) {
	for _, zone := range []string{"Europe/Zurich", "UTC", "Etc/GMT+2", "America/Argentina/Buenos_Aires", "No/Such-Place", strings.Repeat("a", 64)} {
		z := automationsCR(nil)
		z.Spec.TimeZone = zone
		assert.Equal(t, zone, envByName(container(t, renderCR(t, z), "portal-api"))["PORTAL_TIME_ZONE"].Value, "operator")
		assert.Equal(t, zone, envByName(container(t, helmRender(t, map[string]interface{}{"timeZone": zone}), "portal-api"))["PORTAL_TIME_ZONE"].Value, "helm")
	}
}

// The chart refuses what the resource refuses.
func TestRC41TheChartRefusesATimeZoneTheResourceRefuses(t *testing.T) {
	for _, v := range []interface{}{"Europe/Zurich ", "/Europe", "Europe/", "Europe//Zurich", "../etc", "Europe/Zürich", "UTC\n", strings.Repeat("a", 65), 2, true} {
		_, err := render(map[string]interface{}{"timeZone": v}, "zaentrum", false, nil)
		if assert.Error(t, err, "timeZone: %#v", v) {
			assert.Contains(t, err.Error(), "timeZone is a name of the time zone database")
		}
	}
}

package templates

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

// portal-api has 256 MiB, and its Go runtime is told nine tenths of that,
// whichever way the chart is rendered: with one moved and not the other, the
// process ends at its limit, or collects garbage for nothing.
func TestPortalAPIKnowsItsMemoryLimit(t *testing.T) {
	for name, c := range map[string]corev1.Container{
		"operator": container(t, renderCR(t, base("zaentrum")), "portal-api"),
		"helm":     container(t, helmRender(t, nil), "portal-api"),
	} {
		limit := c.Resources.Limits.Memory().Value()
		assert.Equal(t, int64(256<<20), limit, name)
		assert.Equal(t, int64(32<<20), c.Resources.Requests.Memory().Value(), name)

		told, ok := strings.CutSuffix(envByName(c)["GOMEMLIMIT"].Value, "MiB")
		require.True(t, ok, name)
		mib, err := strconv.ParseInt(told, 10, 64)
		require.NoError(t, err, name)
		assert.InDelta(t, 0.9, float64(mib<<20)/float64(limit), 0.01, name)
	}
}

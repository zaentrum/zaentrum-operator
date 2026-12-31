package templates

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

// portal-api has 256 MiB of its own, and its Go runtime is told nine tenths of
// that, whichever way the chart is rendered: with one moved and not the other,
// the process ends at its limit, or collects garbage for nothing. Beside it the
// process of an automation's script has room for all it may write to, 96 MiB,
// which portal-api's runtime is not told of; below the sum portal-api runs no
// script.
func TestPortalAPIKnowsItsMemoryLimit(t *testing.T) {
	for name, c := range map[string]corev1.Container{
		"operator": container(t, renderCR(t, base("zaentrum")), "portal-api"),
		"helm":     container(t, helmRender(t, nil), "portal-api"),
	} {
		limit := c.Resources.Limits.Memory().Value()
		const own, script = int64(256 << 20), int64(96 << 20)
		assert.Equal(t, own+script, limit, name)
		assert.Equal(t, int64(32<<20), c.Resources.Requests.Memory().Value(), name)

		told, ok := strings.CutSuffix(envByName(c)["GOMEMLIMIT"].Value, "MiB")
		require.True(t, ok, name)
		mib, err := strconv.ParseInt(told, 10, 64)
		require.NoError(t, err, name)
		assert.InDelta(t, 0.9, float64(mib<<20)/float64(own), 0.01, name)
	}
}

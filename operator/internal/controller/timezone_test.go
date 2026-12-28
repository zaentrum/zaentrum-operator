package controller

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The platform's time zone in its resource (spec/portal/operations.md, The
// switch, in the resource; R.C41): a string of the characters that names of the
// time zone database have, with no default. Whether the name exists is
// portal-api's to say.
func TestRC41TheTimeZoneSchema(t *testing.T) {
	zone := dig(canonicalSchema(t), "properties", "spec", "properties", "timeZone")
	require.NotNil(t, zone, "spec.timeZone")
	assert.Equal(t, "string", dig(zone, "type"))
	assert.Equal(t, float64(64), dig(zone, "maxLength"))
	assert.Nil(t, dig(zone, "default"))
	pattern, _ := dig(zone, "pattern").(string)
	require.NotEmpty(t, pattern)
	re := regexp.MustCompile(pattern)
	for _, ok := range []string{"", "UTC", "Europe/Zurich", "Etc/GMT+2", "America/Argentina/Buenos_Aires", "America/Port-au-Prince", "No/Such_Place"} {
		assert.True(t, re.MatchString(ok), "%q", ok)
	}
	for _, bad := range []string{" ", "Europe/Zurich ", "/Europe", "Europe/", "Europe//Zurich", "../etc", "Europe/Zürich", "UTC\n"} {
		assert.False(t, re.MatchString(bad), "%q", bad)
	}
}

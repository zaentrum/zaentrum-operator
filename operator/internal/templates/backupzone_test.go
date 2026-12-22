package templates

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

// backupManifest renders the chart's backup.yaml for spec.backup.timeZone and
// gives its text, as Helm writes it.
func backupManifest(t *testing.T, zone string) string {
	t.Helper()
	z := base("zaentrum")
	z.Spec.Backup.TimeZone = zone
	chrt, err := loadChart()
	require.NoError(t, err)
	vals, err := chartutil.ToRenderValues(chrt, NewValues(z).chartValues(),
		chartutil.ReleaseOptions{Name: "zaentrum", Namespace: z.Namespace}, chartutil.DefaultCapabilities)
	require.NoError(t, err)
	files, err := engine.Render(chrt, vals)
	require.NoError(t, err)
	for name, text := range files {
		if strings.HasSuffix(name, "/templates/backup.yaml") {
			return text
		}
	}
	t.Fatal("no templates/backup.yaml in the render")
	return ""
}

// Without spec.backup.timeZone the CronJob is byte for byte what it was before
// the field: nothing stands between the schedule and what followed it, and the
// field adds its one line there and nothing anywhere else.
func TestACronJobWithoutATimeZoneIsUnchanged(t *testing.T) {
	without := backupManifest(t, "")
	assert.NotContains(t, without, "timeZone")
	assert.Contains(t, without, "\nspec:\n  schedule: \"@daily\"\n"+
		"  # One at a time; a run missed while the cluster was down still runs within\n")

	with := backupManifest(t, "Europe/Zurich")
	const line = "\n  timeZone: \"Europe/Zurich\""
	assert.Equal(t, 1, strings.Count(with, line))
	assert.Equal(t, without, strings.Replace(with, line, "", 1))
}

// The zone is written beside the schedule, and the Jobs made from the CronJob
// are the same with it.
func TestTheCronJobTakesTheTimeZone(t *testing.T) {
	z := base("zaentrum")
	before := backupCron(t, renderWith(t, z, "", false))
	z.Spec.Backup.TimeZone = "Europe/Zurich"
	after := backupCron(t, renderWith(t, z, "", false))

	require.NotNil(t, after.Spec.TimeZone)
	assert.Equal(t, "Europe/Zurich", *after.Spec.TimeZone)
	assert.Equal(t, before.Spec.Schedule, after.Spec.Schedule)
	assert.Equal(t, before.Spec.JobTemplate, after.Spec.JobTemplate)
}

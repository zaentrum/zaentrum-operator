package templates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// R.C13: a restore whose second step was killed leaves its temporary admin in
// the realm master, and nothing said so. The realm Job, which runs after every
// restore, removes it: the accounts of exactly that form, and no other.
func TestRC13TheRealmJobRemovesALeftTemporaryAdmin(t *testing.T) {
	const left, second = "zaentrum-restore-0123456789abcdef", "zaentrum-restore-fedcba9876543210"
	others := []string{"admin", "nora", "zaentrum-restore", "zaentrum-restore-", "zaentrum-restore-0123456789abcde", "zaentrum-restore-0123456789abcdef0",
		"zaentrum-restore-0123456789ABCDEF", "zaentrum-restore-0123456789abcdeg", "my-zaentrum-restore-0123456789abcdef", "zaentrum-restore-0123456789abcdef@example.org"}
	run := func(t *testing.T, users []string, env map[string]string) (*realmRun, stepRun) {
		r := newRealmRun(t, anImportedRealm())
		saveJSON(r.dir, "master.json", users)
		return r, r.run([]string{"recovered"}, []string{"recovered"}, env)
	}
	users := func(r *realmRun) (out []string) {
		loadJSON(r.dir, "master.json", &out)
		return out
	}

	r, got := run(t, append([]string{left, second}, others...), nil)
	require.Zero(t, got.exit, got.stderr)
	assert.Equal(t, others, users(r))
	assert.Contains(t, got.stdout, "realm-config: removed the temporary admin "+left+", which a restore left in the realm master\n")
	assert.Equal(t, "removed the temporary admins a restore left: "+left+" "+second, got.said["recovered"])

	r, got = run(t, others, nil)
	require.Zero(t, got.exit, got.stderr)
	assert.Equal(t, others, users(r))
	assert.Empty(t, r.writes())
	assert.Empty(t, got.said["recovered"])

	r, got = run(t, []string{left}, map[string]string{kcadmFail: "delete users/", kcadmWhy: "HTTP error - 500"})
	assert.Equal(t, 1, got.exit)
	assert.Equal(t, "cannot remove the temporary admin "+left+" of the realm master: HTTP error - 500", got.termination)
	assert.Equal(t, []string{left}, users(r))

	// Whatever fails later in the run, the admin is gone before it; and the
	// summary says it.
	script := chartFile(t, "files/realm-config.sh")
	at := strings.Index(script, "# What a restore's recovery made")
	require.Positive(t, at)
	assert.Less(t, at, strings.Index(script, `done <<<"$REALM_CLIENTS"`))
	assert.Contains(t, script, `[ -z "$recovered" ] || summary+=`)
}

// The job that runs the real provider takes ten minutes: a pull request that
// touches nothing it runs is spared it, and main never is.
func TestTheRealProviderRunsForWhatItTests(t *testing.T) {
	raw, err := os.ReadFile("../../../.github/workflows/ci.yml")
	require.NoError(t, err)
	var ci struct {
		Jobs map[string]struct {
			If      string
			Needs   string
			Outputs map[string]string
			Steps   []struct {
				ID, If, Uses, Run string
				With              map[string]any
				Env               map[string]string
			}
		}
	}
	require.NoError(t, yaml.Unmarshal(raw, &ci))
	job := ci.Jobs["restore-identity"]
	require.NotEmpty(t, job.Steps)
	assert.Equal(t, "restore-paths", job.Needs)
	assert.Equal(t, "github.event_name != 'pull_request' || needs.restore-paths.outputs.changed == 'true'", job.If)
	paths := ci.Jobs["restore-paths"]
	assert.Equal(t, "${{ steps.filter.outputs.restore }}", paths.Outputs["changed"])
	var filters map[string][]string
	for _, s := range paths.Steps {
		if s.ID == "filter" {
			assert.Equal(t, "github.event_name == 'pull_request'", s.If)
			require.NoError(t, yaml.Unmarshal([]byte(s.With["filters"].(string)), &filters))
		}
	}
	assert.ElementsMatch(t, []string{"operator/platform/chart/**", "operator/internal/templates/**", "operator/api/**", "operator/go.mod",
		"operator/go.sum", ".github/workflows/ci.yml"}, filters["restore"])
	for _, p := range filters["restore"] {
		_, err := os.Stat(filepath.Join("../../..", strings.TrimSuffix(p, "/**")))
		assert.NoError(t, err, "%s is there", p)
	}
}

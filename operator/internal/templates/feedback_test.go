package templates

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// chino-api's bug reports take every setting from the optional Secret
// zaentrum-feedback, never from a literal, however the platform is installed:
// without the Secret the feature is off (chino-api answers 503 and /api/config
// says features.feedback false), with it the reports go where it says.
func TestBugReportSettingsComeFromTheOptionalFeedbackSecret(t *testing.T) {
	for _, objs := range map[string][]*unstructured.Unstructured{
		"operator":     renderCR(t, base("zaentrum")),
		"demo":         renderCR(t, demoCR("zaentrum-demo")),
		"helm install": helmRender(t, nil),
	} {
		chino := envByName(container(t, objs, "chino-api"))
		for env, key := range map[string]string{
			"OPENPROJECT_URL":         "url",
			"OPENPROJECT_TOKEN":       "token",
			"OPENPROJECT_PROJECT_ID":  "project-id",
			"OPENPROJECT_BUG_TYPE_ID": "bug-type-id",
		} {
			secretRef(t, chino, env, "zaentrum-feedback", key)
		}
	}
}

// 16.C26: the Secret zaentrum-feedback names its tracker's kind, and a GitLab
// project; both reach chino-api as the other keys do, from the Secret and
// optional (FEEDBACK_KIND, FEEDBACK_PROJECT), so that a Secret without them,
// as every Secret of before 16.C26, starts chino-api as it did, its four keys
// where they were. Nothing else of chino-api reads the Secret: no other
// variable, no envFrom, no volume, which an absent key would hold up.
func Test16C26TheFeedbackSecretsKindAndProjectReachChinoAPI(t *testing.T) {
	want := map[string]string{
		"OPENPROJECT_URL":         "url",
		"OPENPROJECT_TOKEN":       "token",
		"OPENPROJECT_PROJECT_ID":  "project-id",
		"OPENPROJECT_BUG_TYPE_ID": "bug-type-id",
		"FEEDBACK_KIND":           "kind",
		"FEEDBACK_PROJECT":        "project",
	}
	for name, objs := range map[string][]*unstructured.Unstructured{
		"operator":     renderCR(t, base("zaentrum")),
		"demo":         renderCR(t, demoCR("zaentrum-demo")),
		"helm install": helmRender(t, nil),
	} {
		c := container(t, objs, "chino-api")
		env := envByName(c)
		for v, key := range want {
			secretRef(t, env, v, "zaentrum-feedback", key)
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == "zaentrum-feedback" {
				if _, ok := want[e.Name]; !ok {
					t.Errorf("%s: %s also reads the Secret's %s", name, e.Name, e.ValueFrom.SecretKeyRef.Key)
				}
			}
		}
		for _, from := range c.EnvFrom {
			if from.SecretRef != nil && from.SecretRef.Name == "zaentrum-feedback" {
				t.Errorf("%s: chino-api takes the whole Secret as its environment", name)
			}
		}
		u := find(t, objs, "Deployment", "chino-api")
		var d appsv1.Deployment
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &d); err != nil {
			t.Fatal(err)
		}
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.Secret != nil && v.Secret.SecretName == "zaentrum-feedback" {
				t.Errorf("%s: the Secret is mounted as %s", name, v.Name)
			}
		}
	}
}

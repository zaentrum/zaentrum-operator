package controller

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"sigs.k8s.io/controller-runtime/pkg/client"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// The switch of the platform's automations in its resource
// (spec/portal/operations.md, The switch, in the resource; R.C41 without the
// floor).

// The schema refuses days outside 7 to 365 with its own minimum and maximum,
// in the cluster's words. It holds no default: the definition, updated under a
// resource without the field, puts none into it.
func TestRC41TheAutomationsSchema(t *testing.T) {
	automations := dig(canonicalSchema(t), "properties", "spec", "properties", "automations")
	require.NotNil(t, automations, "spec.automations")
	assert.Equal(t, "object", dig(automations, "type"))
	props, _ := dig(automations, "properties").(map[string]any)
	assert.ElementsMatch(t, []string{"enabled", "runsKeptDays"}, keysOf(props))
	assert.Equal(t, "boolean", dig(props, "enabled", "type"))
	assert.Equal(t, "integer", dig(props, "runsKeptDays", "type"))
	assert.Equal(t, float64(7), dig(props, "runsKeptDays", "minimum"))
	assert.Equal(t, float64(365), dig(props, "runsKeptDays", "maximum"))
	for f, def := range map[string]string{"enabled": "Default false.", "runsKeptDays": "Default 90."} {
		description, _ := dig(props, f, "description").(string)
		assert.Contains(t, strings.Join(strings.Fields(description), " "), def, f)
		assert.Nil(t, dig(props, f, "default"), "%s: no default in the resource", f)
		assert.Nil(t, dig(props, f, "x-kubernetes-validations"), f)
	}
	assert.Nil(t, dig(automations, "default"), "spec.automations: no default in the resource")
	assert.Nil(t, dig(automations, "required"))
	assert.Nil(t, dig(automations, "x-kubernetes-validations"))
}

// What the operator's types write keeps enabled: false apart from enabled left
// out, and a resource without the field gets none from a client that reads and
// writes it with these types.
func TestRC41OffAndLeftOutStayApart(t *testing.T) {
	for _, in := range []string{
		`{}`,
		`{"automations":{}}`,
		`{"automations":{"enabled":false}}`,
		`{"automations":{"enabled":true,"runsKeptDays":30}}`,
	} {
		var spec zaentrumv1alpha1.ZaentrumSpec
		require.NoError(t, json.Unmarshal([]byte(in), &spec), in)
		b, err := json.Marshal(spec)
		require.NoError(t, err)
		var sent, got map[string]any
		require.NoError(t, json.Unmarshal([]byte(in), &sent))
		require.NoError(t, json.Unmarshal(b, &got))
		assert.Equal(t, sent["automations"], got["automations"], in)
		_, was := sent["automations"]
		_, is := got["automations"]
		assert.Equal(t, was, is, in)
	}
	off := false
	z := &zaentrumv1alpha1.Zaentrum{}
	z.Spec.Automations = &zaentrumv1alpha1.AutomationsSpec{Enabled: &off}
	cp := z.DeepCopy()
	*cp.Spec.Automations.Enabled = true
	assert.False(t, *z.Spec.Automations.Enabled, "a copy shares nothing")
}

// An update never takes the field out of a resource that has it, nor puts it
// into one that has not: the operator's passes, before and after the resource
// moves to another version, leave spec.automations as it was, and give
// portal-api what it says. A resource without the field is also what the newer
// operator finds under a definition that does not have it yet.
func TestRC41AnUpdateLeavesTheSwitchAsItIs(t *testing.T) {
	yes, no := true, false
	for name, c := range map[string]struct {
		spec *zaentrumv1alpha1.AutomationsSpec
		env  []string
	}{
		"without the field":  {nil, nil},
		"updated with true":  {&zaentrumv1alpha1.AutomationsSpec{Enabled: &yes}, []string{"true"}},
		"updated with false": {&zaentrumv1alpha1.AutomationsSpec{Enabled: &no}, []string{"false"}},
	} {
		t.Run(name, func(t *testing.T) {
			z := verifyCR()
			z.Spec.Version = "v0.6.0"
			z.Spec.Automations = c.spec.DeepCopy()
			e := newPlatformEnv(t, z, nil)
			check := func(version string) {
				t.Helper()
				e.reconcile()
				assert.Equal(t, c.spec, e.zaentrum().Spec.Automations, "%s: the resource", version)
				var dep appsv1.Deployment
				require.NoError(t, e.c.Get(context.Background(), client.ObjectKey{Namespace: z.Namespace, Name: "portal-api"}, &dep))
				var env []string
				for _, v := range dep.Spec.Template.Spec.Containers[0].Env {
					if strings.HasPrefix(v.Name, "PORTAL_AUTOMATIONS_") {
						assert.Equal(t, "PORTAL_AUTOMATIONS_ENABLED", v.Name)
						env = append(env, v.Value)
					}
				}
				assert.Equal(t, c.env, env, "%s: portal-api", version)
			}
			check("v0.6.0")
			updated := e.zaentrum()
			updated.Spec.Version = "v0.7.0"
			require.NoError(t, e.c.Update(context.Background(), updated))
			check("v0.7.0")
			check("v0.7.0 again")
		})
	}
}

// An operator older than a field reads the resource without it and goes on:
// the decoder a client uses passes over what its types do not know. Writing
// only the status, under the status subresource, it takes nothing out.
func TestRC41AFieldTheTypesDoNotKnowIsPassedOver(t *testing.T) {
	decoder := serializer.NewCodecFactory(selfScheme(t)).UniversalDeserializer()
	obj, _, err := decoder.Decode([]byte(`{"apiVersion":"zaentrum.io/v1alpha1","kind":"Zaentrum",
		"metadata":{"name":"zaentrum"},"spec":{"hostname":"media.example.org","aFieldOfALaterVersion":{"enabled":true}}}`), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "media.example.org", obj.(*zaentrumv1alpha1.Zaentrum).Spec.Hostname)

	for _, d := range docs(t, canonicalCRD) {
		versions, _ := dig(d, "spec", "versions").([]any)
		require.Len(t, versions, 1)
		assert.NotNil(t, dig(versions[0], "subresources", "status"), "the status is written apart from the spec")
	}
}

// The appliance is updated by copying 10-operator.yaml, the operator and its
// definitions, into its volume: it holds no Zaentrum, so the resource stays as
// it is, and the documented command copies that file alone.
func TestRC41TheAppliancesUpdateHoldsNoResource(t *testing.T) {
	for _, d := range docs(t, "../../../deploy/allinone/manifests/10-operator.yaml") {
		assert.NotEqual(t, "Zaentrum", d["kind"])
	}
	readme, err := os.ReadFile("../../../deploy/allinone/README.md")
	require.NoError(t, err)
	var copies []string
	for _, line := range strings.Split(string(readme), "\n") {
		if strings.Contains(line, "/state/server/manifests") {
			copies = append(copies, strings.TrimSpace(line))
		}
	}
	require.Len(t, copies, 1)
	assert.Contains(t, copies[0], "cp /var/lib/rancher/k3s/server/manifests/10-operator.yaml /state/server/manifests/")
}

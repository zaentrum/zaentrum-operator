package controller

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// #33: an update to the Routes' new names removes those of the old ones, the
// reference demo's, in the same pass, so no path stays claimed twice.
func TestAnUpdateRemovesTheRoutesOfTheDemosNames(t *testing.T) {
	yes := true
	z := verifyCR()
	z.Spec.Routing.ProvisionRoutes = &yes
	e := newPlatformEnv(t, z, nil)
	e.reconcile()

	ctx := context.Background()
	route := func(name string) bool {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(routeKind)
		err := e.c.Get(ctx, types.NamespacedName{Namespace: e.key.Namespace, Name: name}, u)
		if err != nil {
			require.True(t, isGone(err), "%s: %v", name, err)
			return false
		}
		return true
	}
	// What an operator before applied.
	live := e.zaentrum()
	suffixes := []string{"root", "chino", "portal", "katalog", "katalog-manage", "api", "manage-api", "portal-api",
		"auth", "auth-resources", "auth-callback"}
	for _, s := range suffixes {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(routeKind)
		u.SetNamespace(live.Namespace)
		u.SetName("zaentrum-demo-" + s)
		u.SetLabels(map[string]string{templates.LabelPlatform: platformLabel(live)})
		require.NoError(t, controllerutil.SetControllerReference(live, u, e.r.Scheme))
		require.NoError(t, e.c.Create(ctx, u))
	}

	e.clock = e.clock.Add(time.Minute)
	e.reconcile()
	for _, s := range suffixes {
		assert.False(t, route("zaentrum-demo-"+s), "the old %s is gone", s)
		assert.True(t, route("zaentrum-"+s), "the new %s is there", s)
	}
}

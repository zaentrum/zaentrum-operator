package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
)

// dropRollingUpdates takes the rolling update off each running Deployment the
// render updates by Recreate, just before the platform is applied. Server-side
// apply alone cannot where another field manager co-owns it, as kubectl does on
// an install it applied before the operator: the apply keeps the rolling update
// beside the type, the API server refuses the two together, and the whole apply
// fails.
func (r *ZaentrumReconciler) dropRollingUpdates(ctx context.Context, objs []*unstructured.Unstructured) error {
	for _, obj := range objs {
		if obj.GetKind() != "Deployment" {
			continue
		}
		strategy, _, _ := unstructured.NestedString(obj.Object, "spec", "strategy", "type")
		if strategy != string(appsv1.RecreateDeploymentStrategyType) {
			continue
		}
		var dep appsv1.Deployment
		err := r.reader().Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, &dep)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read Deployment %s: %w", obj.GetName(), err)
		}
		if dep.Spec.Strategy.RollingUpdate == nil {
			continue
		}
		patch := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"strategy":{"type":"Recreate","rollingUpdate":null}}}`))
		if err := r.Patch(ctx, &dep, patch, client.FieldOwner(templates.FieldManager)); err != nil {
			return fmt.Errorf("update Deployment %s by Recreate: %w", obj.GetName(), err)
		}
	}
	return nil
}

package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// This file decides which further volumes of the libraries
// (spec.storage.libraryVolumes) are mounted.
//
// Every workload that mounts the media library mounts them, and a pod that
// names a claim it cannot mount never starts. So a claim is mounted only while
// every one of those pods could mount it; any other is left out of the render,
// and the LibraryVolumes condition names it. The claims are read on every pass:
// one that appears is mounted by the next, and one that goes, or is being
// deleted, is taken out of the workloads by the next, each of which starts
// again for it.

const (
	condTypeLibraryVolumes = "LibraryVolumes"

	// mediaClaim is the claim of the media library (the chart's
	// z.mediaClaimName).
	mediaClaim = "media"
)

// planLibraryVolumes are the further volumes this pass mounts, by name, and
// writes the LibraryVolumes condition; without one listed there is no
// condition. A claim that cannot be read, for any reason but that it is not
// there, is an error: the render waits for an answer rather than take a volume
// out of every workload on a guess.
func (r *ZaentrumReconciler) planLibraryVolumes(ctx context.Context, z *zaentrumv1alpha1.Zaentrum) ([]zaentrumv1alpha1.LibraryVolume, error) {
	listed := append([]zaentrumv1alpha1.LibraryVolume(nil), z.Spec.Storage.LibraryVolumes...)
	if len(listed) == 0 {
		meta.RemoveStatusCondition(&z.Status.Conditions, condTypeLibraryVolumes)
		return nil, nil
	}
	// By name, so that another order in the resource starts nothing again.
	sort.SliceStable(listed, func(i, j int) bool { return listed[i].Name < listed[j].Name })

	var mounted []zaentrumv1alpha1.LibraryVolume
	var names, left []string
	claims := map[string]bool{mediaClaim: true}
	for _, v := range listed {
		var why string
		if claims[v.ClaimName] {
			// The resource's rule refuses it; a cluster may not run the rule.
			why = "is mounted already"
		} else {
			var claim corev1.PersistentVolumeClaim
			err := r.reader().Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: v.ClaimName}, &claim)
			switch {
			case apierrors.IsNotFound(err):
				why = "is not there"
			case err != nil:
				return nil, fmt.Errorf("the claim %s of the library volume %s could not be read: %w", v.ClaimName, v.Name, err)
			default:
				why = unmountable(&claim)
			}
		}
		if why != "" {
			left = append(left, fmt.Sprintf("claim %s of volume %s %s", v.ClaimName, v.Name, why))
			continue
		}
		claims[v.ClaimName] = true
		mounted = append(mounted, v)
		names = append(names, v.Name)
	}

	if len(left) > 0 {
		msg := "left out: " + strings.Join(left, "; ")
		if len(names) > 0 {
			msg += ". Mounted: " + strings.Join(names, ", ")
		}
		setCondition(z, condTypeLibraryVolumes, metav1.ConditionFalse, "ClaimNotFound", clip(msg, maxVerifyMessage))
		return mounted, nil
	}
	setCondition(z, condTypeLibraryVolumes, metav1.ConditionTrue, "Mounted", clip("mounted: "+strings.Join(names, ", "), maxVerifyMessage))
	return mounted, nil
}

// unmountable says why the pods that mount the media library could not all
// mount the claim, or nothing. A claim waits for its volume, or has lost it,
// and a pod that names it waits with it; so does a new pod that names a claim
// being deleted. ReadWriteOncePod lets one pod in, and there are several; a
// block device is no folder.
func unmountable(claim *corev1.PersistentVolumeClaim) string {
	switch {
	case claim.DeletionTimestamp != nil:
		return "is being deleted"
	case claim.Status.Phase == corev1.ClaimLost:
		return "has lost its volume"
	case claim.Status.Phase != corev1.ClaimBound:
		return "is not bound to a volume"
	case claim.Spec.VolumeMode != nil && *claim.Spec.VolumeMode == corev1.PersistentVolumeBlock:
		return "is a block device"
	}
	for _, mode := range claim.Spec.AccessModes {
		if mode == corev1.ReadWriteOncePod {
			return "is ReadWriteOncePod, for one pod alone"
		}
	}
	return ""
}

package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/internal/addon"
	"github.com/zaentrum/zaentrum-operator/operator/internal/templates"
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

const condTypeLibraryVolumes = "LibraryVolumes"

// planLibraryVolumes are the further volumes this pass mounts, by name, and
// writes the LibraryVolumes condition; without one listed there is no
// condition. postgresVolume is where the bundled Postgres's data is this pass
// (planDatabase). A claim that cannot be read, for any reason but that it is
// not there, is an error: the render waits for an answer rather than take a
// volume out of every workload on a guess.
func (r *ZaentrumReconciler) planLibraryVolumes(ctx context.Context, z *zaentrumv1alpha1.Zaentrum, postgresVolume string) ([]zaentrumv1alpha1.LibraryVolume, error) {
	if len(z.Spec.Storage.LibraryVolumes) == 0 {
		meta.RemoveStatusCondition(&z.Status.Conditions, condTypeLibraryVolumes)
		return nil, nil
	}
	mounted, left, err := mountableVolumes(ctx, r.reader(), z, postgresVolume)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(mounted))
	for _, v := range mounted {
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

// addonVolumes are the further volumes an addon is told about: those the
// platform mounts, by the same decision. It writes no condition; the
// platform's own pass does, and with it starts the addons' again.
func addonVolumes(ctx context.Context, reader client.Reader, z *zaentrumv1alpha1.Zaentrum) ([]zaentrumv1alpha1.LibraryVolume, error) {
	if len(z.Spec.Storage.LibraryVolumes) == 0 {
		return nil, nil
	}
	database := ""
	if z.Spec.Databases.Mode != "external" {
		var dep appsv1.Deployment
		err := reader.Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: postgresDeployment}, &dep)
		if err == nil {
			database, err = postgresVolume(&dep)
		}
		if client.IgnoreNotFound(err) != nil {
			return nil, fmt.Errorf("read the running Postgres: %w", err)
		}
	}
	mounted, _, err := mountableVolumes(ctx, reader, z, database)
	return mounted, err
}

// mountableVolumes are the listed further volumes every workload of the
// library could mount, by name, and why each other one is left out.
func mountableVolumes(ctx context.Context, reader client.Reader, z *zaentrumv1alpha1.Zaentrum, postgresVolume string) (mounted []zaentrumv1alpha1.LibraryVolume, left []string, err error) {
	listed := append([]zaentrumv1alpha1.LibraryVolume(nil), z.Spec.Storage.LibraryVolumes...)
	// By name, so that another order in the resource starts nothing again.
	sort.SliceStable(listed, func(i, j int) bool { return listed[i].Name < listed[j].Name })

	vals := templates.NewValues(z)
	vals.PostgresVolume = postgresVolume
	own, err := templates.PlatformClaims(vals)
	if err != nil {
		return nil, nil, fmt.Errorf("the platform's own claims: %w", err)
	}

	claims := map[string]bool{}
	for _, v := range listed {
		var why string
		if holds := own[v.ClaimName]; holds != "" {
			why = "is the platform's own (" + holds + "): name another claim"
		} else if claims[v.ClaimName] {
			// The resource's rule refuses it; a cluster may not run the rule.
			why = "is mounted already"
		} else {
			var claim corev1.PersistentVolumeClaim
			err := reader.Get(ctx, types.NamespacedName{Namespace: z.Namespace, Name: v.ClaimName}, &claim)
			switch {
			case apierrors.IsNotFound(err):
				why = "is not there"
			case err != nil:
				return nil, nil, fmt.Errorf("the claim %s of the library volume %s could not be read: %w", v.ClaimName, v.Name, err)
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
	}
	return mounted, left, nil
}

// unmountable says why the claim is no library's volume, or nothing: it is one
// the operator made, for the platform under a name it has no more or for an
// addon, or the pods that mount the media library could not all mount it and
// write to it.
//
// A pod that names a claim without a volume waits with it, so the claim is
// left out until it is bound; one whose class binds on first use therefore has
// to be bound by another pod. A new pod waits on a claim being deleted too.
// ReadWriteOncePod lets one pod in, and there are several; a block device is no
// folder; and titles are written to a volume, which ReadOnlyMany does not let.
func unmountable(claim *corev1.PersistentVolumeClaim) string {
	switch {
	case claim.Labels[templates.LabelPlatform] != "":
		return "is the platform's own: name another claim"
	case claim.Labels[addon.LabelAddon] != "":
		return "is the addon " + claim.Labels[addon.LabelAddon] + "'s: name another claim"
	case claim.DeletionTimestamp != nil:
		return "is being deleted"
	case claim.Status.Phase == corev1.ClaimLost:
		return "has lost its volume"
	case claim.Status.Phase != corev1.ClaimBound:
		return "is Pending: bind it first, with a pod of its own if its class binds on first use"
	case claim.Spec.VolumeMode != nil && *claim.Spec.VolumeMode == corev1.PersistentVolumeBlock:
		return "is a block device"
	}
	readOnly := len(claim.Spec.AccessModes) > 0
	for _, mode := range claim.Spec.AccessModes {
		if mode == corev1.ReadWriteOncePod {
			return "is ReadWriteOncePod, for one pod alone"
		}
		readOnly = readOnly && mode == corev1.ReadOnlyMany
	}
	if readOnly {
		return "is ReadOnlyMany: name one that can be written"
	}
	return ""
}

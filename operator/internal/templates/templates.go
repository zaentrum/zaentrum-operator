// Package templates renders the zaentrum platform from the canonical embedded
// Helm chart (operator/platform/chart) and returns the manifests as unstructured
// objects for the controller's server-side apply.
//
// Helm is used ONLY as a template engine — a client-only render (no release, no
// Helm-side apply, no release Secret). The operator keeps its own machinery
// unchanged: SSA with FieldManager "zaentrum-operator" + ForceOwnership,
// ownerRef-cascade GC, status.components roll-up, and the Stage-2 channel-update
// tag override. This chart is the SINGLE source of truth — the same one
// self-hosters `helm install`.
package templates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
	"github.com/zaentrum/zaentrum-operator/operator/platform"
)

// FieldManager is the server-side-apply field manager the operator owns.
const FieldManager = "zaentrum-operator"

// LabelPlatform names, on every object the operator applies for the
// platform, the Zaentrum it applies it for: what the operator applied, told
// apart from whatever else the namespace holds — an addon's objects, a
// person's, what an earlier operator applied before it labelled. What
// carries it for a Zaentrum, of one of PruneKinds, and that Zaentrum's
// render no longer carries is removed; nothing without it ever is
// (internal/controller/prune.go).
const LabelPlatform = "zaentrum.io/platform"

// PruneKinds are the kinds of the chart's objects the operator removes once
// its render no longer carries one: what runs, serves, routes and grants.
var PruneKinds = []schema.GroupVersionKind{
	{Group: "apps", Version: "v1", Kind: "Deployment"},
	{Version: "v1", Kind: "Service"},
	{Version: "v1", Kind: "ServiceAccount"},
	{Group: "route.openshift.io", Version: "v1", Kind: "Route"},
	{Group: "networking.k8s.io", Version: "v1", Kind: "Ingress"},
	{Group: "batch", Version: "v1", Kind: "CronJob"},
	{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "Role"},
	{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "RoleBinding"},
	{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"},
}

// KeptKinds are the kinds of the chart's objects the operator never removes,
// rendered or not: a claim holds a database, the backups or the library, a
// Secret or a ConfigMap credentials and data, and a Job is a run. Every kind
// the chart renders is one of PruneKinds or of these, and none is both.
var KeptKinds = []schema.GroupKind{
	{Kind: "PersistentVolumeClaim"},
	{Kind: "Secret"},
	{Kind: "ConfigMap"},
	{Group: "batch", Kind: "Job"},
}

// BackupSchedule is the schedule of the backups' CronJob and the zone it is
// read in, empty for none.
type BackupSchedule struct{ Schedule, TimeZone string }

// BackupHold is what the backups are told of a restore that failed, each a time
// such as 2026-10-04T09:12:00Z, or empty (files/postgres-backup.sh).
type BackupHold struct {
	// KeepBefore holds every dump made before it: when the restore that failed
	// started.
	KeepBefore string
	// KeepLastBefore is in its place once an admin let go of them: up to three
	// such times, the newest dump before each of which is held.
	KeepLastBefore string
	// RestoredAt is when a restore of a dump made before the first succeeded.
	RestoredAt string
}

// Values is the minimal render context the controller manipulates: the CR plus
// the version to render (the controller overrides Version with the channel
// decision's tag). Render() maps it onto the chart's values.yaml.
type Values struct {
	cr        *zaentrumv1alpha1.Zaentrum
	Version   string
	Namespace string
	// OpenShift says the cluster serves OpenShift's security API (SCCs). The
	// chart reads it from .Capabilities, as it would under plain Helm: on
	// OpenShift the SCC gives each pod its user, anywhere else the chart names
	// one (z.podSecurity). The reconciler sets it from what it discovered.
	OpenShift bool
	// PostgresVolume is where the bundled Postgres's data is this pass —
	// "emptyDir" or a claim's name — and PostgresMigrate whether the copy onto
	// its claim (spec.storage.postgres) runs. The reconciler decides both from
	// the running Postgres: a render never moves a database by itself, since a
	// Postgres started on a new volume starts empty. Empty: a new install, on
	// the claim.
	PostgresVolume  string
	PostgresMigrate bool
	// CertManager says the cluster serves cert-manager's Certificate API; the
	// chart issues the platform's certificate there (spec.tls.issuerRef).
	CertManager bool
	// TLSCertificate, TLSKey and TLSCA are the PEMs of the platform's
	// certificate (spec.tls), read from its Secret, which the Routes carry
	// inline; empty without Routes, or before the Secret is there.
	TLSCertificate, TLSKey, TLSCA string
	// RestoreDump is the dump a restore of the bundled Postgres restores this
	// pass, or empty. While it is set, every client of the database is stopped
	// and the restore Job is rendered among the hooks. The reconciler sets it
	// from status.backup.restore (restore.go).
	RestoreDump string
	// BackupSuspend holds the backups' schedule still: no run of the CronJob
	// starts. The reconciler sets it from a backup asked for
	// (zaentrum.io/backup-request) to its answer, and while one runs, so that
	// the schedule's run and the one asked for never write at once
	// (backuprequest.go).
	BackupSuspend bool
	// BackupHold is what the backups are told of a restore that failed, whose
	// earlier dumps they hold back (backuphold.go).
	BackupHold BackupHold
	// BackupSchedule, when set, is the schedule and zone the backups' CronJob
	// is given in place of spec.backup's: those it has already, while
	// spec.backup.timeZone is refused (backupzone.go).
	BackupSchedule *BackupSchedule
	// MailSecretVersion is the resourceVersion of the Secret spec.mail.secretName
	// names, as the reconciler read it this pass, or empty while it is not
	// there. The chart puts it on portal-api's pod and on the realm Job, so
	// that the Secret appearing, or a change of it, starts portal-api again and
	// runs the realm Job again: both read the password at their start. It is
	// the Secret's version alone, never its data.
	MailSecretVersion string
	// LibraryVolumes are the further volumes of the libraries mounted this
	// pass: those of spec.storage.libraryVolumes whose claim a pod can mount.
	// The reconciler reads the claims (libraryvolumes.go); a render that was
	// not told of any mounts none, since a pod waits for ever for a claim that
	// is not there.
	LibraryVolumes []zaentrumv1alpha1.LibraryVolume
	// Record is what the ConfigMap zaentrum-backup says made the sets, beside
	// the platform's name and uid and the version rendered: the operator's
	// version, the resource's spec as it is, the names of its Secrets, and the
	// addons (templates/backup-record.yaml). The reconciler reads them
	// (record.go); where it gives no spec, the CR's own is written.
	Record BackupRecord
}

// BackupRecord is what a set's backup.json says made it, beyond what the chart
// knows itself.
type BackupRecord struct {
	// Operator is the operator's version, as status.controller.version has it.
	Operator string
	// Resource is the spec of the platform's resource as it is, in JSON.
	Resource string
	// Secrets are the names of the Secrets the resource refers to, and of
	// those the platform reads by a fixed name that exist: names, never a
	// value.
	Secrets []string
	// Addons are the platform's addons; AddonsUnknown says they could not be
	// read, nor the last known: the record then holds null, never none.
	Addons        []BackupAddon
	AddonsUnknown bool
}

// BackupAddon is an addon as a set's backup.json names it: its name, chart and
// version.
type BackupAddon struct {
	Name    string `json:"name"`
	Chart   string `json:"chart"`
	Version string `json:"version"`
}

// recordValues are the chart's values of the record: the operator's version,
// the spec in JSON, the Secrets' names and the addons.
//
// Every URL in it, an addon's chart or one in the spec, is written without its
// user, its password and its query (bareURL).
func (v Values) recordValues() (operator, resource string, secrets, addons []interface{}) {
	raw := []byte(v.Record.Resource)
	if len(raw) == 0 {
		raw, _ = json.Marshal(v.cr.Spec)
	}
	resource = "{}"
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var spec interface{}
	if dec.Decode(&spec) == nil {
		if bare, err := json.Marshal(bareURLs(spec)); err == nil {
			resource = string(bare)
		}
	}
	secrets = make([]interface{}, 0, len(v.Record.Secrets))
	for _, s := range v.Record.Secrets {
		secrets = append(secrets, s)
	}
	addons = make([]interface{}, 0, len(v.Record.Addons))
	for _, a := range v.Record.Addons {
		addons = append(addons, map[string]interface{}{"name": a.Name, "chart": bareURL(a.Chart), "version": a.Version})
	}
	return v.Record.Operator, resource, secrets, addons
}

// bareURLs is a JSON value with every string in it bare (bareURL).
func bareURLs(v interface{}) interface{} {
	switch t := v.(type) {
	case string:
		return bareURL(t)
	case map[string]interface{}:
		for k, e := range t {
			t[k] = bareURLs(e)
		}
	case []interface{}:
		for i, e := range t {
			t[i] = bareURLs(e)
		}
	}
	return v
}

// LeftOut stands in a set's record for a value that cannot be read as URLs of
// hosts, or holds a user and a password, while something in it may be a
// credential.
const LeftOut = "(left out)"

var (
	// urlSeparators part a value: a server list holds several, between commas,
	// semicolons or spaces.
	urlSeparators = regexp.MustCompile(`[,;\s]+`)
	urlScheme     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-_]*://`)
	// urlHost is a host, a name or an address in brackets, and its port.
	urlHost = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.\-_~%]+)?(:[0-9]*)?$`)
	// imageDigest is what follows the at-sign of an image pinned by its
	// digest, as repo:tag@sha256:…: no host, so no credential before it.
	imageDigest = regexp.MustCompile(`^[a-z0-9]+([+._-][a-z0-9]+)*:[0-9a-fA-F]{32,}$`)
)

// bareURL is a value with each URL in it written without its user, its
// password and its query, and fails closed: nothing that stands before an
// at-sign in a URL, nor a user and a password, is written. A value with "://"
// or an at-sign in it is read in parts (urlSeparators). Each part must be one
// of these:
//   - a URL of a host, read from its scheme, written with what stands before
//     its host's at-sign and its query taken out;
//   - a part with no "://" and no user and password (a name, a colon and
//     something before an at-sign; an image pinned by its digest is none);
//     where the value holds a URL, with no at-sign either. A mail address in a
//     value without one stays.
//
// Where a part is none of these, as a password that holds a slash, a question
// mark, a hash or a separator makes it, or a scheme the pattern does not read,
// the whole value is left out (LeftOut): a password split over two parts may
// look like a host and its port in the first. The fragment stays.
func bareURL(s string) string {
	urls := strings.Contains(s, "://")
	if !urls && !strings.Contains(s, "@") {
		return s
	}
	var b strings.Builder
	last := 0
	for _, sep := range append(urlSeparators.FindAllStringIndex(s, -1), []int{len(s), len(s)}) {
		part, ok := barePart(s[last:sep[0]], urls)
		if !ok {
			return LeftOut
		}
		b.WriteString(part)
		b.WriteString(s[sep[0]:sep[1]])
		last = sep[1]
	}
	return b.String()
}

// barePart is one part of a value as bareURL writes it, and whether it can be;
// urls says that the value holds "://".
func barePart(p string, urls bool) (string, bool) {
	scheme := urlScheme.FindString(p)
	if scheme == "" {
		at := strings.LastIndex(p, "@")
		switch {
		case strings.Contains(p, "://"):
			// A scheme the pattern does not read, as jdbc:postgresql://.
			return "", false
		case at >= 0 && strings.Contains(p[:at], ":") && (strings.Contains(p[:at], "@") || !imageDigest.MatchString(p[at+1:])):
			// A user and a password; an image pinned by its digest stays, where
			// no at-sign before it names a host with a user in it.
			return "", false
		case at >= 0 && urls:
			return "", false
		}
		return p, true
	}
	rest := p[len(scheme):]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority, tail := rest[:end], rest[end:]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	if strings.Contains(tail, "@") || !urlHost.MatchString(authority) {
		return "", false
	}
	if q := strings.Index(tail, "?"); q >= 0 {
		fragment := ""
		if h := strings.Index(tail[q:], "#"); h >= 0 {
			fragment = tail[q+h:]
		}
		tail = tail[:q] + fragment
	}
	return scheme + authority + tail, true
}

// NewValues builds the render context from a Zaentrum CR.
// OpenShiftSecurityAPI is the API group/version of OpenShift's
// SecurityContextConstraints, which the chart gates its pods' user on.
const OpenShiftSecurityAPI = "security.openshift.io/v1"

// CertManagerAPI is cert-manager's API group/version, which the chart issues
// the platform's certificate with (templates/certificate.yaml), and
// CertificateName that Certificate's name.
const (
	CertManagerAPI  = "cert-manager.io/v1"
	CertificateName = "zaentrum"
)

func NewValues(z *zaentrumv1alpha1.Zaentrum) Values {
	ns := z.Namespace
	if ns == "" {
		ns = "zaentrum"
	}
	return Values{cr: z, Version: orDefault(z.Spec.Version, "latest"), Namespace: ns}
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func derefBool(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// chartValues maps the CR onto the chart's values.yaml structure (the same keys
// values-demo.yaml / values.yaml use).
func (v Values) chartValues() map[string]interface{} {
	spec := v.cr.Spec
	partOf := spec.PartOf
	if partOf == "" {
		partOf = v.Namespace
	}
	mediaSize := "50Gi"
	if !spec.Storage.MediaSize.IsZero() {
		mediaSize = spec.Storage.MediaSize.String()
	}
	postgresSize := "10Gi"
	if !spec.Storage.Postgres.Size.IsZero() {
		postgresSize = spec.Storage.Postgres.Size.String()
	}
	pull := make([]interface{}, 0, len(spec.ImagePullSecrets))
	for _, s := range spec.ImagePullSecrets {
		pull = append(pull, s)
	}
	services := map[string]interface{}{}
	for name, n := range spec.Replicas {
		services[name] = map[string]interface{}{"replicas": int(n)}
	}
	backup := map[string]interface{}{
		// nil: the chart decides, from where the Postgres keeps its data.
		"enabled":   nil,
		"schedule":  orDefault(spec.Backup.Schedule, "@daily"),
		"timeZone":  spec.Backup.TimeZone,
		"retention": int(orDefaultInt32(spec.Backup.Retention, 7)),
		"size":      "5Gi",
		"className": spec.Backup.ClassName,
		"claimName": spec.Backup.ClaimName,
		"restore":   v.RestoreDump,
		"suspend":   v.BackupSuspend,

		"keepBefore":     v.BackupHold.KeepBefore,
		"keepLastBefore": v.BackupHold.KeepLastBefore,
		"restoredAt":     v.BackupHold.RestoredAt,
	}
	if s := v.BackupSchedule; s != nil {
		backup["schedule"], backup["timeZone"] = s.Schedule, s.TimeZone
	}
	if spec.Backup.Enabled != nil {
		backup["enabled"] = *spec.Backup.Enabled
	}
	if !spec.Backup.Size.IsZero() {
		backup["size"] = spec.Backup.Size.String()
	}
	languages := make([]interface{}, 0, len(spec.Pipeline.PreferredLanguages))
	for _, l := range spec.Pipeline.PreferredLanguages {
		languages = append(languages, l)
	}
	mobileRedirects := make([]interface{}, 0, len(spec.Identity.MobileRedirectURIs))
	for _, u := range spec.Identity.MobileRedirectURIs {
		mobileRedirects = append(mobileRedirects, u)
	}
	libraryVolumes := make([]interface{}, 0, len(v.LibraryVolumes))
	for _, l := range v.LibraryVolumes {
		libraryVolumes = append(libraryVolumes, map[string]interface{}{"name": l.Name, "claimName": l.ClaimName})
	}
	return map[string]interface{}{
		"global": map[string]interface{}{
			"version":          v.Version,
			"hostname":         orDefault(spec.Hostname, "zaentrum.localhost"),
			"partOf":           partOf,
			"imagePullSecrets": pull,
		},
		"identity": map[string]interface{}{
			"mode":               orDefault(string(spec.Identity.Mode), "bundled"),
			"issuer":             spec.Identity.Issuer,
			"issuerScheme":       orDefault(spec.Identity.IssuerScheme, "http"),
			"clientId":           orDefault(spec.Identity.ClientID, "chino-web"),
			"tvClientId":         spec.Identity.TVClientID,
			"mobileClientId":     spec.Identity.MobileClientID,
			"mobileRedirectUris": mobileRedirects,
			"audience":           orDefault(spec.Identity.Audience, "chino"),
			"loginTheme":         spec.Identity.LoginTheme,
			"exposeAdminConsole": spec.Identity.ExposeAdminConsole,
		},
		"features": map[string]interface{}{
			"kafka":    spec.Features.Kafka,
			"gpu":      spec.Features.GPU,
			"pipeline": spec.Features.Pipeline,
		},
		"pipeline": map[string]interface{}{
			"encoder":            orDefault(spec.Pipeline.Encoder, "gpu"),
			"ladder":             spec.Pipeline.Ladder,
			"extraLadder":        spec.Pipeline.ExtraLadder,
			"segmentSeconds":     int(spec.Pipeline.SegmentSeconds),
			"surroundAudio":      spec.Pipeline.SurroundAudio,
			"hlsSubtitles":       spec.Pipeline.HLSSubtitles,
			"preferredLanguages": languages,
		},
		"liveWorker": v.liveWorkerValues(),
		"storage": map[string]interface{}{
			"mediaSize":       mediaSize,
			"className":       spec.Storage.ClassName,
			"mediaAccessMode": orDefault(spec.Storage.MediaAccessMode, "ReadWriteOnce"),
			"provisionMedia":  derefBool(spec.Storage.ProvisionMedia, true),
			"kafkaPvc":        spec.Storage.KafkaPVC,
			"kafkaNode":       spec.Storage.KafkaNode,
			"libraryVolumes":  libraryVolumes,
			"postgres": map[string]interface{}{
				"size":      postgresSize,
				"className": spec.Storage.Postgres.ClassName,
				"claimName": spec.Storage.Postgres.ClaimName,
				"current":   v.PostgresVolume,
				"migrate":   v.PostgresMigrate,
			},
		},
		"network": map[string]interface{}{
			"issuerHostAliasIP": spec.Network.IssuerHostAliasIP,
		},
		"tls": v.tlsValues(),
		"routing": map[string]interface{}{
			"provisionIngress": derefBool(spec.Routing.ProvisionIngress, true),
			"provisionRoutes":  derefBool(spec.Routing.ProvisionRoutes, false),
			"mode":             orDefault(spec.Routing.Mode, "pathRouted"),
			"hosts": map[string]interface{}{
				"chino": spec.Routing.Hosts.Chino,
			},
		},
		"eventStreaming": map[string]interface{}{
			"mode":        orDefault(spec.EventStreaming.Mode, "bundled"),
			"bootstrap":   spec.EventStreaming.Bootstrap,
			"certSecret":  spec.EventStreaming.CertSecret,
			"topicPrefix": orDefault(spec.EventStreaming.TopicPrefix, "stube."),
			"groupPrefix": spec.EventStreaming.GroupPrefix,
		},
		// The chart never renders the platform's Secrets for the operator: with
		// spec.secrets.external CI makes them, and otherwise the operator
		// generates each one once itself (internal/controller/secrets.go). A
		// value made in a render the operator applies every 30 seconds would
		// change on every pass.
		"secrets": map[string]interface{}{
			"external": true,
		},
		// seed/scan/enqueue Jobs are demo choreography applied externally; the
		// operator never renders them.
		"jobs": map[string]interface{}{"seed": false},
		"databases": map[string]interface{}{
			"mode":     orDefault(spec.Databases.Mode, "perApp"),
			"chino":    orDefault(spec.Databases.Chino, "chino"),
			"katalog":  orDefault(spec.Databases.Katalog, "katalog"),
			"keycloak": orDefault(spec.Databases.Keycloak, "keycloak"),
			"portal":   orDefault(spec.Databases.Portal, "portal"),
			"external": map[string]interface{}{
				"host":    spec.Databases.External.Host,
				"port":    int(orDefaultInt32(spec.Databases.External.Port, 5432)),
				"sslmode": orDefault(spec.Databases.External.SSLMode, "require"),
			},
		},
		"keycloak": map[string]interface{}{
			"image": orDefault(spec.Keycloak.Image, "quay.io/keycloak/keycloak:26.0.7"),
		},
		"verification": map[string]interface{}{
			"enabled": derefBool(spec.Verification.Enabled, true),
		},
		"backup":      backup,
		"mail":        v.mailValues(),
		"automations": v.automationsValues(),
		"timeZone":    spec.TimeZone,
		"services":    services,
		// The resource the chart is rendered for: the ConfigMap that says what
		// made the sets names it, and with it the chart renders the Jobs the
		// operator measures the volumes with (templates/storage.yaml).
		"platform": v.platformValues(),
	}
}

// automationsValues maps spec.automations onto the chart's automations values:
// what the resource sets and nothing else, so that portal-api is given nothing
// the resource does not say.
func (v Values) automationsValues() map[string]interface{} {
	out := map[string]interface{}{}
	a := v.cr.Spec.Automations
	if a == nil {
		return out
	}
	if a.Enabled != nil {
		out["enabled"] = *a.Enabled
	}
	if a.RunsKeptDays != 0 {
		out["runsKeptDays"] = int(a.RunsKeptDays)
	}
	return out
}

// platformValues are the resource's name and uid and, for the ConfigMap
// zaentrum-backup, the rest of what made the sets (Record).
func (v Values) platformValues() map[string]interface{} {
	operator, resource, secrets, addons := v.recordValues()
	return map[string]interface{}{
		"name":     v.cr.Name,
		"uid":      string(v.cr.UID),
		"operator": operator,
		"resource": resource,
		"secrets":  secrets,
		"addons":   addons,
		// Not known: the ConfigMap holds null.
		"addonsUnknown": v.Record.AddonsUnknown,
	}
}

// mailValues maps spec.mail onto the chart's mail values. A port of 0 is the
// chart's to choose, by the encryption.
func (v Values) mailValues() map[string]interface{} {
	m := v.cr.Spec.Mail
	alertsTo := make([]interface{}, 0, len(m.AlertsTo))
	for _, a := range m.AlertsTo {
		alertsTo = append(alertsTo, a)
	}
	return map[string]interface{}{
		"host":          m.Host,
		"port":          int(m.Port),
		"encryption":    orDefault(m.Encryption, "starttls"),
		"from":          m.From,
		"fromName":      orDefault(m.FromName, "zaentrum"),
		"user":          m.User,
		"secretName":    m.SecretName,
		"secretVersion": v.MailSecretVersion,
		"alertsTo":      alertsTo,
	}
}

// liveWorkerValues maps spec.liveWorker onto the chart's liveWorker values:
// an empty node selector or toleration list is the chart's own (the
// transcoder's GPU placement), empty resources the chart's defaults.
func (v Values) liveWorkerValues() map[string]interface{} {
	lw := v.cr.Spec.LiveWorker
	nodeSelector := map[string]interface{}{}
	for k, s := range lw.GPU.NodeSelector {
		nodeSelector[k] = s
	}
	tolerations := make([]interface{}, 0, len(lw.GPU.Tolerations))
	for i := range lw.GPU.Tolerations {
		if t, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&lw.GPU.Tolerations[i]); err == nil {
			tolerations = append(tolerations, t)
		}
	}
	return map[string]interface{}{
		"enabled": lw.Enabled,
		"mode":    orDefault(lw.Mode, "off"),
		"slots": map[string]interface{}{
			"gpu": int(derefInt32(lw.Slots.GPU, 4)),
			"cpu": int(derefInt32(lw.Slots.CPU, 2)),
		},
		"resources": resourceValues(lw.Resources),
		"gpu": map[string]interface{}{
			"enabled":      derefBool(lw.GPU.Enabled, true),
			"nodeSelector": nodeSelector,
			"tolerations":  tolerations,
		},
	}
}

// resourceValues is a container's resources as chart values: its limits and
// requests, each quantity as Kubernetes writes it.
func resourceValues(r *corev1.ResourceRequirements) map[string]interface{} {
	out := map[string]interface{}{}
	if r == nil {
		return out
	}
	for name, list := range map[string]corev1.ResourceList{"limits": r.Limits, "requests": r.Requests} {
		if len(list) == 0 {
			continue
		}
		m := map[string]interface{}{}
		for k, q := range list {
			m[string(k)] = q.String()
		}
		out[name] = m
	}
	return out
}

func derefInt32(p *int32, def int32) int32 {
	if p == nil {
		return def
	}
	return *p
}

// tlsValues maps spec.tls onto the chart's tls values.
func (v Values) tlsValues() map[string]interface{} {
	t := v.cr.Spec.TLS
	if t == nil {
		return map[string]interface{}{"enabled": false}
	}
	ref := map[string]interface{}{"name": "", "kind": "", "group": ""}
	if t.IssuerRef != nil {
		ref = map[string]interface{}{"name": t.IssuerRef.Name, "kind": t.IssuerRef.Kind, "group": t.IssuerRef.Group}
	}
	return map[string]interface{}{
		"enabled":       true,
		"secretName":    t.SecretName,
		"issuerRef":     ref,
		"certificate":   v.TLSCertificate,
		"key":           v.TLSKey,
		"caCertificate": v.TLSCA,
	}
}

func orDefaultInt32(v, def int32) int32 {
	if v == 0 {
		return def
	}
	return v
}

// loadChart loads the embedded chart into a *chart.Chart.
func loadChart() (*chart.Chart, error) {
	const root = "chart"
	var files []*loader.BufferedFile
	err := fs.WalkDir(platform.Chart, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, rerr := platform.Chart.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		files = append(files, &loader.BufferedFile{Name: strings.TrimPrefix(p, root+"/"), Data: data})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read embedded chart: %w", err)
	}
	return loader.LoadFiles(files)
}

// Render renders the platform chart with the CR-derived values and returns the
// objects. Client-only (no Helm release/apply). Every object is namespaced to the
// CR's namespace (templates that omit the field still land correctly).
func Render(v Values) ([]*unstructured.Unstructured, error) {
	return renderOn(v.chartValues(), v.Namespace, v.OpenShift, v.CertManager, nil)
}

// render renders the chart with the given values over values.yaml, as `helm
// template` would. lookup answers the chart's lookup calls the way a cluster
// does under `helm install`; nil answers none, as `helm template` does.
func render(vals map[string]interface{}, namespace string, openShift bool, lookup engine.ClientProvider) ([]*unstructured.Unstructured, error) {
	return renderOn(vals, namespace, openShift, false, lookup)
}

// renderOn renders as render does, on a cluster that serves OpenShift's
// security API and cert-manager's as said.
func renderOn(vals map[string]interface{}, namespace string, openShift, certManager bool, lookup engine.ClientProvider) ([]*unstructured.Unstructured, error) {
	chrt, err := loadChart()
	if err != nil {
		return nil, err
	}
	// Populate Capabilities so a client-only render can gate on the OpenShift
	// Route GVK. Release name/namespace back .Release.* in the templates.
	caps := chartutil.DefaultCapabilities.Copy()
	caps.APIVersions = append(caps.APIVersions, "route.openshift.io/v1", "route.openshift.io/v1/Route")
	if openShift {
		caps.APIVersions = append(caps.APIVersions, OpenShiftSecurityAPI, OpenShiftSecurityAPI+"/SecurityContextConstraints")
	}
	if certManager {
		caps.APIVersions = append(caps.APIVersions, CertManagerAPI, CertManagerAPI+"/Certificate")
	}
	relOpts := chartutil.ReleaseOptions{Name: "zaentrum", Namespace: namespace}
	renderVals, err := chartutil.ToRenderValues(chrt, vals, relOpts, caps)
	if err != nil {
		return nil, fmt.Errorf("build render values: %w", err)
	}
	var rendered map[string]string
	if lookup != nil {
		rendered, err = engine.RenderWithClientProvider(chrt, renderVals, lookup)
	} else {
		rendered, err = engine.Render(chrt, renderVals)
	}
	if err != nil {
		return nil, fmt.Errorf("render chart: %w", err)
	}

	names := make([]string, 0, len(rendered))
	for name := range rendered {
		names = append(names, name)
	}
	sort.Strings(names)
	var combined bytes.Buffer
	for _, name := range names {
		if strings.HasSuffix(name, "NOTES.txt") || strings.HasSuffix(name, "_helpers.tpl") {
			continue
		}
		body := rendered[name]
		if strings.TrimSpace(body) == "" {
			continue
		}
		combined.WriteString("\n---\n")
		combined.WriteString(body)
	}

	objs, err := decode(combined.Bytes())
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		if o.GetNamespace() == "" {
			o.SetNamespace(namespace)
		}
	}
	return objs, nil
}

// The chart's verification test hook (templates/tests/verify.yaml): the Job the
// operator starts for every run, its containers, and what the operator reads.
const (
	// VerifyJobName is the hook Job's rendered name; each run gets a Job of its
	// own named after it.
	VerifyJobName = "zaentrum-verify"
	// VerifySecretName is the Secret the test account's credentials live in.
	VerifySecretName = "zaentrum-verify"
	// VerifyAccountName is the test account's username.
	VerifyAccountName = "zaentrum-verify"
	// VerifyCheckContainer runs `zae doctor`; its termination message is the
	// run's report.
	VerifyCheckContainer = "doctor"
	// VerifyAccountContainer is the init container that prepares the test
	// account in the bundled realm.
	VerifyAccountContainer = "account"
)

// The chart's realm Job (templates/realm.yaml): it writes the platform's own
// sign-in redirects into a realm that exists.
const (
	// RealmJobName is the hook Job's rendered name; each run gets a Job of its
	// own named after it.
	RealmJobName = "zaentrum-realm"
	// RealmContainer runs files/realm-config.sh; its termination message is
	// the run's summary, or why it failed.
	RealmContainer = "realm"
)

// RealmJob returns the realm Job among the hooks, or nil when the render has
// none (external identity).
func RealmJob(hooks []*unstructured.Unstructured) *unstructured.Unstructured {
	return hookJob(hooks, RealmJobName)
}

// The chart's Postgres migration Job (templates/postgres-migrate.yaml): it
// copies the running Postgres's databases onto its claim.
const (
	// PostgresMigrationJobName is the hook Job's rendered name; each run gets
	// a Job of its own named after it.
	PostgresMigrationJobName = "postgres-migrate"
	// PostgresMigrationContainer runs files/postgres-migrate.sh; its
	// termination message is what was copied, or why not.
	PostgresMigrationContainer = "migrate"
	// AnnotationMigrationSource is where the copy reads from ("emptyDir" or a
	// claim), AnnotationMigrationTarget the claim it writes.
	AnnotationMigrationSource = "zaentrum.io/migration-source"
	AnnotationMigrationTarget = "zaentrum.io/migration-target"
)

// The chart's backups (templates/backup.yaml) and the restore Job
// (templates/postgres-restore.yaml).
const (
	// BackupCronJobName is the CronJob that runs the backups.
	BackupCronJobName = "zaentrum-backup"
	// BackupContainer runs files/postgres-backup.sh; its termination message is
	// the run's summary in JSON, or why it failed.
	BackupContainer = "backup"
	// RestoreJobName is the restore hook Job's rendered name; each restore gets a
	// Job of its own named after it.
	RestoreJobName = "postgres-restore"
	// RestoreContainer runs files/postgres-restore.sh; its termination message
	// is what was restored, or why not.
	RestoreContainer = "restore"
	// IdentityContainer runs files/restore-identity.sh after it, with bundled
	// identity alone; its termination message is what it brought in step, or
	// why it could not.
	IdentityContainer = "identity"
	// AnnotationRestoreDump is the dump a restore Job restores.
	AnnotationRestoreDump = "zaentrum.io/restore-dump"
	// RestoreRefusedExitCode is the restore script's exit code when it changed
	// nothing: the dump was not whole, or the database still had clients.
	RestoreRefusedExitCode = 3
)

// RestoreJob returns the restore Job among the hooks, or nil when the render
// restores nothing.
func RestoreJob(hooks []*unstructured.Unstructured) *unstructured.Unstructured {
	return hookJob(hooks, RestoreJobName)
}

// The chart's measuring Jobs (templates/storage.yaml): one hook for each claim
// the platform uses, which the operator starts as Jobs of their own, and the
// ConfigMap that says what made the sets (templates/backup-record.yaml).
const (
	// MeasureJobPrefix names each hook, zaentrum-measure-<volume>; each run
	// gets a Job of its own named after it.
	MeasureJobPrefix = "zaentrum-measure"
	// MeasureContainer runs files/measure-volume.sh; its termination message is
	// the run's report in JSON.
	MeasureContainer = "measure"
	// LabelMeasure names, on each hook and on its Jobs, the volume it measures.
	LabelMeasure = "zaentrum.io/measure"
	// BackupRecordName is the ConfigMap that says what made the sets.
	BackupRecordName = "zaentrum-backup"
)

// The volumes the measuring Jobs measure, as status.storage.volumes names
// them: the library's, the bundled Postgres's, the backups' and the event
// broker's. The Postgres's is measured by the library's Job, through the
// Postgres itself.
const (
	VolumeMedia    = "media"
	VolumePostgres = "postgres-data"
	VolumeBackups  = "backups"
	VolumeKafka    = "kafka"
)

// MeasureJob returns the hook that measures a volume, or nil when the render
// measures none of it.
func MeasureJob(hooks []*unstructured.Unstructured, volume string) *unstructured.Unstructured {
	return hookJob(hooks, MeasureJobPrefix+"-"+volume)
}

// PostgresMigrationJob returns the migration Job among the hooks, or nil when
// the render copies nothing.
func PostgresMigrationJob(hooks []*unstructured.Unstructured) *unstructured.Unstructured {
	return hookJob(hooks, PostgresMigrationJobName)
}

// IsTestHook reports whether a rendered object is a Helm test hook (`helm
// test`). (The addon renderer drops them by the same rule.)
func IsTestHook(obj *unstructured.Unstructured) bool {
	for _, hook := range strings.Split(obj.GetAnnotations()["helm.sh/hook"], ",") {
		if strings.HasPrefix(strings.TrimSpace(hook), "test") {
			return true
		}
	}
	return false
}

// IsHook reports whether a rendered object is a Helm hook of any kind: a test,
// or a Job Helm runs around an install or an upgrade. Hooks are not part of
// the platform. The operator never applies them with it; it runs the ones it
// knows itself, when their time has come, as Jobs of their own.
func IsHook(obj *unstructured.Unstructured) bool {
	return strings.TrimSpace(obj.GetAnnotations()["helm.sh/hook"]) != ""
}

// SplitHooks separates the chart's hooks from the platform objects, keeping
// each list in render order.
func SplitHooks(objs []*unstructured.Unstructured) (platform, hooks []*unstructured.Unstructured) {
	for _, o := range objs {
		if IsHook(o) {
			hooks = append(hooks, o)
			continue
		}
		platform = append(platform, o)
	}
	return platform, hooks
}

// hookJob returns the Job of that name among the hooks, or nil.
func hookJob(hooks []*unstructured.Unstructured, name string) *unstructured.Unstructured {
	for _, o := range hooks {
		if o.GetKind() == "Job" && o.GetName() == name {
			return o
		}
	}
	return nil
}

// VerifyJob returns the verification Job among the hooks, or nil when the
// render has none (verification disabled).
func VerifyJob(hooks []*unstructured.Unstructured) *unstructured.Unstructured {
	return hookJob(hooks, VerifyJobName)
}

// decode splits a multi-document YAML stream into unstructured objects,
// skipping empty/whitespace-only documents.
func decode(data []byte) ([]*unstructured.Unstructured, error) {
	var out []*unstructured.Unstructured
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		raw := map[string]interface{}{}
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode rendered yaml: %w", err)
		}
		if len(raw) == 0 {
			continue
		}
		out = append(out, &unstructured.Unstructured{Object: raw})
	}
	return out, nil
}

// SortKey returns a deterministic ordering key for an object.
func SortKey(u *unstructured.Unstructured) string {
	return fmt.Sprintf("%s/%s/%s", u.GetKind(), u.GetNamespace(), u.GetName())
}

// Sort orders objects deterministically (stable tiebreaker for tests).
func Sort(objs []*unstructured.Unstructured) {
	sort.SliceStable(objs, func(i, j int) bool {
		return SortKey(objs[i]) < SortKey(objs[j])
	})
}

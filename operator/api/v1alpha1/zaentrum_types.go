package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// IdentityMode selects whether Zaentrum ships its own bundled OIDC provider
// (Keycloak) or federates to an external one.
// +kubebuilder:validation:Enum=bundled;external
type IdentityMode string

const (
	// IdentityBundled deploys the in-cluster Keycloak + zaentrum realm import.
	IdentityBundled IdentityMode = "bundled"
	// IdentityExternal points every service at an external issuer; the
	// bundled Keycloak resources are not rendered.
	IdentityExternal IdentityMode = "external"
)

// Channel selects the auto-update train consulted by Stage-2 update logic.
// +kubebuilder:validation:Enum=stable;edge
type Channel string

const (
	// ChannelStable is the default, slower-moving release train.
	ChannelStable Channel = "stable"
	// ChannelEdge tracks pre-release builds.
	ChannelEdge Channel = "edge"
)

// UpdateMode selects whether updates are applied automatically.
// +kubebuilder:validation:Enum=manual;auto
type UpdateMode string

const (
	// UpdateManual never bumps spec.version on its own (default).
	UpdateManual UpdateMode = "manual"
	// UpdateAuto lets the Stage-2 reconciler bump to the latest in-channel tag.
	UpdateAuto UpdateMode = "auto"
)

// IdentitySpec configures the OIDC provider for the platform.
type IdentitySpec struct {
	// Mode is "bundled" (ship Keycloak) or "external" (federate).
	// +kubebuilder:default=bundled
	// +optional
	Mode IdentityMode `json:"mode,omitempty"`

	// Issuer is the public OIDC issuer URL. When empty in bundled mode the
	// operator derives it from Hostname (http://<hostname>/auth/realms/zaentrum).
	// +optional
	Issuer string `json:"issuer,omitempty"`

	// ClientID is the public OIDC client id the web SPA authenticates as.
	// +kubebuilder:default=chino-web
	// +optional
	ClientID string `json:"clientId,omitempty"`

	// TVClientID is the public client the TV apps sign in through, with the
	// device authorization grant and PKCE (S256); chino-api advertises it in
	// /api/config. Empty: the bundled realm's chino-tv with bundled identity,
	// and with an external one chino-api's own default, "chino".
	// +optional
	TVClientID string `json:"tvClientId,omitempty"`

	// MobileClientID is the public client the phone and tablet apps sign in
	// through: the authorization code with PKCE (S256) in the system browser,
	// returning to the app's own redirect URI (mobileRedirectUris) or to
	// cloud.nalet.chino:/oauth/callback; chino-api advertises it in
	// /api/config. Empty: the bundled realm's chino-mobile with bundled
	// identity, and with an external one chino-api's own default, "chino".
	// +optional
	MobileClientID string `json:"mobileClientId,omitempty"`

	// MobileRedirectURIs are redirect URIs of phone and tablet apps, each an
	// app's id and ":/oauth/callback", which chino-api names in /api/config: an
	// app signs in through its own where it is named, and else through
	// cloud.nalet.chino:/oauth/callback. With bundled identity they are a
	// fork's, which the operator registers beside the published app's own two.
	// With an external provider, or a client of your own in mobileClientId,
	// they are what is registered there: register one first, then name it.
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MaxLength=255
	// +kubebuilder:validation:items:Pattern=`^[a-z][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)+:/oauth/callback$`
	// +optional
	MobileRedirectURIs []string `json:"mobileRedirectUris,omitempty"`

	// Audience is the expected token audience services validate against.
	// +kubebuilder:default=chino
	// +optional
	Audience string `json:"audience,omitempty"`

	// IssuerScheme is http or https — the scheme of the derived issuer + the
	// bundled Keycloak KC_HOSTNAME. Use https when TLS is terminated at the edge.
	// With spec.tls it is https whatever this says.
	// +kubebuilder:validation:Enum=http;https
	// +kubebuilder:default=http
	// +optional
	IssuerScheme string `json:"issuerScheme,omitempty"`

	// LoginTheme is the bundled Keycloak login theme name (empty = Keycloak default).
	// +optional
	LoginTheme string `json:"loginTheme,omitempty"`

	// ExposeAdminConsole publishes the bundled Keycloak's admin console and its
	// admin API on the public host, under /auth/admin. Off by default: the
	// public host then routes only what people sign in through — /auth/realms
	// (the login and account pages, the OIDC endpoints) and /auth/resources —
	// and the console answers only through a port-forward, at
	// http://localhost:8080/auth/admin/ after
	// `kubectl port-forward svc/keycloak 8080:80`.
	// +optional
	ExposeAdminConsole bool `json:"exposeAdminConsole,omitempty"`
}

// StorageSpec configures persistent storage for the media library.
type StorageSpec struct {
	// MediaSize is the size of the media library PVC.
	// +kubebuilder:default="50Gi"
	// +optional
	MediaSize resource.Quantity `json:"mediaSize,omitempty"`

	// ClassName is an optional StorageClass for all platform PVCs.
	// +optional
	ClassName string `json:"className,omitempty"`

	// MediaAccessMode is the access mode of the media PVC the chart creates
	// (provisionMedia). ReadWriteOnce, the default, suits a single node and
	// node-local storage such as k3s's local-path, where every pod that mounts
	// the library runs on the volume's node; ReadWriteMany is for a cluster
	// whose storage class shares one volume across nodes (NFS, CephFS).
	// +kubebuilder:validation:Enum=ReadWriteOnce;ReadWriteMany
	// +optional
	MediaAccessMode string `json:"mediaAccessMode,omitempty"`

	// ProvisionMedia controls whether the chart creates the media PVC. Set false
	// when an external PV backs it (e.g. the demo's NFS export). Default true.
	// +optional
	ProvisionMedia *bool `json:"provisionMedia,omitempty"`

	// KafkaPVC names a pre-created PVC to back the bundled Kafka broker's log dir
	// so topics survive a pod restart/reschedule. Empty (default) → ephemeral
	// emptyDir (topics are recreated by the demo's topics Job + producer retry).
	// +optional
	KafkaPVC string `json:"kafkaPvc,omitempty"`

	// KafkaNode pins the bundled Kafka broker to a node (kubernetes.io/hostname),
	// required when KafkaPVC is a node-local volume. Empty → no node pinning.
	// +optional
	KafkaNode string `json:"kafkaNode,omitempty"`

	// Postgres is the volume of the bundled Postgres (databases.mode perApp or
	// single): a PersistentVolumeClaim, so users, watch state and the catalog
	// outlive the pod. An install whose Postgres already runs on emptyDir stays
	// there until Migrate copies its databases over.
	// +optional
	Postgres PostgresStorageSpec `json:"postgres,omitempty"`

	// LibraryVolumes are further volumes the catalog may keep a library's
	// folders on, beside the media library's own, which is named media. Each is
	// a claim that exists; the chart makes none. It is mounted at
	// /var/lib/katalog-volumes/<name> in every workload that mounts the media
	// library, and read-only where that is. A claim that is not there, or that
	// no pod could mount, is left out, and the LibraryVolumes condition names it.
	// Every one of those workloads mounts every volume: where they run on
	// several nodes, a claim has to be ReadWriteMany.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:XValidation:rule="self.all(v, self.exists_one(w, w.claimName == v.claimName))",message="each claim is listed once"
	// +optional
	LibraryVolumes []LibraryVolume `json:"libraryVolumes,omitempty"`
}

// LibraryVolume is a further volume of the libraries: a name, and a claim.
type LibraryVolume struct {
	// Name is the volume's name, as a library's folder is written with it
	// (archive:/films): 1 to 30 lowercase letters, digits and hyphens, the first
	// a letter, the last a letter or a digit, and not media.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=30
	// +kubebuilder:validation:Pattern=`^[a-z]([a-z0-9-]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self != 'media'",message="media is the name of the media library's own volume"
	Name string `json:"name"`

	// ClaimName is a PersistentVolumeClaim in the platform's namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +kubebuilder:validation:XValidation:rule="self != 'media'",message="media is the claim of the media library itself"
	ClaimName string `json:"claimName"`
}

// PostgresStorageSpec is where the bundled Postgres keeps its data.
type PostgresStorageSpec struct {
	// Size of the claim created for it, postgres-data.
	// +kubebuilder:default="10Gi"
	// +optional
	Size resource.Quantity `json:"size,omitempty"`

	// ClassName is the StorageClass of that claim. Empty: storage.className,
	// else the cluster's default.
	// +optional
	ClassName string `json:"className,omitempty"`

	// ClaimName names an existing PersistentVolumeClaim to keep the data on
	// instead; none is created then.
	// +optional
	ClaimName string `json:"claimName,omitempty"`

	// Migrate moves a database that lives anywhere else — on emptyDir, where
	// the bundled Postgres kept it before it was persistent, or on another
	// claim — onto the claim above: a Job copies every database into it from
	// the running Postgres, and only once the copy has succeeded does the
	// Postgres switch over. Without it the operator never moves the database,
	// since a Postgres started on a new volume starts empty.
	// +optional
	Migrate bool `json:"migrate,omitempty"`
}

// TLSSpec serves the platform's hosts over https with a certificate of its
// own: the Ingress's tls, or on OpenShift the Routes' edge termination. With
// it the platform's scheme is https — the issuer, Keycloak's hostname, the
// public URL the checks use — whatever identity.issuerScheme says.
type TLSSpec struct {
	// SecretName is a kubernetes.io/tls Secret in the platform's namespace, with
	// tls.crt (the certificate and its chain) and tls.key, for hostname and, in
	// subdomains routing, routing.hosts.chino. Bring it, or let cert-manager
	// write it (IssuerRef). Default zaentrum-tls.
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// IssuerRef names the cert-manager Issuer or ClusterIssuer that signs a
	// Certificate for those hosts into SecretName. It takes cert-manager's CRDs
	// in the cluster; without them nothing is issued, and the TLS condition says
	// so.
	// +optional
	IssuerRef *TLSIssuerRef `json:"issuerRef,omitempty"`
}

// TLSIssuerRef names a cert-manager issuer.
type TLSIssuerRef struct {
	// Name of the Issuer (in the platform's namespace) or ClusterIssuer.
	Name string `json:"name"`

	// Kind is Issuer or ClusterIssuer. Default Issuer.
	// +kubebuilder:validation:Enum=Issuer;ClusterIssuer
	// +optional
	Kind string `json:"kind,omitempty"`

	// Group is the issuer's API group, for an external issuer. Default
	// cert-manager.io.
	// +optional
	Group string `json:"group,omitempty"`
}

// RestoreRequestAnnotation asks for the bundled Postgres to be restored from a
// dump of its backups: its value is the dump's name, as status.backup.dumps
// lists them (2026-10-04T00-00-05Z). A value the operator has not answered —
// status.backup.restore.request — starts one restore: before anything stops,
// the set's version is checked against the platform's (the version rule);
// then every client of the database is stopped, the dump is checked and
// restored, and the clients start again.
const RestoreRequestAnnotation = "zaentrum.io/restore-request"

// RestoreAnyVersionAnnotation, holding a set's name, lets a restore of that set
// go on although its version cannot be compared with the platform's: a set
// without backup.json, a release on one side and another tag on the other, or
// two different tags. It never lets a set of a newer release be restored. The
// operator reads it and never writes or removes it.
const RestoreAnyVersionAnnotation = "zaentrum.io/restore-any-version"

// BackupSpec configures backups of the bundled Postgres (databases.mode perApp
// or single): a CronJob dumps every platform database into the claim backups,
// each dump a directory with a checksum of each of its files, and keeps the
// platform's newest Retention, with those held back (status.backup.held).
type BackupSpec struct {
	// Enabled runs the backups. Unset: on wherever the bundled Postgres keeps its
	// data on a claim — a new install — and off where it still runs on an
	// emptyDir, which spec.storage.postgres.migrate moves onto a claim.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Schedule is when a backup runs, as a CronJob schedule, read in TimeZone;
	// without one, in the time zone of the cluster's controller manager.
	// Default "@daily", at midnight.
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// TimeZone is the zone the schedule is read in, a name of the time zone
	// database such as Europe/Zurich; it is written to the CronJob. A name the
	// database does not hold is refused (status.backup.timeZoneRefused), and
	// the CronJob keeps the schedule and zone it has: a schedule changed
	// meanwhile waits too (status.backup.schedule names the one that runs).
	// +optional
	TimeZone string `json:"timeZone,omitempty"`

	// Retention is how many of the platform's own dumps are kept, newest first:
	// once a backup is complete, older ones beyond it are removed. A dump of
	// another platform's, or of nobody that can be told, is not removed, nor
	// one made before a restore that failed, nor the newest before a change of
	// version for 30 days (status.backup.held, status.backup.pruningHeld).
	// Default 7.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Retention int32 `json:"retention,omitempty"`

	// Size of the claim backups, ReadWriteOnce. Default 5Gi.
	// +optional
	Size resource.Quantity `json:"size,omitempty"`

	// ClassName is that claim's StorageClass. Empty: the bundled Postgres's —
	// storage.postgres.className, else storage.className, else the cluster's
	// default.
	// +optional
	ClassName string `json:"className,omitempty"`

	// ClaimName names an existing claim to keep the dumps on instead — one kept
	// from an earlier install, to restore from; none is created then.
	// +optional
	ClaimName string `json:"claimName,omitempty"`
}

// BackupPruningResumeAnnotation lets go of the dumps made before a restore that
// failed, without another restore: its value is
// status.backup.pruningHeld.since, so that it lets go of that failure's hold
// and of no later one. The newest of them stays all the same, until a restore
// of one of them succeeds.
const BackupPruningResumeAnnotation = "zaentrum.io/backup-pruning-resume"

// BackupRequestAnnotation asks for one backup now: a value status.backup.request
// has not answered starts one from the backup CronJob's own Job once no backup
// and no restore runs; where backups are off it is answered and refused. Set a
// fresh value per request.
const BackupRequestAnnotation = "zaentrum.io/backup-request"

// MailSpec names the SMTP server the platform sends its mail through. Mail is
// set up when host and from are set: the operator then gives portal-api the
// settings (PORTAL_MAIL_*), beside the platform's public address
// (PORTAL_PUBLIC_URL), which it gives mail or not, and, with the bundled identity provider, has the realm
// Job write them into the realm's mail settings; the Mail condition says where
// it stands. Without them the realm Job clears the realm's mail settings, and
// no mail is sent.
// +kubebuilder:validation:XValidation:rule="!has(self.host) || size(self.host) == 0 || (has(self.from) && size(self.from) > 0)",message="from is required when host is set"
// +kubebuilder:validation:XValidation:rule="!has(self.user) || size(self.user) == 0 || (has(self.secretName) && size(self.secretName) > 0)",message="secretName is required when user is set"
type MailSpec struct {
	// Host is the name of the SMTP server, e.g. smtp.example.org. Empty: no
	// mail is sent.
	// +kubebuilder:validation:XValidation:rule="!self.matches('[[:cntrl:]]')",message="host must not hold a control character"
	// +optional
	Host string `json:"host,omitempty"`

	// Port is the SMTP server's port, 1 to 65535. Unset: 587 with starttls,
	// 465 with tls, 25 with none.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port int32 `json:"port,omitempty"`

	// Encryption is how the connection to the server is encrypted: starttls,
	// the default, after the greeting; tls from the start; none not at all.
	// +kubebuilder:validation:Enum=starttls;tls;none
	// +optional
	Encryption string `json:"encryption,omitempty"`

	// From is the sender's address. Required with a host.
	// +kubebuilder:validation:XValidation:rule="!self.matches('[[:cntrl:]]')",message="from must not hold a control character"
	// +optional
	From string `json:"from,omitempty"`

	// FromName is the sender's name as a mail program shows it, at most 60
	// characters. Default zaentrum.
	// +kubebuilder:validation:MaxLength=60
	// +kubebuilder:validation:XValidation:rule="!self.matches('[[:cntrl:]]')",message="fromName must not hold a control character"
	// +optional
	FromName string `json:"fromName,omitempty"`

	// User is the name the platform signs in to the server with. Empty: the
	// platform does not sign in.
	// +kubebuilder:validation:XValidation:rule="!self.matches('[[:cntrl:]]')",message="user must not hold a control character"
	// +optional
	User string `json:"user,omitempty"`

	// SecretName names a Secret in the platform's namespace with the key
	// password, the password of user: a name a Secret can have, lowercase
	// letters, digits, hyphens and dots, at most 253 characters. Required with
	// a user. A Secret labelled zaentrum.io/mail that the resource has not
	// named for 10 minutes is removed.
	// +kubebuilder:validation:XValidation:rule="!self.matches('[[:cntrl:]]')",message="secretName must not hold a control character"
	// +kubebuilder:validation:XValidation:rule="self == '' || (size(self) <= 253 && self.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$'))",message="secretName must be a name a Secret can have: lowercase letters, digits, hyphens and dots"
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// AlertsTo are at most 10 addresses that get every alert mail.
	// +kubebuilder:validation:MaxItems=10
	// +kubebuilder:validation:XValidation:rule="self.all(a, !a.matches('[[:cntrl:]]'))",message="alertsTo must not hold a control character"
	// +optional
	AlertsTo []string `json:"alertsTo,omitempty"`
}

// AlertsSpec holds the settings of the platform's five alerts, which
// portal-api starts and ends from the status. The resource holds no defaults:
// a setting left out means its default, which portal-api applies, and a value
// outside its range is refused by the cluster, in the cluster's words.
type AlertsSpec struct {
	// PartNotReadyMinutes is how many minutes a part of the platform is not
	// ready before its alert starts, 1 to 1440. Default 10.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1440
	// +optional
	PartNotReadyMinutes int32 `json:"partNotReadyMinutes,omitempty"`

	// VolumeFullPercent is how full a volume is, in per cent, when its alert
	// starts, 50 to 99. Default 90.
	// +kubebuilder:validation:Minimum=50
	// +kubebuilder:validation:Maximum=99
	// +optional
	VolumeFullPercent int32 `json:"volumeFullPercent,omitempty"`

	// CertificateDays is how many days before the platform's certificate
	// (spec.tls) ends its alert starts, 1 to 90; a certificate that has ended
	// starts it too. Default 14.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=90
	// +optional
	CertificateDays int32 `json:"certificateDays,omitempty"`

	// BackupAgeDays is how many days old the newest good backup may be before
	// its alert starts, 1 to 30; a backup that failed starts it at once.
	// Default 2.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	BackupAgeDays int32 `json:"backupAgeDays,omitempty"`

	// Mail says whether alerts are mailed where mail is set up (spec.mail): to
	// every admin whose account is enabled and has an address, and to every
	// address of spec.mail.alertsTo. Every alert shows in the bell whatever it
	// says. Default true.
	// +optional
	Mail *bool `json:"mail,omitempty"`
}

// AutomationsSpec is the switch of the platform's automations. The resource
// holds no defaults: a setting left out means its default, which portal-api
// applies, and a value outside its range is refused by the cluster, in the
// cluster's words.
type AutomationsSpec struct {
	// Enabled switches the runner of automations on. Default false.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// RunsKeptDays is how many days the runs of automations are kept, 7 to
	// 365. Default 90.
	// +kubebuilder:validation:Minimum=7
	// +kubebuilder:validation:Maximum=365
	// +optional
	RunsKeptDays int32 `json:"runsKeptDays,omitempty"`
}

// FeaturesSpec toggles optional platform capabilities.
type FeaturesSpec struct {
	// GPU enables hardware (NVENC) transcoding on the stream plane.
	// +kubebuilder:default=false
	// +optional
	GPU bool `json:"gpu,omitempty"`

	// Kafka enables the bundled single-node event-stream broker.
	// +kubebuilder:default=true
	// +optional
	Kafka bool `json:"kafka,omitempty"`

	// Pipeline enables the media pipeline (analyzer/packager/transcoder/katalog-ingest).
	// +kubebuilder:default=false
	// +optional
	Pipeline bool `json:"pipeline,omitempty"`
}

// PipelineSpec configures the media pipeline that features.pipeline turns on:
// how the transcoder encodes and how the packager packages. An empty field
// leaves the worker's own default.
type PipelineSpec struct {
	// Encoder is where the transcoder encodes. gpu, the default: NVENC, so the
	// transcoder asks for an NVIDIA GPU (nvidia.com/gpu) and is placed on a node
	// that has one. cpu: libx264 and libx265 on any node, no GPU asked for. HEVC
	// every device decodes (Main or Main 10, 4:2:0, up to 10-bit) is passed
	// through either way. On the CPU, H.264 a browser decodes (8-bit 4:2:0, up
	// to High) is passed through too unless the ladder is "source:hevc", and
	// anything else costs an x265 encode, which takes hours a title.
	// +kubebuilder:validation:Enum=gpu;cpu
	// +optional
	Encoder string `json:"encoder,omitempty"`

	// Ladder adds renditions per title (the transcoder's LADDER): rungs
	// separated by commas, each source or a height such as 720p, optionally
	// with a codec (hevc, h264) and a maxrate (2500k, 3M), e.g. "source,720p".
	// "source:hevc" is HEVC only: one rendition at the source's size, on a CPU
	// too. Every rung is stored beside the library. Empty: one rendition a title.
	// +kubebuilder:validation:Pattern=`^(source|[0-9]{3,4}p)(:(hevc|h264|[0-9]+(\.[0-9]+)?[kKmM]))*(, ?(source|[0-9]{3,4}p)(:(hevc|h264|[0-9]+(\.[0-9]+)?[kKmM]))*)*$`
	// +optional
	Ladder string `json:"ladder,omitempty"`

	// ExtraLadder is the ladder for a title's extras (trailers, featurettes)
	// (EXTRA_LADDER); empty: the transcoder's default, 720p and 480p H.264.
	// "source:hevc" packages extras like titles, HEVC only.
	// +kubebuilder:validation:Pattern=`^(source|[0-9]{3,4}p)(:(hevc|h264|[0-9]+(\.[0-9]+)?[kKmM]))*(, ?(source|[0-9]{3,4}p)(:(hevc|h264|[0-9]+(\.[0-9]+)?[kKmM]))*)*$`
	// +optional
	ExtraLadder string `json:"extraLadder,omitempty"`

	// SegmentSeconds is the length of an HLS segment, and so the transcoder's
	// keyframe interval: SEGMENT_SECONDS of both workers. Empty: theirs, 6.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	// +optional
	SegmentSeconds int32 `json:"segmentSeconds,omitempty"`

	// SurroundAudio adds a 5.1 rendition of each surround track beside its
	// stereo one (the packager's SURROUND_AUDIO): off, eac3 or ac3. Empty: off.
	// Leave it off until chino-stream keeps it from players that cannot decode
	// it.
	// +kubebuilder:validation:Enum=off;eac3;ac3
	// +optional
	SurroundAudio string `json:"surroundAudio,omitempty"`

	// HLSSubtitles names the WebVTT subtitle renditions in the HLS master
	// playlist (the packager's HLS_SUBTITLES). Default false: the clients draw
	// the subtitle sidecars themselves.
	// +optional
	HLSSubtitles bool `json:"hlsSubtitles,omitempty"`

	// PreferredLanguages orders which audio language is the default, e.g.
	// [de, en] (the packager's PREFERRED_LANGUAGES). Empty: the order of the
	// catalog's language list.
	// +optional
	PreferredLanguages []string `json:"preferredLanguages,omitempty"`
}

// LiveWorkerSpec runs the live worker (ADR-0013 of the platform: live rungs
// beside the package, as a supervised safety net): the service that makes,
// segment by segment, the live encodes chino-stream ran itself — a
// supervisor of warm worker processes, one per encode slot, on a GPU — and
// tells chino-stream where it is (LIVE_WORKER_URL) and how far to use it
// (LIVE_WORKER_MODE). Unset: no live worker; chino-stream encodes on its own
// ffmpeg, as before.
type LiveWorkerSpec struct {
	// Enabled renders the live worker: the Deployment and the Service
	// live-worker, and chino-stream's LIVE_WORKER_URL and LIVE_WORKER_MODE.
	// Default false.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Mode is chino-stream's LIVE_WORKER_MODE. off, the default: every
	// session on chino-stream's own ffmpeg, the worker running without
	// traffic. shadow: chino-stream serves as with off and asks the worker for
	// the same segments at prefetch priority, checking what comes back and
	// dropping it. on: new on-the-fly sessions go to the worker. A session
	// keeps the pipeline it began on, whichever way the mode turns.
	// +kubebuilder:validation:Enum=off;shadow;on
	// +optional
	Mode string `json:"mode,omitempty"`

	// Slots are the worker processes the live worker keeps.
	// +optional
	Slots LiveWorkerSlots `json:"slots,omitempty"`

	// Resources of the live-worker container. Unset: requests of 1 CPU and
	// 2Gi, limits of 4 CPUs and 8Gi, with the GPU one nvidia.com/gpu (the
	// transcoder's); without it requests of 500m and 1Gi. With the GPU,
	// nvidia.com/gpu: 1 is added where these name none.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// GPU places the live worker on an NVIDIA GPU, as pipeline.encoder gpu
	// places the transcoder.
	// +optional
	GPU LiveWorkerGPUSpec `json:"gpu,omitempty"`
}

// LiveWorkerSlots are the live worker's worker processes: one job each at a
// time, a crash costing that one job.
type LiveWorkerSlots struct {
	// GPU is how many video encodes run at once (LIVE_WORKER_GPU_SLOTS), each
	// slot holding one hardware encode session; the pods sharing a GPU, the
	// transcoder's included, must stay within its session limit together (8 on
	// current consumer drivers). Default 4; 0 encodes video in the CPU slots.
	// Without the GPU there are none.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=32
	// +optional
	GPU *int32 `json:"gpu,omitempty"`

	// CPU is how many audio and subtitle jobs run at once
	// (LIVE_WORKER_CPU_SLOTS); without GPU slots, video too. Default 2.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=32
	// +optional
	CPU *int32 `json:"cpu,omitempty"`
}

// LiveWorkerGPUSpec is where the live worker finds its GPU.
type LiveWorkerGPUSpec struct {
	// Enabled asks for the GPU, the default: nvidia.com/gpu, the toleration and
	// the node selector below, the worker's CUDA backend and
	// NVIDIA_DRIVER_CAPABILITIES=all (Vulkan, which tone mapping on the GPU
	// runs on). false: no GPU asked for, tolerated or looked for, and video is
	// encoded on the CPU (libx264), slowly — for a box without one.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// NodeSelector picks the nodes the worker runs on. Empty: the
	// transcoder's, nvidia.com/gpu.present: "true".
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// Tolerations are the taints it tolerates. Empty: the transcoder's, the
	// nvidia.com/gpu NoSchedule taint.
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
}

// NetworkSpec configures network-level platform behaviour.
type NetworkSpec struct {
	// IssuerHostAliasIP adds a hostAliases entry (this IP → the public host) to
	// the OIDC validators so in-cluster token validation reaches an edge-terminated
	// HTTPS issuer (split-horizon). Empty = no hostAliases.
	// +optional
	IssuerHostAliasIP string `json:"issuerHostAliasIP,omitempty"`
}

// VPNSpec names the platform's VPN, a service of its own that addons use:
// WireGuard gateways behind a SOCKS5 proxy Service. An addon assigns a pod to
// it with the label zaentrum.io/vpn: "true" on the pod template of a Deployment
// or a Job — the gateways admit only such pods — and its program reaches the
// internet through the proxy, zaentrum.vpn.proxy in the addon's values. A
// NetworkPolicy the operator renders lets such a pod connect directly only to
// ClusterCIDRs: with the VPN down it has no internet, rather than a way around
// the VPN. No platform pod uses it.
// +kubebuilder:validation:XValidation:rule="!has(self.proxy) || size(self.proxy) == 0 || (has(self.clusterCIDRs) && size(self.clusterCIDRs) > 0)",message="clusterCIDRs is required when proxy is set"
type VPNSpec struct {
	// Proxy is the VPN's SOCKS5 proxy: a socks5:// or socks5h:// URL with a
	// host — a DNS name, an IPv4 address or an IPv6 one in brackets — and a
	// port, and nothing else (no credentials: every addon is handed it), e.g.
	// socks5h://vpn.vpn.svc.cluster.local:1080 (socks5h: the proxy resolves
	// names too). Every addon gets it as zaentrum.vpn.proxy. Empty: the
	// platform has no VPN, and an addon that assigns a pod to it is refused.
	// +kubebuilder:validation:Pattern=`^socks5h?://([a-zA-Z0-9]([-a-zA-Z0-9]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([-a-zA-Z0-9]*[a-zA-Z0-9])?)*\.?|\[[0-9a-fA-F.]*:[0-9a-fA-F:.]*\]):([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$`
	// +optional
	Proxy string `json:"proxy,omitempty"`

	// ClusterCIDRs are the cluster's pod and service networks, e.g. k3s's
	// 10.42.0.0/16 and 10.43.0.0/16: the only addresses a pod assigned to the
	// VPN may connect to directly, on any port. Required with a proxy; a /0,
	// every address, is refused.
	// +kubebuilder:validation:items:Format=cidr
	// +kubebuilder:validation:items:Pattern=`/[1-9][0-9]{0,2}$`
	// +optional
	ClusterCIDRs []string `json:"clusterCIDRs,omitempty"`
}

// RoutingSpec selects how the platform is exposed.
type RoutingSpec struct {
	// ProvisionIngress renders a plain-Kubernetes Ingress. Default true.
	// +optional
	ProvisionIngress *bool `json:"provisionIngress,omitempty"`

	// ProvisionRoutes renders OpenShift Routes (single-origin paths). Default false.
	// +optional
	ProvisionRoutes *bool `json:"provisionRoutes,omitempty"`

	// Mode is "pathRouted" (everything on Hostname — profile B1, the default) or
	// "subdomains" (chino gets its own host serving the SPA at /; additive — the
	// path-routed surfaces on Hostname remain).
	// +kubebuilder:validation:Enum=pathRouted;subdomains
	// +kubebuilder:default=pathRouted
	// +optional
	Mode string `json:"mode,omitempty"`

	// Hosts names the per-product public hosts used in subdomains mode.
	// +optional
	Hosts RoutingHosts `json:"hosts,omitempty"`
}

// RoutingHosts are the per-product public hosts (subdomains mode).
type RoutingHosts struct {
	// Chino is the host serving the chino SPA at "/", e.g. chino.example.com.
	// +optional
	Chino string `json:"chino,omitempty"`
}

// EventStreamingSpec selects the Kafka the platform rides: the bundled
// single-node broker, or a shared external cluster (per-tenant topic prefix +
// mTLS), such as a Strimzi cluster.
type EventStreamingSpec struct {
	// Mode is "bundled" (default) or "external".
	// +kubebuilder:validation:Enum=bundled;external
	// +kubebuilder:default=bundled
	// +optional
	Mode string `json:"mode,omitempty"`

	// Bootstrap is the external bootstrap server list, e.g.
	// my-cluster-kafka-bootstrap.kafka.svc:9093.
	// +optional
	Bootstrap string `json:"bootstrap,omitempty"`

	// CertSecret names a secret IN THIS NAMESPACE holding user.crt/user.key/
	// ca.crt (a copied KafkaUser secret) for mTLS; empty = plaintext.
	// +optional
	CertSecret string `json:"certSecret,omitempty"`

	// TopicPrefix is the per-tenant topic namespace on a shared cluster
	// (e.g. "media."). Default "stube.".
	// +kubebuilder:default="stube."
	// +optional
	TopicPrefix string `json:"topicPrefix,omitempty"`

	// GroupPrefix is the per-instance consumer-group namespace on a shared
	// broker (e.g. "tenant-"): the pipeline workers' and the catalog
	// enricher's consumer groups carry it, and the one portal-api reads the
	// facts in, so instances sharing a broker never share a group. Empty: the
	// groups keep their unprefixed names, as before, and an instance that
	// already consumes keeps its committed offsets. A group a prefix newly
	// names has no offsets yet and starts at the earliest one retained (the
	// workers' auto.offset.reset=earliest), so setting it on an instance
	// re-reads what its topics retain.
	// +optional
	GroupPrefix string `json:"groupPrefix,omitempty"`
}

// SecretsSpec controls secret provisioning.
type SecretsSpec struct {
	// External means the platform's Secrets are pre-created (e.g. by CI) and
	// left alone. Default false: the operator generates each one it needs once,
	// from crypto/rand, owns it and never rotates it — zaentrum-db,
	// zaentrum-stream-signing and, with bundled identity, zaentrum-keycloak,
	// zaentrum-keycloak-admin and zaentrum-demo-user.
	// +optional
	External bool `json:"external,omitempty"`
}

// DatabasesSpec configures the per-app database layout.
type DatabasesSpec struct {
	// Mode is "perApp" (a DB per service), "single", or "external" (shared cluster).
	// +kubebuilder:default=perApp
	// +optional
	Mode string `json:"mode,omitempty"`
	// +kubebuilder:default=chino
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([A-Za-z0-9_][A-Za-z0-9_.-]{0,62})?$`
	// +optional
	Chino string `json:"chino,omitempty"`
	// +kubebuilder:default=katalog
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([A-Za-z0-9_][A-Za-z0-9_.-]{0,62})?$`
	// +optional
	Katalog string `json:"katalog,omitempty"`
	// Keycloak is the name of Keycloak's database. With the bundled Postgres,
	// Keycloak's start creates it where it is missing, so a new name starts
	// Keycloak on a new, empty database, which imports the realm anew; the
	// accounts stay in the database of the old name.
	// +kubebuilder:default=keycloak
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([A-Za-z0-9_][A-Za-z0-9_.-]{0,62})?$`
	// +optional
	Keycloak string `json:"keycloak,omitempty"`
	// Portal is the name of the portal's database. With the bundled Postgres,
	// portal-api's start creates it where it is missing, so a new name starts
	// the portal on a new, empty database; what the old one holds stays in it.
	// +kubebuilder:default=portal
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([A-Za-z0-9_][A-Za-z0-9_.-]{0,62})?$`
	// +optional
	Portal string `json:"portal,omitempty"`

	// External configures the shared database cluster used when Mode is
	// "external": the chart skips the bundled postgres + create-db init
	// containers (DB provisioning is the tenant's job) and the names above then
	// address databases ON the shared cluster (e.g. chino_beta).
	// +optional
	External DatabaseExternalSpec `json:"external,omitempty"`
}

// DatabaseExternalSpec points the platform at a shared Postgres.
type DatabaseExternalSpec struct {
	// Host of the shared cluster, e.g. postgres.example.com.
	// +kubebuilder:validation:Pattern=`^(|([[][0-9A-Fa-f:.]+[]]|[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?([.][A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?)*[.]?)(,([[][0-9A-Fa-f:.]+[]]|[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?([.][A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?)*[.]?))*)$`
	// +optional
	Host string `json:"host,omitempty"`
	// +kubebuilder:default=5432
	// +optional
	Port int32 `json:"port,omitempty"`
	// +kubebuilder:default=require
	// +kubebuilder:validation:Enum="";disable;allow;prefer;require;verify-ca;verify-full
	// +optional
	SSLMode string `json:"sslmode,omitempty"`
}

// KeycloakSpec configures the bundled Keycloak image.
type KeycloakSpec struct {
	// Image is the bundled Keycloak container image.
	// +kubebuilder:default="quay.io/keycloak/keycloak:26.0.7"
	// +optional
	Image string `json:"image,omitempty"`
}

// UpdateSpec configures the Stage-2 auto-update behaviour.
type UpdateSpec struct {
	// Mode is "manual" (default) or "auto".
	// +kubebuilder:default=manual
	// +optional
	Mode UpdateMode `json:"mode,omitempty"`
}

// VerifyRequestAnnotation asks the operator for a verification run: any value
// it has not answered yet (status.verification.request) starts one once the
// platform is Ready. Set a fresh token per request.
const VerifyRequestAnnotation = "zaentrum.io/verify-request"

// VerificationSpec configures the platform's self-test: the chart's test hook,
// which the operator runs after every update and on request and reports in
// status.verification.
type VerificationSpec struct {
	// Enabled runs the checks after every update that leaves the platform
	// Ready, and whenever the zaentrum.io/verify-request annotation changes.
	// Default true.
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// ZaentrumSpec defines the desired state of a Zaentrum platform instance.
type ZaentrumSpec struct {
	// Channel selects the release train (consumed by Stage-2 auto-update).
	// +kubebuilder:default=stable
	// +optional
	Channel Channel `json:"channel,omitempty"`

	// Version is the image tag applied to every ghcr.io/zaentrum/* image.
	// +kubebuilder:default=latest
	// +optional
	Version string `json:"version,omitempty"`

	// Hostname is the public host: issuer host + ingress host + KC_HOSTNAME.
	// +kubebuilder:default=zaentrum.localhost
	// +optional
	Hostname string `json:"hostname,omitempty"`

	// TLS serves the hosts over https with a certificate of the platform's own:
	// a Secret, or one cert-manager issues. Unset: the platform serves plain
	// http, unless TLS is terminated in front of it (identity.issuerScheme
	// https) or by the OpenShift router (routing.provisionRoutes).
	// +optional
	TLS *TLSSpec `json:"tls,omitempty"`

	// Identity configures the OIDC provider.
	// +optional
	Identity IdentitySpec `json:"identity,omitempty"`

	// EventStreaming selects the bundled broker or a shared external Kafka.
	// +optional
	EventStreaming EventStreamingSpec `json:"eventStreaming,omitempty"`

	// Storage configures persistent storage.
	// +optional
	Storage StorageSpec `json:"storage,omitempty"`

	// Features toggles optional capabilities.
	// +optional
	Features FeaturesSpec `json:"features,omitempty"`

	// Pipeline configures the media pipeline features.pipeline turns on.
	// +optional
	Pipeline PipelineSpec `json:"pipeline,omitempty"`

	// LiveWorker runs the live worker, which makes chino-stream's live encodes.
	// Unset: none; chino-stream encodes them itself, as before.
	// +optional
	LiveWorker LiveWorkerSpec `json:"liveWorker,omitempty"`

	// Backup configures backups of the bundled Postgres.
	// +optional
	Backup BackupSpec `json:"backup,omitempty"`

	// Mail names the SMTP server the platform sends mail through. Unset: no
	// mail is sent.
	// +optional
	Mail MailSpec `json:"mail,omitempty"`

	// Alerts sets when the platform's alerts start, and whether they are
	// mailed. portal-api reads the status every 60 seconds, shows each alert in
	// the portal's bell for admins and, where mail is set up, mails it when it
	// starts and when it ends. Unset: every field its default.
	// +optional
	Alerts AlertsSpec `json:"alerts,omitempty"`

	// Automations switches the runner of automations on or off and sets how
	// long their runs are kept. Unset: the runner is off.
	// +optional
	Automations *AutomationsSpec `json:"automations,omitempty"`

	// TimeZone is the platform's time zone, a name of the time zone database
	// such as Europe/Zurich: portal-api reads a schedule and a time of day in
	// it, and judges whether it knows the name. Unset: UTC. The backups have a
	// zone of their own, spec.backup.timeZone.
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^([A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*)?$`
	// +optional
	TimeZone string `json:"timeZone,omitempty"`

	// Update configures Stage-2 auto-update.
	// +optional
	Update UpdateSpec `json:"update,omitempty"`

	// Verification configures the platform's self-test after each update.
	// +optional
	Verification VerificationSpec `json:"verification,omitempty"`

	// Network configures split-horizon / hostAliases.
	// +optional
	Network NetworkSpec `json:"network,omitempty"`

	// VPN names the platform's VPN, which addons assign pods to; no platform
	// pod uses it. Unset: the platform has no VPN.
	// +optional
	VPN VPNSpec `json:"vpn,omitempty"`

	// Routing selects Ingress vs OpenShift Routes.
	// +optional
	Routing RoutingSpec `json:"routing,omitempty"`

	// Secrets says whether the platform's Secrets are the operator's to make or
	// provided from outside.
	// +optional
	Secrets SecretsSpec `json:"secrets,omitempty"`

	// Databases configures the per-app database layout.
	// +optional
	Databases DatabasesSpec `json:"databases,omitempty"`

	// Keycloak configures the bundled Keycloak image.
	// +optional
	Keycloak KeycloakSpec `json:"keycloak,omitempty"`

	// ImagePullSecrets are added to every workload (private registries).
	// +optional
	ImagePullSecrets []string `json:"imagePullSecrets,omitempty"`

	// PartOf sets the app.kubernetes.io/part-of label value (default: the namespace).
	// +optional
	PartOf string `json:"partOf,omitempty"`

	// Replicas overrides the replica count of individual app-tier Deployments by
	// name, e.g. {"chino-api": 2, "katalog-api": 3}. Unlisted services stay at 1.
	// Stateful backers (postgres/valkey/kafka/keycloak) are NOT scalable this way.
	// Set from the portal operator console; the operator reconciles it so the
	// change persists (a raw Deployment edit would be reverted on the next pass).
	// +optional
	Replicas map[string]int32 `json:"replicas,omitempty"`
}

// InstallSource says how the operator's OWN controller was installed. It is
// derived from the cluster, never configured by a field on the CR — an
// installer that lies about itself is worse than one that says "unknown".
// +kubebuilder:validation:Enum=olm;manifest;appliance;unknown
type InstallSource string

const (
	// InstallSourceOLM means the controller's Deployment (or its pod) is owned
	// by a ClusterServiceVersion: OLM/OperatorHub owns its lifecycle.
	InstallSourceOLM InstallSource = "olm"
	// InstallSourceManifest means a plain apply of deploy/operator-install.yaml
	// or `kubectl apply -k operator/config` — a cluster-admin or a GitOps job.
	InstallSourceManifest InstallSource = "manifest"
	// InstallSourceAppliance means the controller was baked into the all-in-one
	// image, which is the one case the cluster cannot be asked about: it looks
	// exactly like a manifest apply, so that image stamps
	// ZAENTRUM_INSTALL_SOURCE=appliance onto the manager container.
	InstallSourceAppliance InstallSource = "appliance"
	// InstallSourceUnknown means the controller could not read its own pod.
	InstallSourceUnknown InstallSource = "unknown"
)

// ControllerStatus reports the operator's OWN control plane: the image the
// controller pod runs, how it was installed, and whether the channel carries
// something newer.
//
// It is a reading, not a lever. status.currentVersion and spec.version are the
// PLATFORM; this is the operator itself, and the operator must never upgrade
// it — replacing a control plane is a cluster-admin / OLM / GitOps job. What
// the product owes its operator is the fact, so "which operator am I running,
// and is it current?" stops being a question only kubectl can answer.
type ControllerStatus struct {
	// Image is the image the controller pod actually runs, exactly as written
	// (a tag, a digest, or both). Empty when the pod could not be read.
	Image string `json:"image"`

	// Version is the image's tag when it has one, else its short (12 hex
	// character) digest, else "unknown".
	Version string `json:"version"`

	// Source is how this controller was installed.
	Source InstallSource `json:"source"`

	// AvailableUpdate is a newer controller version discovered on the CR's
	// channel. Empty when there is none, when spec.version pins a tag (the CR
	// has opted out of channel tracking entirely), or when discovery failed.
	AvailableUpdate string `json:"availableUpdate"`

	// ObservedAt is when this reading last CHANGED — not when it was last
	// taken. The reading is retaken every pass; the timestamp moves only when
	// something about it does (see internal/controller/self.go for why).
	ObservedAt metav1.Time `json:"observedAt"`
}

// VerificationResult is the verdict of the platform's latest self-test.
// +kubebuilder:validation:Enum=Passed;Failed;Running;Skipped;Error
type VerificationResult string

const (
	// VerificationPassed means every check passed (warnings and skips allowed).
	VerificationPassed VerificationResult = "Passed"
	// VerificationFailed means at least one check failed; checks says which.
	VerificationFailed VerificationResult = "Failed"
	// VerificationRunning means a run is in flight.
	VerificationRunning VerificationResult = "Running"
	// VerificationSkipped means verification is disabled (spec.verification).
	VerificationSkipped VerificationResult = "Skipped"
	// VerificationError means no verdict could be reached — the run could not
	// start, or ended without a readable report (an image that does not pull,
	// the deadline, an account that could not be prepared). message says why.
	VerificationError VerificationResult = "Error"
)

// VerificationTrigger says what started a verification run.
// +kubebuilder:validation:Enum=update;request
type VerificationTrigger string

const (
	// VerificationTriggerUpdate is a run for a platform whose images changed.
	VerificationTriggerUpdate VerificationTrigger = "update"
	// VerificationTriggerRequest is a run the zaentrum.io/verify-request
	// annotation asked for.
	VerificationTriggerRequest VerificationTrigger = "request"
)

// VerificationCheckStatus is one check's outcome.
// +kubebuilder:validation:Enum=ok;warn;fail;skip
type VerificationCheckStatus string

const (
	// VerificationCheckOK is a check that passed.
	VerificationCheckOK VerificationCheckStatus = "ok"
	// VerificationCheckWarn is a check that passed with a warning.
	VerificationCheckWarn VerificationCheckStatus = "warn"
	// VerificationCheckFail is a check that failed.
	VerificationCheckFail VerificationCheckStatus = "fail"
	// VerificationCheckSkip is a check that did not run (e.g. sign-in without
	// an account to sign in with).
	VerificationCheckSkip VerificationCheckStatus = "skip"
)

// VerificationCheck is one line of the run's report.
type VerificationCheck struct {
	// Name of the check, as the check runner names it.
	Name string `json:"name"`
	// Status is ok, warn, fail or skip.
	Status VerificationCheckStatus `json:"status"`
	// Detail is what the check saw, at most 200 characters.
	// +optional
	Detail string `json:"detail,omitempty"`
}

// VerificationStatus reports the platform's latest self-test: the chart's test
// hook (`zae doctor`, outside-in against the public URL, with a real sign-in),
// which the operator runs after every update and on request.
//
// It is a reading beside the platform's status, never a gate: it does not move
// the phase or the Ready condition, and a failed run is not retried by itself —
// only a new update or a new request starts another.
type VerificationStatus struct {
	// Result is Passed, Failed, Running, Skipped or Error.
	Result VerificationResult `json:"result"`

	// Trigger is what started the run: update or request.
	// +optional
	Trigger VerificationTrigger `json:"trigger,omitempty"`

	// Request is the zaentrum.io/verify-request value the run answered.
	// +optional
	Request string `json:"request,omitempty"`

	// Fingerprint identifies the platform the run verified: the first 12 hex
	// characters of the sha256 over the sorted "deployment/container=image"
	// lines of every platform Deployment (init containers included), images as
	// applied after digest pinning. A run starts whenever it moves.
	// +optional
	Fingerprint string `json:"fingerprint,omitempty"`

	// Version is status.currentVersion when the run started.
	// +optional
	Version string `json:"version,omitempty"`

	// StartedAt is when the run started.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// FinishedAt is when the run ended.
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`

	// Job is the name of the run's Job, in the platform's namespace.
	// +optional
	Job string `json:"job,omitempty"`

	// Passed counts the report's checks that passed.
	Passed int32 `json:"passed"`
	// Failed counts the report's checks that failed.
	Failed int32 `json:"failed"`
	// Warned counts the report's checks that passed with a warning.
	Warned int32 `json:"warned"`
	// Skipped counts the report's checks that did not run.
	Skipped int32 `json:"skipped"`

	// Checks are the report's lines, at most 40; when there are more, failures
	// and warnings are kept first and message says how many are not shown.
	// +optional
	Checks []VerificationCheck `json:"checks,omitempty"`

	// Message is one line about the result: a summary, or why there is none.
	// +optional
	Message string `json:"message,omitempty"`
}

// BackupStatus reports the bundled Postgres's backups, as the backup Jobs'
// own summaries say, and the latest restore.
type BackupStatus struct {
	// LastSuccess is when the latest backup that succeeded ended.
	// +optional
	LastSuccess *metav1.Time `json:"lastSuccess,omitempty"`

	// LastDump is the dump that backup wrote: the name to restore it by.
	// +optional
	LastDump string `json:"lastDump,omitempty"`

	// LastFailure is when the latest backup that failed ended; the Backup
	// condition says why while it is the latest backup.
	// +optional
	LastFailure *metav1.Time `json:"lastFailure,omitempty"`

	// Dumps are the dumps on the claim, newest first, as the latest backup that
	// succeeded left them.
	// +optional
	Dumps []string `json:"dumps,omitempty"`

	// Held are the dumps the latest backup that succeeded held back from
	// removal, newest first, and why: the first 25, and one BeforeFailedRestore
	// where there is one and none of these is.
	// +optional
	Held []HeldDump `json:"held,omitempty"`

	// PruningHeld says that a restore failed, and that the dumps made before it
	// are held back for it; empty while none are.
	// +optional
	PruningHeld *PruningHold `json:"pruningHeld,omitempty"`

	// Sets are the sets on the backups' claim, newest first, as its measuring
	// found them: the newest 30, fewer where 30 do not fit its report, and one
	// a restore asked for by name, however old.
	// +optional
	Sets []BackupSet `json:"sets,omitempty"`

	// Job is the latest backup's Job.
	// +optional
	Job string `json:"job,omitempty"`

	// Running is the name of the backup Job that runs, the schedule's or one
	// asked for; empty while none runs.
	// +optional
	Running string `json:"running,omitempty"`

	// Schedule is when the CronJob runs a backup, as the CronJob holds it: not
	// spec.backup.schedule while spec.backup.timeZone is refused; empty while
	// backups are off.
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// TimeZone is the zone the CronJob's schedule is read in, as the CronJob
	// holds it; empty where it names none.
	// +optional
	TimeZone string `json:"timeZone,omitempty"`

	// NextRun is when the schedule is next due, where TimeZone names its zone.
	// +optional
	NextRun *metav1.Time `json:"nextRun,omitempty"`

	// TimeZoneRefused says why spec.backup.timeZone is not the zone the
	// schedule is read in; empty where it is, and where none is set.
	// +optional
	TimeZoneRefused string `json:"timeZoneRefused,omitempty"`

	// Request is the last zaentrum.io/backup-request value answered: the backup
	// it started has ended, or it was refused because the platform makes no
	// backups.
	// +optional
	Request string `json:"request,omitempty"`

	// Restore is the latest restore the zaentrum.io/restore-request annotation
	// asked for.
	// +optional
	Restore *RestoreStatus `json:"restore,omitempty"`
}

// HeldDump is a dump the backups do not remove, however old.
type HeldDump struct {
	// Name is the dump's directory.
	Name string `json:"name"`

	// Reason is why: OtherInstallation (another platform made it),
	// UnknownMaker (nothing says who did), BeforeFailedRestore (made before a
	// restore that failed) or BeforeVersionChange (the newest made before a
	// change of the version that runs, held for 30 days).
	Reason string `json:"reason"`
}

// PruningHold says which dumps a restore that failed holds back.
type PruningHold struct {
	// Since is when the restore that failed started: every dump made before is
	// held. The annotation zaentrum.io/backup-pruning-resume with this time ends
	// that.
	Since metav1.Time `json:"since"`

	// Restore is the zaentrum.io/restore-request value of the restore that
	// failed.
	// +optional
	Restore string `json:"restore,omitempty"`

	// FirstSince is that of the first of several restores that failed, where
	// none of a dump made before it succeeded in between.
	// +optional
	FirstSince *metav1.Time `json:"firstSince,omitempty"`

	// Resumed says that the annotation ended the hold: the newest dump made
	// before each of Since, FirstSince and ResumedSince stays, until such a
	// restore succeeds; the others beyond spec.backup.retention go one a backup.
	// +optional
	Resumed bool `json:"resumed,omitempty"`

	// ResumedSince is that of the first restore that failed after the
	// annotation had ended a hold before this one.
	// +optional
	ResumedSince *metav1.Time `json:"resumedSince,omitempty"`

	// RestoredAt is when a restore of a dump made before the first failure
	// succeeded. What is held then stays for 30 days more, and until
	// spec.backup.retention dumps were made since. A later restore of a dump made
	// between the two takes it back.
	// +optional
	RestoredAt *metav1.Time `json:"restoredAt,omitempty"`
}

// BackupSet is one set on the backups' claim.
type BackupSet struct {
	// Name is the set's directory, the name to restore it by.
	Name string `json:"name"`

	// Bytes is the size of its files.
	Bytes int64 `json:"bytes"`

	// Version is the version of the platform that made it, from its
	// backup.json; empty without one.
	// +optional
	Version string `json:"version,omitempty"`

	// Whole says that its SHA256SUMS is there; the restore checks every
	// checksum.
	Whole bool `json:"whole"`

	// Own says whether this platform made it, by the uid in its backup.json;
	// absent without one.
	// +optional
	Own *bool `json:"own,omitempty"`

	// VersionRule is what the version rule says of the set now, against the
	// version that runs: ok, newer (a newer release, which is never restored)
	// or not-comparable (restored only with zaentrum.io/restore-any-version).
	// +kubebuilder:validation:Enum=ok;newer;not-comparable
	// +optional
	VersionRule string `json:"versionRule,omitempty"`
}

// What the version rule says of a set, in status.backup.sets[].versionRule.
const (
	// VersionRuleOK is a set of the same release as the platform or an older
	// one, or of the same other tag: its restore goes on.
	VersionRuleOK = "ok"
	// VersionRuleNewer is a set of a newer release: it is never restored.
	VersionRuleNewer = "newer"
	// VersionRuleNotComparable is a set without a version, or whose version
	// cannot be compared with the platform's: it is restored only with
	// zaentrum.io/restore-any-version.
	VersionRuleNotComparable = "not-comparable"
)

// RestoreResult is where a restore of the bundled Postgres is.
// +kubebuilder:validation:Enum=Stopping;Running;Succeeded;Failed;Refused
type RestoreResult string

const (
	// RestoreStopping means the database's clients are being stopped; the
	// restore starts once they are down.
	RestoreStopping RestoreResult = "Stopping"
	// RestoreRunning means the restore Job runs.
	RestoreRunning RestoreResult = "Running"
	// RestoreSucceeded means every database was restored from the dump and the
	// bundled identity provider, where there is one, is in step with the
	// install's Secrets.
	RestoreSucceeded RestoreResult = "Succeeded"
	// RestoreFailed means the restore failed once it had begun; message says
	// how far it came.
	RestoreFailed RestoreResult = "Failed"
	// RestoreRefused means the restore changed nothing: the version rule
	// refused the set, the claim did not hold it or could not be read, the dump
	// was not whole or did not match its checksums, or the request could not be
	// carried out. The Restore condition's reason names the cause.
	RestoreRefused RestoreResult = "Refused"
)

// RestoreStatus reports one restore of the bundled Postgres.
type RestoreStatus struct {
	// Request is the zaentrum.io/restore-request value — the dump's name — this
	// restore answers.
	Request string `json:"request"`

	// Result is Stopping, Running, Succeeded, Failed or Refused.
	Result RestoreResult `json:"result"`

	// Job is the restore's Job.
	// +optional
	Job string `json:"job,omitempty"`

	// StartedAt is when the restore was asked for and the clients began to stop.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// FinishedAt is when it ended.
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`

	// Message is what was restored, or why not.
	// +optional
	Message string `json:"message,omitempty"`
}

// StorageRequestAnnotation asks the operator to measure every volume now: a
// value status.storage.request has not answered starts every measuring Job,
// unless a restore runs. Set a fresh value per request.
const StorageRequestAnnotation = "zaentrum.io/storage-request"

// StorageStatus is what the measuring Jobs found.
type StorageStatus struct {
	// Volumes are the claims the platform uses, each with the size it asks for
	// and, once measured, the filesystem it is on.
	// +optional
	Volumes []VolumeStatus `json:"volumes,omitempty"`

	// Databases are the bundled Postgres's platform databases and their sizes.
	// Absent with external databases.
	// +optional
	Databases []DatabaseSize `json:"databases,omitempty"`

	// Request is the last zaentrum.io/storage-request value answered: every
	// measuring Job it started has ended.
	// +optional
	Request string `json:"request,omitempty"`
}

// VolumeStatus is one claim the platform uses, as it was last measured.
type VolumeStatus struct {
	// Name is media, postgres-data, backups or kafka, whatever the claim is
	// called.
	// +kubebuilder:validation:Enum=media;postgres-data;backups;kafka
	Name string `json:"name"`

	// Claim is the PersistentVolumeClaim measured.
	Claim string `json:"claim"`

	// RequestBytes is the size the claim asks for, whether or not it is
	// measured.
	// +optional
	RequestBytes *int64 `json:"requestBytes,omitempty"`

	// SizeBytes is the size of the filesystem the claim is on, which can be
	// larger than the claim asks for.
	// +optional
	SizeBytes *int64 `json:"sizeBytes,omitempty"`

	// FreeBytes is what the platform can still write there; blocks kept for
	// root count as used.
	// +optional
	FreeBytes *int64 `json:"freeBytes,omitempty"`

	// Filesystem identifies the filesystem and the node it was measured on:
	// volumes with the same one are on one disk. Volumes with different ones
	// can still share free space, as subvolumes of one pool do. Absent where
	// the filesystem reports no id, as a network share does: such a volume
	// joins no other.
	// +optional
	Filesystem string `json:"filesystem,omitempty"`

	// MeasuredAt is when these figures were taken. They stay, with this time,
	// when a later measuring fails.
	// +optional
	MeasuredAt *metav1.Time `json:"measuredAt,omitempty"`
}

// DatabaseSize is one platform database of the bundled Postgres.
type DatabaseSize struct {
	// Name is the database's key in spec.databases: chino, katalog, keycloak
	// or portal.
	Name string `json:"name"`

	// Bytes is its size, as Postgres counts it.
	Bytes int64 `json:"bytes"`
}

// ComponentStatus reports the readiness of one managed Deployment.
type ComponentStatus struct {
	// Name is the Deployment name.
	Name string `json:"name"`
	// Ready is true when all replicas of the Deployment are available.
	Ready bool `json:"ready"`
	// Image is the primary container image (with tag) currently applied.
	Image string `json:"image,omitempty"`
	// NotReadySince is the time the part was first seen not ready while it is
	// meant to run. It is absent while the part is ready, and while the part is
	// meant to run at 0: one an admin stopped, and every part the operator
	// keeps stopped for a restore.
	// +optional
	NotReadySince *metav1.Time `json:"notReadySince,omitempty"`
	// Stalled is true while the part's rollout has given up, and absent
	// otherwise. A part can be ready and stalled at once: what ran before
	// still serves.
	// +optional
	Stalled bool `json:"stalled,omitempty"`
}

// CertificateStatus is the platform's own certificate (spec.tls), as the
// operator last read it from its Secret.
type CertificateStatus struct {
	// NotAfter is when the certificate ends.
	NotAfter metav1.Time `json:"notAfter"`

	// Names are the names the certificate is for: its DNS names, or its common
	// name where it has none.
	// +optional
	Names []string `json:"names,omitempty"`
}

// ZaentrumStatus reports the observed state of a Zaentrum platform instance.
type ZaentrumStatus struct {
	// Phase is a coarse human-facing lifecycle string.
	// +optional
	Phase string `json:"phase,omitempty"`

	// CurrentVersion mirrors the version most recently applied to the cluster.
	// +optional
	CurrentVersion string `json:"currentVersion,omitempty"`

	// AvailableUpdate is the newest in-channel tag discovered by Stage-2
	// auto-update logic, if any.
	// +optional
	AvailableUpdate string `json:"availableUpdate,omitempty"`

	// ObservedGeneration is the .metadata.generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions follow the standard Kubernetes condition convention.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Components reports per-Deployment readiness.
	// +optional
	Components []ComponentStatus `json:"components,omitempty"`

	// Certificate is the platform's own certificate (spec.tls), as the
	// operator reads it from its Secret on every pass. Absent without spec.tls,
	// and while the Secret is not there or holds no certificate that can be
	// read.
	// +optional
	Certificate *CertificateStatus `json:"certificate,omitempty"`

	// Controller reports the operator's own controller — what it runs, how it
	// was installed and whether something newer is out. Reported, never acted
	// on. Absent until a controller that knows how to read itself reconciles
	// the CR.
	// +optional
	Controller *ControllerStatus `json:"controller,omitempty"`

	// Verification reports the platform's latest self-test. Absent until the
	// first run; see VerificationStatus.
	// +optional
	Verification *VerificationStatus `json:"verification,omitempty"`

	// Backup reports the bundled Postgres's backups and the latest restore.
	// With external databases it holds no more than a restore and a backup
	// asked for, both refused there.
	// +optional
	Backup *BackupStatus `json:"backup,omitempty"`

	// Storage is what the measuring Jobs found: one Job for each claim the
	// platform uses, every hour, on zaentrum.io/storage-request and, for the
	// backups' claim, after each backup.
	// +optional
	Storage *StorageStatus `json:"storage,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=stb,path=zaentrums,singular=zaentrum
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.status.currentVersion`
// +kubebuilder:printcolumn:name="Verified",type=string,JSONPath=`.status.verification.result`
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.spec.hostname`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Zaentrum is the Schema for the zaentrums API; one CR drives the whole platform.
type Zaentrum struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ZaentrumSpec   `json:"spec,omitempty"`
	Status ZaentrumStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ZaentrumList contains a list of Zaentrum.
type ZaentrumList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Zaentrum `json:"items"`
}

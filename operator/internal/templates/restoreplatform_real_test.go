package templates

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// This file runs the platform as the chart renders it, on Docker, for
// TestRC13AgainstARealProvider: every Deployment's containers from their own
// images, with their environment, volumes and readiness probes, and in front
// of them an nginx that is what a cluster's Services and ingress controller
// are, made from the rendered Services and Ingress. Against it runs the
// platform's self-check, the chart's verification Job.

// routerImage serves as the cluster's Services and ingress controller.
const routerImage = "nginx:1.27-alpine"

// helperImage fills and opens volumes; the chart's own Jobs use it too.
const helperImage = "postgres:16-alpine"

// service is where a rendered Service sends what arrives at it: the port it
// listens on, and its Deployment's port.
type service struct {
	name         string
	port, target int
}

// alias is the name the Service's pod has on the network: the Service's own
// where the pod listens on the Service's port, else another, with the router
// under the Service's name.
func (s service) alias() string {
	if s.port == s.target {
		return s.name
	}
	return s.name + "-pod"
}

func typed(t *testing.T, u *unstructured.Unstructured, into any) {
	t.Helper()
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, into))
}

// containerPort is the port a probe or a Service names in c.
func containerPort(t *testing.T, c corev1.Container, p intstr.IntOrString) int {
	t.Helper()
	if p.Type == intstr.Int {
		return p.IntValue()
	}
	for _, cp := range c.Ports {
		if cp.Name == p.StrVal {
			return int(cp.ContainerPort)
		}
	}
	require.Fail(t, "no port", "%s has no port %s", c.Name, p.StrVal)
	return 0
}

// services are the rendered Services, each with the Deployment of its name.
func services(t *testing.T, objs []*unstructured.Unstructured) map[string]service {
	t.Helper()
	out := map[string]service{}
	for _, o := range objs {
		if o.GetKind() != "Service" {
			continue
		}
		var svc corev1.Service
		typed(t, o, &svc)
		c := typedDeployment(t, objs, svc.Name).Spec.Template.Spec.Containers[0]
		require.NotEmpty(t, svc.Spec.Ports, svc.Name)
		out[svc.Name] = service{svc.Name, int(svc.Spec.Ports[0].Port), containerPort(t, c, svc.Spec.Ports[0].TargetPort)}
	}
	return out
}

// routerConfig is the router's nginx configuration and the names it answers to
// on the network: a server for every Service whose pod listens elsewhere, and
// the Ingress, path by path, as its Prefix paths match.
func routerConfig(t *testing.T, objs []*unstructured.Unstructured) (string, []string) {
	t.Helper()
	all := services(t, objs)
	var names []string
	for name, s := range all {
		if s.alias() != name {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	var b strings.Builder
	// Upstreams are variables, resolved as a request arrives: the router is up
	// before any pod is.
	b.WriteString(`resolver 127.0.0.11 valid=2s ipv6=off;
proxy_http_version 1.1;
proxy_buffer_size 32k;
proxy_buffers 8 32k;
large_client_header_buffers 4 32k;
proxy_set_header Host $http_host;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Forwarded-Proto $scheme;
proxy_set_header X-Forwarded-Host $http_host;
`)
	to := func(s service) string {
		return fmt.Sprintf("{ set $up %s:%d; proxy_pass http://$up; }\n", s.alias(), s.target)
	}
	for _, name := range names {
		fmt.Fprintf(&b, "server {\n listen %d;\n server_name %s;\n location / %s}\n", all[name].port, name, to(all[name]))
	}

	u := find(t, objs, "Ingress", "zaentrum")
	require.NotNil(t, u, "the render has no Ingress")
	var ing networkingv1.Ingress
	typed(t, u, &ing)
	require.Len(t, ing.Spec.Rules, 1)
	fmt.Fprintf(&b, "server {\n listen 80 default_server;\n server_name %s;\n", ing.Spec.Rules[0].Host)
	for _, p := range ing.Spec.Rules[0].HTTP.Paths {
		require.Equal(t, networkingv1.PathTypePrefix, *p.PathType, p.Path)
		s, ok := all[p.Backend.Service.Name]
		require.True(t, ok, "the Ingress names a Service the render lacks: %s", p.Backend.Service.Name)
		if p.Path == "/" {
			fmt.Fprintf(&b, " location / %s", to(s))
			continue
		}
		fmt.Fprintf(&b, " location = %s %s location %s/ %s", p.Path, to(s), p.Path, to(s))
	}
	b.WriteString("}\n")
	return b.String(), names
}

// route starts the install's router and renders the install with the router's
// address as the one its pods are told for the platform's host name
// (spec.network.issuerHostAliasIP).
func (i *realInstall) route() {
	i.t.Helper()
	conf, names := routerConfig(i.t, renderCR(i.t, base("zaentrum")))
	dir := i.dir(map[string]string{"platform.conf": conf})
	args := []string{"run", "-d", "--name", i.name + "-router", "--network", i.name}
	for _, name := range names {
		args = append(args, "--network-alias", name)
	}
	mustDocker(i.t, append(args, "-v", dir+":/etc/nginx/conf.d:ro", routerImage)...)
	i.t.Cleanup(func() { docker(nil, "", "rm", "-f", "-v", i.name+"-router") })
	z := base("zaentrum")
	z.Spec.Network.IssuerHostAliasIP = mustDocker(i.t, "inspect", "-f",
		"{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", i.name+"-router")
	i.objs = renderCR(i.t, z)
}

// dir is a new directory holding files, by their path in it, readable to any
// user.
func (i *realInstall) dir(files map[string]string) string {
	i.t.Helper()
	dir := i.t.TempDir()
	require.NoError(i.t, os.Chmod(dir, 0o755))
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(i.t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(i.t, os.WriteFile(path, []byte(content), 0o644))
	}
	return dir
}

// volume makes an empty volume any user may write to.
func volume(t *testing.T, name string) string {
	t.Helper()
	mustDocker(t, "volume", "create", name)
	t.Cleanup(func() { docker(nil, "", "volume", "rm", name) })
	mustDocker(t, "run", "--rm", "-v", name+":/v:nocopy", helperImage, "chmod", "0777", "/v")
	return name
}

// volumes is what each volume of a Deployment's pod is mounted from: a
// ConfigMap's or a Secret's files, the claim's volume, or an empty one.
func (i *realInstall) volumes(of string, pod corev1.PodSpec) map[string]string {
	i.t.Helper()
	out := map[string]string{}
	for _, v := range pod.Volumes {
		switch {
		case v.ConfigMap != nil:
			cm := find(i.t, i.objs, "ConfigMap", v.ConfigMap.Name)
			require.NotNil(i.t, cm, v.ConfigMap.Name)
			data, _, err := unstructured.NestedStringMap(cm.Object, "data")
			require.NoError(i.t, err)
			out[v.Name] = i.dir(data)
		case v.Secret != nil:
			data, ok := i.secrets[v.Secret.SecretName]
			require.True(i.t, ok || v.Secret.Optional != nil && *v.Secret.Optional, "no Secret %s", v.Secret.SecretName)
			out[v.Name] = i.dir(data)
		case v.PersistentVolumeClaim != nil:
			claim, ok := i.claims[v.PersistentVolumeClaim.ClaimName]
			require.True(i.t, ok, "no claim %s", v.PersistentVolumeClaim.ClaimName)
			out[v.Name] = claim
		case v.EmptyDir != nil:
			out[v.Name] = volume(i.t, i.name+"-"+of+"-"+v.Name)
		default:
			require.Fail(i.t, "a volume of a kind the test does not know", "%s of %s", v.Name, of)
		}
	}
	return out
}

// podArgs is the docker run of one container of a Deployment's pod, up to the
// image, the image and its command, and the values of its environment.
func (i *realInstall) podArgs(pod corev1.PodSpec, c corev1.Container, vols map[string]string) (args, command, values []string) {
	i.t.Helper()
	var user, group *int64
	if sc := pod.SecurityContext; sc != nil {
		user, group = sc.RunAsUser, sc.FSGroup
	}
	if sc := c.SecurityContext; sc != nil {
		if sc.RunAsUser != nil {
			user = sc.RunAsUser
		}
		if sc.ReadOnlyRootFilesystem != nil && *sc.ReadOnlyRootFilesystem {
			args = append(args, "--read-only")
		}
		if sc.AllowPrivilegeEscalation != nil && !*sc.AllowPrivilegeEscalation {
			args = append(args, "--security-opt", "no-new-privileges")
		}
		if sc.Capabilities != nil {
			for _, drop := range sc.Capabilities.Drop {
				args = append(args, "--cap-drop", string(drop))
			}
		}
	}
	if user != nil {
		args = append(args, "--user", fmt.Sprint(*user))
	}
	if group != nil {
		args = append(args, "--group-add", fmt.Sprint(*group))
	}
	if limit := c.Resources.Limits.Memory().Value(); limit > 0 {
		args = append(args, "--memory", fmt.Sprint(limit), "--memory-swap", fmt.Sprint(limit))
	}
	for _, a := range pod.HostAliases {
		for _, host := range a.Hostnames {
			args = append(args, "--add-host", host+":"+a.IP)
		}
	}
	for _, m := range c.VolumeMounts {
		from, ok := vols[m.Name]
		require.True(i.t, ok, "%s mounts %s, which the pod lacks", c.Name, m.Name)
		// A volume holds nothing of the image it is mounted over, as in a pod.
		var opts []string
		if m.ReadOnly {
			opts = append(opts, "ro")
		}
		if !filepath.IsAbs(from) {
			opts = append(opts, "nocopy")
		}
		mount := from + ":" + m.MountPath
		if len(opts) > 0 {
			mount += ":" + strings.Join(opts, ",")
		}
		args = append(args, "-v", mount)
	}
	names, values := i.env(c)
	args = append(args, names...)
	command = append([]string{c.Image}, c.Args...)
	if len(c.Command) > 0 {
		args = append(args, "--entrypoint", c.Command[0])
		command = append(append([]string{c.Image}, c.Command[1:]...), c.Args...)
	}
	return args, command, values
}

// start runs a Deployment's pod: its init containers to their end, one after
// the other, then its container, which is started again where it fails, as the
// kubelet would.
func (i *realInstall) start(name string) {
	i.t.Helper()
	pod := typedDeployment(i.t, i.objs, name).Spec.Template.Spec
	require.Len(i.t, pod.Containers, 1, name)
	vols := i.volumes(name, pod)
	for _, c := range pod.InitContainers {
		args, command, values := i.podArgs(pod, c, vols)
		args = append([]string{"run", "--rm", "--name", i.name + "-" + name + "-" + c.Name, "--network", i.name}, args...)
		out, code := docker(values, "", append(args, command...)...)
		require.Zero(i.t, code, "%s of %s: %s", c.Name, name, out)
	}
	alias := name
	if s, ok := services(i.t, i.objs)[name]; ok {
		alias = s.alias()
	}
	args, command, values := i.podArgs(pod, pod.Containers[0], vols)
	container := i.name + "-" + name
	args = append([]string{"run", "-d", "--name", container, "--network", i.name, "--network-alias", alias,
		"--restart", "on-failure"}, args...)
	out, code := docker(values, "", append(args, command...)...)
	require.Zero(i.t, code, "%s: %s", name, out)
	// latest is another image another day: the log says which one ran.
	for _, c := range append(append([]corev1.Container{}, pod.InitContainers...), pod.Containers...) {
		if strings.HasSuffix(c.Image, ":latest") {
			i.t.Logf("%s of %s runs %s: %s", c.Name, name, c.Image,
				mustDocker(i.t, "image", "inspect", "-f", `{{join .RepoDigests " "}}`, c.Image))
		}
	}
	i.t.Cleanup(func() { docker(nil, "", "rm", "-f", "-v", container) })
	// Cleanups run last first: this one reads the log before the one above
	// takes the container away.
	i.t.Cleanup(func() {
		if i.t.Failed() {
			log, _ := docker(nil, "", "logs", "--tail", "40", container)
			i.t.Logf("the last lines of %s:\n%s", container, log)
		}
	})
}

// ready waits until a Deployment's readiness probe passes, asked from the
// router.
func (i *realInstall) ready(name string) {
	i.t.Helper()
	c := typedDeployment(i.t, i.objs, name).Spec.Template.Spec.Containers[0]
	probe := c.ReadinessProbe
	require.NotNil(i.t, probe, "%s has no readiness probe", name)
	host := name
	if s, ok := services(i.t, i.objs)[name]; ok {
		host = s.alias()
	}
	var ask []string
	switch {
	case probe.HTTPGet != nil:
		ask = []string{"curl", "-fsS", "-o", "/dev/null", "--max-time", "5",
			fmt.Sprintf("http://%s:%d%s", host, containerPort(i.t, c, probe.HTTPGet.Port), probe.HTTPGet.Path)}
	case probe.TCPSocket != nil:
		ask = []string{"nc", "-z", "-w", "5", host, fmt.Sprint(containerPort(i.t, c, probe.TCPSocket.Port))}
	default:
		require.Fail(i.t, "a probe of a kind the test does not know", name)
	}
	i.eventually(4*time.Minute, "the "+name, func() bool {
		_, code := docker(nil, "", append([]string{"exec", i.name + "-router"}, ask...)...)
		return code == 0
	})
}

// platform starts every Deployment of the install but the Postgres, which runs
// already, and waits until each is ready.
func (i *realInstall) platform() {
	i.t.Helper()
	started := time.Now()
	i.start("valkey")
	i.start("kafka")
	i.keycloak()
	var rest []string
	for _, o := range i.objs {
		switch name := o.GetName(); {
		case o.GetKind() != "Deployment":
		case name == "postgres" || name == "valkey" || name == "kafka" || name == "keycloak":
		default:
			var d appsv1.Deployment
			typed(i.t, o, &d)
			if d.Spec.Replicas == nil || *d.Spec.Replicas > 0 {
				rest = append(rest, name)
			}
		}
	}
	for _, name := range rest {
		i.start(name)
	}
	for _, name := range append([]string{"valkey", "kafka"}, rest...) {
		i.ready(name)
	}
	// chino-stream asks katalog-api for the packaged titles as it starts, and
	// keeps the answer: started again now, it asks a katalog-api that is ready.
	if slices.Contains(rest, "chino-stream") {
		mustDocker(i.t, "restart", i.name+"-chino-stream")
		i.ready("chino-stream")
	}
	i.t.Logf("%s: the platform is ready after %s: keycloak, valkey, kafka, %s", i.name, time.Since(started).Round(time.Second), strings.Join(rest, ", "))
}

// stop takes the platform's containers away, the Postgres's aside.
func (i *realInstall) stop() {
	i.t.Helper()
	i.stopKeycloak()
	for _, o := range i.objs {
		if o.GetKind() == "Deployment" && o.GetName() != "postgres" && o.GetName() != "keycloak" {
			mustDocker(i.t, "rm", "-f", "-v", i.name+"-"+o.GetName())
		}
	}
}

// A title, its one credit, its poster, the credited person's portrait and its
// package: what the self-check needs to find in the catalog for none of its
// checks to have nothing to look at. The rows and the package are written by
// the test, not made by a scan and the pipeline.
const (
	proofTitle   = "rc13-title"
	proofPackage = "packages/movies/rc/" + proofTitle
	// A PNG of one pixel.
	proofImage = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
)

// catalogOf writes the title into the install's catalog, and its package onto
// the library's volume.
func (i *realInstall) catalogOf() {
	i.t.Helper()
	image := fmt.Sprintf("decode('%s', 'base64')", proofImage)
	raw, err := base64.StdEncoding.DecodeString(proofImage)
	require.NoError(i.t, err)
	require.NotEmpty(i.t, raw)
	mustDocker(i.t, "exec", i.name+"-pg", "psql", "-U", i.secrets["zaentrum-db"]["user"], "-d", "katalog", "-v", "ON_ERROR_STOP=1",
		"-c", fmt.Sprintf(`
INSERT INTO com_nalet_katalog_items (id, type, title, sorttitle, year, rating, createdat, modifiedat)
	VALUES ('%[1]s', 'movie', 'A Proof', 'A Proof', 2020, 7.0, now(), now());
INSERT INTO com_nalet_katalog_people (id, name) VALUES ('rc13-person', 'Ada Example');
INSERT INTO com_nalet_katalog_itempeople (id, item_id, person_id, role) VALUES ('rc13-credit', '%[1]s', 'rc13-person', 'actor');
INSERT INTO com_nalet_katalog_itemartworkdata (id, item_id, kind, contenttype, bytes, fetchedat)
	VALUES ('rc13-poster', '%[1]s', 'poster', 'image/png', %[2]s, now());
INSERT INTO com_nalet_katalog_itemartwork (id, item_id, kind, url) VALUES ('rc13-art', '%[1]s', 'poster', 'extracted:keyframe');
INSERT INTO com_nalet_katalog_personartwork (id, person_id, kind, contenttype, bytes, sha256, isprimary)
	VALUES ('rc13-portrait', 'rc13-person', 'profile', 'image/png', %[2]s, encode(sha256(%[2]s), 'hex'), true);
INSERT INTO com_nalet_katalog_playbackassets (id, item_id, path, isprimary, kind)
	VALUES ('rc13-packaged', '%[1]s', '/var/lib/katalog/%[3]s/manifest.json', false, 'packaged');`, proofTitle, image, proofPackage))

	files := i.dir(map[string]string{
		proofPackage + "/manifest.json": `{"renditions":{"video":[{"id":"v0","codec":"avc1.64001e","width":640,"height":360}]}}`,
		proofPackage + "/.complete":     "",
		proofPackage + "/hls/master.m3u8": "#EXTM3U\n#EXT-X-VERSION:7\n" +
			"#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360,CODECS=\"avc1.64001e\"\nv0/playlist.m3u8\n",
	})
	mustDocker(i.t, "run", "--rm", "-v", files+":/src:ro", "-v", i.claims["media"]+":/library:nocopy", helperImage,
		"cp", "-R", "/src/.", "/library/")
}

// selfCheckSteps are the checks of `zae doctor --sign-in` that have something
// to check on this platform, each of which has to pass. It opens the portal and
// the apps of its account's launchpad: an account that is no administrator is
// offered chino alone, so the two apps that manage the catalog are not opened.
var selfCheckSteps = []string{
	"routes", "oidc issuer", "image registry", "capability discovery",
	"sign-in", "chino-api: config", "sign-in: issuer", "sign-in: authorization", "sign-in: login form",
	"sign-in: callback", "sign-in: token exchange", "sign-in: id token", "sign-in: access token",
	"portal: launchpad", "app /portal/", "app /chino/",
	"chino-api: items", "chino-api: item detail", "chino-api: poster", "chino-api: people search",
	"chino-api: person", "chino-api: portrait", "chino-api: playback",
	"katalog-manager: graphql",
}

// selfCheck is the platform's self-check as the operator runs it: the chart's
// verification Job, the account step and then `zae doctor` with a sign-in,
// whose report is read as the operator reads it. No check may fail, and none
// may be left out but those the test names.
func (i *realInstall) selfCheck() {
	i.t.Helper()
	code, message := i.verifyAccount()
	require.Zero(i.t, code, message)

	job := i.job(find(i.t, i.objs, "Job", VerifyJobName))
	code, message = i.run(job, VerifyCheckContainer)
	var report struct {
		Failed int `json:"failed"`
		Checks []struct {
			Name   string `json:"n"`
			Status string `json:"s"`
			Detail string `json:"d"`
		} `json:"checks"`
	}
	require.NoError(i.t, json.Unmarshal([]byte(message), &report), "the doctor's report: %q", message)
	passed := map[string]bool{}
	for _, c := range report.Checks {
		i.t.Logf("%s: self-check: %-5s %s %s", i.name, c.Status, c.Name, c.Detail)
		switch {
		case c.Status == "ok":
			passed[c.Name] = true
		// The install is reached over plain http: there is no certificate.
		case c.Status == "warn" && c.Name == "tls":
		// The self-check's account is no administrator.
		case c.Status == "skip" && strings.Contains(c.Detail, "admin only"):
		default:
			assert.Fail(i.t, "a check did not pass", "%s: %s %s", c.Name, c.Status, c.Detail)
		}
	}
	for _, step := range selfCheckSteps {
		assert.True(i.t, passed[step], "the step %q ran and passed", step)
	}
	assert.Zero(i.t, report.Failed)
	require.Zero(i.t, code, "zae doctor")
}

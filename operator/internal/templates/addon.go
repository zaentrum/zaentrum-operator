package templates

import (
	"fmt"
	"path"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"sigs.k8s.io/yaml"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// addonPlatformTemplate renders the reserved `zaentrum` values block addon
// charts read platform facts from. It is evaluated with the platform chart's
// own helpers and the same CR-derived values the platform renders with, so an
// addon sees exactly the issuer, brokers, topic prefix and claim the platform
// services are configured with — never a second derivation that can drift.
// publicURL is the origin people reach the platform at, rendered with the
// helper portal-api's PORTAL_PUBLIC_URL is, so an addon that checks a pass's
// issuer (its origin and /api/portal) derives it from that and guesses nothing
// from the OIDC issuer's scheme.
// The VPN is the addons' alone, no platform service is configured with it:
// vpn.proxy is spec.vpn.proxy as the CR has it ("" without a VPN), handed to
// this render only (AddonPlatformValues).
// media.storages are the library's further volumes, {name, claimName} each,
// beside the first one's claimName. Without one the key is not there: the
// values are those of before there were any, and so is their checksum, by which
// an addon's pods are started again.
const addonPlatformTemplate = `namespace: {{ .Release.Namespace | toJson }}
hostname: {{ .Values.global.hostname | toJson }}
issuer: {{ include "z.issuer" . | toJson }}
publicURL: {{ include "z.publicURL" . | toJson }}
issuerHostAliasIP: {{ .Values.network.issuerHostAliasIP | toJson }}
imagePullSecrets: {{ .Values.global.imagePullSecrets | toJson }}
partOf: {{ printf "%s-addons" (include "z.partOf" .) | toJson }}
events:
  brokers: {{ include "z.kafkaBrokers" . | toJson }}
  topicPrefix: {{ include "z.topicPrefix" . | toJson }}
  tlsSecret: {{ include "z.kafkaCertSecret" . | toJson }}
media:
  claimName: {{ include "z.mediaClaimName" . | toJson }}
{{- with include "z.libraryVolumes" . | fromJsonArray }}
  storages: {{ . | toJson }}
{{- end }}
vpn:
  proxy: {{ .Values.vpn.proxy | toJson }}
`

// partialsTemplateName is the template evalPartials renders.
const partialsTemplateName = "templates/zaentrum-partials.yaml"

// AddonPlatformValues returns the reserved `zaentrum` values block for addons
// installed next to the platform described by z (contract: addon charts, §1).
// volumes are the library's further volumes this platform mounts, not those its
// resource lists: a pod that names a claim it cannot mount never starts.
// Only the chart's partials are rendered, not the platform itself.
func AddonPlatformValues(z *zaentrumv1alpha1.Zaentrum, volumes ...zaentrumv1alpha1.LibraryVolume) (map[string]interface{}, error) {
	v := NewValues(z)
	v.LibraryVolumes = volumes
	chartVals := v.chartValues()
	chartVals["vpn"] = map[string]interface{}{"proxy": z.Spec.VPN.Proxy}
	return evalPartials(addonPlatformTemplate, chartVals, v.Namespace)
}

// PlatformClaims are the claims the platform keeps its own data on, each with
// what it holds, as the chart's z.platformClaims names them for these values.
func PlatformClaims(v Values) (map[string]string, error) {
	vals, err := evalPartials(`{{ include "z.platformClaims" . }}`, v.chartValues(), v.Namespace)
	if err != nil {
		return nil, err
	}
	claims := make(map[string]string, len(vals))
	for claim, holds := range vals {
		claims[claim] = fmt.Sprint(holds)
	}
	return claims, nil
}

// evalPartials renders body, a YAML mapping, with the chart's partials alone.
func evalPartials(body string, chartVals map[string]interface{}, namespace string) (map[string]interface{}, error) {
	chrt, err := loadChart()
	if err != nil {
		return nil, err
	}
	var tpls []*chart.File
	for _, f := range chrt.Templates {
		if strings.HasPrefix(path.Base(f.Name), "_") {
			tpls = append(tpls, f)
		}
	}
	chrt.Templates = append(tpls, &chart.File{Name: partialsTemplateName, Data: []byte(body)})

	relOpts := chartutil.ReleaseOptions{Name: "zaentrum", Namespace: namespace}
	renderVals, err := chartutil.ToRenderValues(chrt, chartVals, relOpts, nil)
	if err != nil {
		return nil, fmt.Errorf("build render values: %w", err)
	}
	rendered, err := engine.Render(chrt, renderVals)
	if err != nil {
		return nil, fmt.Errorf("render platform values: %w", err)
	}
	var result string
	for name, out := range rendered {
		if strings.HasSuffix(name, "/"+partialsTemplateName) {
			result = out
		}
	}
	vals := map[string]interface{}{}
	if err := yaml.Unmarshal([]byte(result), &vals); err != nil {
		return nil, fmt.Errorf("decode platform values: %w", err)
	}
	if len(vals) == 0 {
		return nil, fmt.Errorf("platform values rendered empty")
	}
	return vals, nil
}

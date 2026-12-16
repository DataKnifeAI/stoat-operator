package controller

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	stoatv1alpha1 "github.com/DataKnifeAI/stoat-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// rabbitConn is the [rabbit] block written into Revolt.toml.
type rabbitConn struct {
	Host     string
	Username string
	Password string
}

func defaultRabbitConn() rabbitConn {
	return rabbitConn{Host: svcRabbit, Username: rabbitUser, Password: rabbitPass}
}

// parseRabbitConn extracts host/user/pass from an amqp URI or bare hostname.
// Inline URI wins over embed defaults; missing userinfo keeps embed credentials.
func parseRabbitConn(raw string) rabbitConn {
	c := defaultRabbitConn()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return c
	}
	if !strings.Contains(raw, "://") {
		host := raw
		if i := strings.Index(host, "/"); i >= 0 {
			host = host[:i]
		}
		if i := strings.Index(host, ":"); i >= 0 {
			host = host[:i]
		}
		if host != "" {
			c.Host = host
		}
		return c
	}
	u, err := url.Parse(raw)
	if err != nil {
		return c
	}
	if host := u.Hostname(); host != "" {
		c.Host = host
	}
	if u.User != nil {
		if name := u.User.Username(); name != "" {
			c.Username = name
		}
		if pass, ok := u.User.Password(); ok && pass != "" {
			c.Password = pass
		}
	}
	return c
}

// resolveDependencyURI reads secretRef (preferred) or inline URI; otherwise fallback.
func (r *StoatReconciler) resolveDependencyURI(ctx context.Context, ns string, ref *stoatv1alpha1.ExternalDependencyRef, fallback string) (string, error) {
	if ref == nil {
		return fallback, nil
	}
	if ref.SecretRef != nil && strings.TrimSpace(ref.SecretRef.Name) != "" {
		key := ref.SecretRef.Key
		if key == "" {
			key = "uri"
		}
		sec := &corev1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Name: ref.SecretRef.Name, Namespace: ns}, sec); err != nil {
			return "", fmt.Errorf("dependency secret %q: %w", ref.SecretRef.Name, err)
		}
		val := strings.TrimSpace(string(sec.Data[key]))
		if val == "" {
			return "", fmt.Errorf("dependency secret %q missing key %q", ref.SecretRef.Name, key)
		}
		return val, nil
	}
	if strings.TrimSpace(ref.URI) != "" {
		return strings.TrimSpace(ref.URI), nil
	}
	return fallback, nil
}

func boolDefault(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func versionOrDefault(spec stoatv1alpha1.StoatSpec) string {
	if spec.Version != "" {
		return spec.Version
	}
	return defaultVersion
}

func publicURL(domain string) string {
	if domain == "" {
		return ""
	}
	return fmt.Sprintf("https://%s", domain)
}

func imageRef(override, repo, version string) string {
	if override != "" {
		return override
	}
	return fmt.Sprintf("%s:%s", repo, version)
}

func resolveImages(spec stoatv1alpha1.StoatSpec) map[string]string {
	v := versionOrDefault(spec)
	img := spec.Images
	web := imageRef(img.Web, defaultWebImage, defaultWebImageTag)
	return map[string]string{
		svcAPI:          imageRef(img.API, defaultAPIImage, v),
		svcEvents:       imageRef(img.Events, defaultEventsImage, v),
		svcAutumn:       imageRef(img.Autumn, defaultAutumnImage, v),
		svcJanuary:      imageRef(img.January, defaultJanuaryImage, v),
		svcGifbox:       imageRef(img.Gifbox, defaultGifboxImage, v),
		svcCrond:        imageRef(img.Crond, defaultCrondImage, v),
		svcPushd:        imageRef(img.Pushd, defaultPushdImage, v),
		svcVoiceIngress: imageRef(img.VoiceIngress, defaultVoiceIngressImage, v),
		svcWeb:          web,
		svcLiveKit:      imageRef(img.LiveKit, defaultLiveKitImage, defaultLiveKitImageTag),
		svcAdminPanel:   imageRef(img.AdminPanel, defaultAdminPanelImage, defaultAdminPanelTag),
	}
}

func adminEnabled(spec stoatv1alpha1.StoatSpec) bool {
	return spec.Admin != nil && boolDefault(spec.Admin.Enabled, false)
}

// replicaFor returns desired replicas for a component. Singleton workloads
// (crond, livekit, embedded deps) always stay at 1.
func replicaFor(spec stoatv1alpha1.StoatSpec, component string) int32 {
	switch component {
	case svcCrond, svcVoiceIngress, svcLiveKit, svcDatabase, svcRedis, svcRabbit, svcMinio, jobCreateBuckets:
		return 1
	}

	s := spec.Scaling
	if s == nil {
		return 1
	}
	pick := func(override *int32) int32 {
		if override != nil && *override > 0 {
			return *override
		}
		if s.Replicas != nil && *s.Replicas > 0 {
			return *s.Replicas
		}
		return 1
	}
	switch component {
	case svcAPI:
		return pick(s.API)
	case svcEvents:
		return pick(s.Events)
	case svcAutumn:
		return pick(s.Autumn)
	case svcJanuary:
		return pick(s.January)
	case svcGifbox:
		return pick(s.Gifbox)
	case svcWeb:
		return pick(s.Web)
	case svcCaddy:
		return pick(s.Caddy)
	case svcPushd:
		return pick(s.Pushd)
	case svcAdminPanel:
		return pick(s.AdminPanel)
	default:
		return pick(nil)
	}
}

func stoatLabels(name string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       appName,
		"app.kubernetes.io/instance":   name,
		"app.kubernetes.io/managed-by": "stoat-operator",
		"stoat.dataknife.ai/instance":  name,
	}
}

func componentLabels(instance, component string) map[string]string {
	labels := stoatLabels(instance)
	labels["app.kubernetes.io/component"] = component
	return labels
}

func storageSizeOrDefault(spec stoatv1alpha1.StoatSpec) resource.Quantity {
	size := defaultStorageSize
	if spec.Storage.Size != "" {
		size = spec.Storage.Size
	}
	q, err := resource.ParseQuantity(size)
	if err != nil {
		return resource.MustParse(defaultStorageSize)
	}
	return q
}

func pullPolicy(spec stoatv1alpha1.StoatSpec) corev1.PullPolicy {
	if spec.ImagePullPolicy == "" {
		return corev1.PullIfNotPresent
	}
	return spec.ImagePullPolicy
}

func secretNameFor(instance *stoatv1alpha1.Stoat) string {
	if instance.Spec.SecretsRef != "" {
		return instance.Spec.SecretsRef
	}
	return secretName
}

func int64Ptr(v int64) *int64 { return &v }

func boolPtr(v bool) *bool { return &v }

func tcpProbe(port int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			TCPSocket: &corev1.TCPSocketAction{
				Port: intstr.FromInt32(port),
			},
		},
		InitialDelaySeconds: 10,
		PeriodSeconds:       15,
		TimeoutSeconds:      5,
	}
}

func liveKitEnabled(spec stoatv1alpha1.StoatSpec) bool {
	return boolDefault(spec.LiveKit.Enabled, true)
}

func objectStorageExternal(spec stoatv1alpha1.StoatSpec) bool {
	os := spec.Dependencies.ObjectStorage
	return os != nil && strings.TrimSpace(os.Endpoint) != ""
}

func objectStorageBucket(spec stoatv1alpha1.StoatSpec) string {
	if spec.Dependencies.ObjectStorage != nil && spec.Dependencies.ObjectStorage.Bucket != "" {
		return spec.Dependencies.ObjectStorage.Bucket
	}
	return "revolt-uploads"
}

func objectStorageRegion(spec stoatv1alpha1.StoatSpec) string {
	if spec.Dependencies.ObjectStorage != nil && spec.Dependencies.ObjectStorage.Region != "" {
		return spec.Dependencies.ObjectStorage.Region
	}
	return "minio"
}

func objectStoragePathStyle(spec stoatv1alpha1.StoatSpec) bool {
	if spec.Dependencies.ObjectStorage != nil && spec.Dependencies.ObjectStorage.PathStyleBuckets != nil {
		return *spec.Dependencies.ObjectStorage.PathStyleBuckets
	}
	return true
}

func liveKitUseExternalIP(spec stoatv1alpha1.StoatSpec) bool {
	return boolDefault(spec.LiveKit.UseExternalIP, false)
}

func liveKitCoords(spec stoatv1alpha1.StoatSpec) (lat, lon float64) {
	if spec.LiveKit.Latitude != nil {
		lat = *spec.LiveKit.Latitude
	}
	if spec.LiveKit.Longitude != nil {
		lon = *spec.LiveKit.Longitude
	}
	return lat, lon
}

func liveKitPorts(spec stoatv1alpha1.StoatSpec) (rtc, udpStart, udpEnd int32) {
	rtc = defaultLiveKitRTCPort
	udpStart = defaultUDPPortStart
	udpEnd = defaultUDPPortEnd
	if spec.LiveKit.RTCPort != 0 {
		rtc = spec.LiveKit.RTCPort
	}
	if spec.LiveKit.UDPPortStart != 0 {
		udpStart = spec.LiveKit.UDPPortStart
	}
	if spec.LiveKit.UDPPortEnd != 0 {
		udpEnd = spec.LiveKit.UDPPortEnd
	}
	return rtc, udpStart, udpEnd
}

func ingressClass(spec stoatv1alpha1.StoatSpec) string {
	if spec.Ingress.ClassName != "" {
		return spec.Ingress.ClassName
	}
	return defaultIngressClass
}

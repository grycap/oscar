package types

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/grycap/oscar/v4/pkg/inferencemesh"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/dynamic"
)

const meshLabel = "oscar.upv.es/inference-mesh"

// InferenceMesh is an opt-in, two-site LLM completion router configuration.
// Sites describe service-specific TLS endpoints approved by the operator.
// Membership is always intersected with Service.Federation.Members.
type InferenceMesh struct {
	Model     string                       `json:"model"`
	Revision  string                       `json:"revision"`
	Slots     int                          `json:"slots"`
	TLSSecret string                       `json:"tls_secret"`
	Sites     map[string]InferenceMeshSite `json:"sites"`
}

type InferenceMeshSite struct {
	URL string `json:"url"`
	DNS string `json:"dns"`
}

// LLMKEDAScaling delegates scaling to KServe's parent LLMInferenceService.
// The metric is a Prometheus expression returning one non-negative value.
type LLMKEDAScaling struct {
	ServerAddress string `json:"server_address"`
	Query         string `json:"query"`
	Threshold     string `json:"threshold"`
}

func (k *LLMKEDAScaling) validate() error {
	u, err := url.Parse(k.ServerAddress)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(k.Query) == "" {
		return fmt.Errorf("LLM KEDA requires a Prometheus server address and query")
	}
	n, err := strconv.ParseFloat(k.Threshold, 64)
	if err != nil || !(n > 0) || n > 1e15 {
		return fmt.Errorf("LLM KEDA threshold must be a finite positive number")
	}
	return nil
}

func applyLLMKEDAScaling(spec map[string]any, llm *KserveLLMInference) {
	if llm.KEDA == nil {
		return
	}
	delete(spec, "replicas")
	spec["scaling"] = map[string]any{
		"minReplicas": int64(llm.MinScale),
		"maxReplicas": int64(llm.MaxScale),
		"keda": map[string]any{
			"triggers": []any{
				map[string]any{
					"type": "prometheus",
					"metadata": map[string]any{
						"serverAddress": llm.KEDA.ServerAddress,
						"query":         llm.KEDA.Query,
						"threshold":     llm.KEDA.Threshold}}}}}
}

func meshHTTPRouteRules(s *Service, cfg *Config) []any {
	var rules []any
	for _, path := range []string{"/v1/completions", "/v1/chat/completions"} {
		match := path
		filters := []any{map[string]any{"type": "ExtensionRef", "extensionRef": map[string]any{"group": "traefik.io", "kind": "Middleware", "name": s.Name + "-mesh"}}}
		if !cfg.ExposedServicesUseSubdomainRoute {
			match = strings.TrimRight(getAPIPath(s.Name), "/") + path
			filters = append(filters, map[string]any{"type": "URLRewrite", "urlRewrite": map[string]any{"path": map[string]any{"type": "ReplaceFullPath", "replaceFullPath": path}}})
		}
		rules = append(rules,
			map[string]any{
				"matches": []any{
					map[string]any{
						"path": map[string]any{
							"type":  "Exact",
							"value": match}}},
				"filters": filters,
				"backendRefs": []any{
					map[string]any{
						"group":     "",
						"kind":      "Service",
						"name":      s.Name + "-mesh",
						"namespace": s.Namespace,
						"port":      8080}}})
	}
	return rules
}

func (s *Service) inferenceMesh() *InferenceMesh {
	if s == nil || s.ModelServing == nil || s.ModelServing.LLMInference() == nil {
		return nil
	}
	return s.ModelServing.LLMInference().Mesh
}

func (s *Service) HasInferenceMesh() bool { return s.inferenceMesh() != nil }

// ValidateInferenceMesh also runs on federation-only updates, before persistence.
func (s *Service) ValidateInferenceMesh(cfg *Config) error {
	m := s.inferenceMesh()
	if m == nil {
		return nil
	}
	if cfg == nil || !cfg.InferenceMeshEnable {
		return fmt.Errorf("inference mesh is disabled (INFERENCE_MESH_ENABLE)")
	}
	if cfg.ServerlessBackend != KnativeBackendName || !cfg.KserveEnable || cfg.ExposedServicesRouteKind != HTTPROUTE || strings.TrimSpace(cfg.InferenceMeshImage) == "" {
		return fmt.Errorf("inference mesh requires the Knative backend, KServe, HTTPRoute and INFERENCE_MESH_IMAGE")
	}
	authHost, err := url.Parse("https://" + strings.TrimSpace(cfg.IngressHost))
	if err != nil || authHost.Hostname() == "" || authHost.User != nil || authHost.Path != "" || authHost.RawQuery != "" || authHost.Fragment != "" {
		return fmt.Errorf("inference mesh requires a valid OSCAR HTTPS ingress host for bearer authorization")
	}
	if !s.ModelServing.LLMInference().SetAuth || s.ModelServing.LLMInference().MinScale < 1 {
		return fmt.Errorf("inference mesh requires set_auth: true and min_scale >= 1")
	}
	if len(s.Name) > 48 || s.ClusterID == "" || m.Model == "" || m.Revision == "" || m.TLSSecret == "" || m.Slots < 1 {
		return fmt.Errorf("inference mesh requires a service name <= 48 characters, cluster_id, model, revision, tls_secret and positive slots")
	}
	if s.Federation == nil || s.Federation.Topology != "mesh" || len(s.Federation.Members) > 1 {
		return fmt.Errorf("inference mesh currently supports mesh topology with at most one peer")
	}
	if _, ok := m.Sites[s.ClusterID]; !ok {
		return fmt.Errorf("inference mesh is missing the local site policy")
	}
	for id, site := range m.Sites {
		u, err := url.Parse(site.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || site.DNS == "" || u.Hostname() != site.DNS {
			return fmt.Errorf("invalid inference mesh TLS endpoint for site %q", id)
		}
	}
	for _, peer := range s.Federation.Members {
		if !strings.EqualFold(peer.Type, "oscar") || peer.ClusterID == s.ClusterID || peer.ServiceName == "" {
			return fmt.Errorf("invalid inference mesh peer")
		}
		if _, ok := s.Clusters[peer.ClusterID]; !ok {
			return fmt.Errorf("inference mesh peer cluster is not registered")
		}
		if _, ok := m.Sites[peer.ClusterID]; !ok {
			return fmt.Errorf("inference mesh peer has no approved TLS endpoint")
		}
	}
	return nil
}

var meshResources = []schema.GroupVersionResource{
	{Group: "apps", Version: "v1", Resource: "deployments"},
	{Version: "v1", Resource: "configmaps"},
	{Version: "v1", Resource: "services"},
	kserveTraefikMiddlewareGVR,
}

// ReconcileInferenceMesh is called by service CRUD and the manager's repair loop.
// TLS identities and external L4 exposure remain operator-provisioned.
func ReconcileInferenceMesh(s *Service, cfg *Config) error {
	client, err := getDynamicClient()
	if err != nil {
		return err
	}
	return reconcileInferenceMesh(context.Background(), client, s, cfg)
}

func reconcileInferenceMesh(ctx context.Context, client dynamic.Interface, s *Service, cfg *Config) error {
	parent, err := client.Resource(llmInferenceServiceGVR).Namespace(s.Namespace).Get(ctx, buildKserveName(s.Name), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	owner := buildUnstructuredServiceOwnerRef(parent)
	enabled := cfg.InferenceMeshEnable && s.HasInferenceMesh()
	name := s.Name + "-mesh"
	if enabled {
		if err := s.ValidateInferenceMesh(cfg); err != nil {
			return err
		}
		secret, err := client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace(s.Namespace).Get(ctx, s.inferenceMesh().TLSSecret, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("reading inference mesh identity: %w", err)
		}
		if secret.GetLabels()[meshLabel] != "true" {
			return fmt.Errorf("inference mesh identity must be operator-approved with %s=true", meshLabel)
		}
		for _, key := range []string{"tls.crt", "tls.key", "ca.crt"} {
			v, _, _ := unstructured.NestedString(secret.Object, "data", key)
			if v == "" {
				return fmt.Errorf("inference mesh identity is missing %s", key)
			}
		}
		objects, err := meshObjects(s, cfg, owner, secret.GetResourceVersion())
		if err != nil {
			return err
		}
		for _, obj := range objects {
			if err := applyMeshObject(ctx, client, obj); err != nil {
				return err
			}
		}
	}
	// Restore the ordinary model route before deleting the router on opt-out.
	route, err := normalizeMeshObject(buildHTTPRouteSpec(s, owner, cfg))
	if err != nil {
		return err
	}
	routes := client.Resource(kserveHTTPRouteGVR).Namespace(s.Namespace)
	old, err := routes.Get(ctx, route.GetName(), metav1.GetOptions{})
	if err != nil {
		return err
	}
	if enabled || old.GetLabels()[meshLabel] == "true" {
		if !reflect.DeepEqual(old.Object["spec"], route.Object["spec"]) || old.GetLabels()[meshLabel] != route.GetLabels()[meshLabel] {
			old.Object["spec"] = route.Object["spec"]
			labels := old.GetLabels()
			if labels == nil {
				labels = map[string]string{}
			}
			delete(labels, meshLabel)
			if enabled {
				labels[meshLabel] = "true"
			}
			old.SetLabels(labels)
			if _, err := routes.Update(ctx, old, metav1.UpdateOptions{}); err != nil {
				return err
			}
		}
	}
	if !enabled {
		for _, gvr := range meshResources {
			names := []string{name}
			if gvr.Resource == "services" {
				names = append(names, name+"-workers")
			}
			for _, n := range names {
				r := client.Resource(gvr).Namespace(s.Namespace)
				obj, err := r.Get(ctx, n, metav1.GetOptions{})
				if apierrors.IsNotFound(err) {
					continue
				}
				if err != nil {
					return err
				}
				if obj.GetLabels()[meshLabel] != s.Name {
					continue
				}
				if err := r.Delete(ctx, n, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					return err
				}
			}
		}
	}
	return nil
}

func meshObjects(s *Service, cfg *Config, owner *KserveServiceOwner, identityVersion string) ([]*unstructured.Unstructured, error) {
	m := s.inferenceMesh()
	name := s.Name + "-mesh"
	c := inferencemesh.Config{Site: s.ClusterID, Model: m.Model, Revision: m.Revision, BackendModel: s.Name,
		WorkerHost: fmt.Sprintf("%s-workers.%s.svc.cluster.local", name, s.Namespace), WorkerPort: 8000, Slots: m.Slots,
		PublicAddr: ":8080", PeerAddr: ":8443", CertFile: "/mesh-identity/tls.crt", KeyFile: "/mesh-identity/tls.key", CAFile: "/mesh-identity/ca.crt",
		OscarAuthURL: fmt.Sprintf("https://%s/system/services/%s/auth", strings.TrimSpace(cfg.IngressHost), s.Name)}
	for _, peer := range s.Federation.Members {
		c.PeerURL = strings.TrimRight(m.Sites[peer.ClusterID].URL, "/")
		c.PeerDNS = m.Sites[peer.ClusterID].DNS
	}
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(append(data, []byte(identityVersion)...))
	labels := map[string]string{meshLabel: s.Name}
	meta := func(n string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: n, Namespace: s.Namespace, Labels: labels, OwnerReferences: getOwnerReference(owner)}
	}
	enabled, disabled := true, false
	uid := int64(1000)
	replicas := int32(1)
	container := corev1.Container{
		Name: "router", Image: cfg.InferenceMeshImage,
		Command: []string{"/home/app/oscar", "inference-mesh", "/mesh-config/config.json"},
		Ports:   []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}, {Name: "peer", ContainerPort: 8443}},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: &disabled, ReadOnlyRootFilesystem: &enabled,
			Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
		},
		ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt32(8080)}}},
		VolumeMounts:   []corev1.VolumeMount{{Name: "config", MountPath: "/mesh-config", ReadOnly: true}, {Name: "identity", MountPath: "/mesh-identity", ReadOnly: true}},
	}
	objects := []any{
		&corev1.ConfigMap{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}, ObjectMeta: meta(name), Data: map[string]string{"config.json": string(data)}},
		&corev1.Service{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}, ObjectMeta: meta(name + "-workers"),
			Spec: corev1.ServiceSpec{ClusterIP: corev1.ClusterIPNone, Selector: map[string]string{kserveKeyLabelApp: prefixLabelApp + s.Name}, Ports: []corev1.ServicePort{{Name: "model", Port: 8000, TargetPort: intstr.FromInt32(8000)}}},
		},
		&corev1.Service{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}, ObjectMeta: meta(name),
			Spec: corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: "http", Port: 8080, TargetPort: intstr.FromInt32(8080)}, {Name: "peer", Port: 8443, TargetPort: intstr.FromInt32(8443)}}},
		},
		&appsv1.Deployment{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}, ObjectMeta: meta(name),
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: labels}, Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"oscar.upv.es/mesh-config": fmt.Sprintf("%x", sum)}},
					Spec: corev1.PodSpec{
						AutomountServiceAccountToken: &disabled,
						SecurityContext:              &corev1.PodSecurityContext{RunAsNonRoot: &enabled, RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid},
						Containers:                   []corev1.Container{container},
						Volumes: []corev1.Volume{
							{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}},
							{Name: "identity", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: m.TLSSecret}}},
						},
					},
				},
			},
		},
	}
	mdw := buildTraefikOIDCMiddlewareSpec(s, owner, cfg)
	mdw.SetName(name)
	mdw.SetLabels(map[string]string{meshLabel: s.Name})
	unstructured.RemoveNestedField(mdw.Object, "spec", "forwardAuth", "authResponseHeaders")
	mdw, err = normalizeMeshObject(mdw)
	if err != nil {
		return nil, err
	}
	result := []*unstructured.Unstructured{mdw}
	for _, obj := range objects {
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		if err != nil {
			return nil, err
		}
		result = append(result, &unstructured.Unstructured{Object: raw})
	}
	return result, nil
}

func normalizeMeshObject(obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	b, err := json.Marshal(obj.Object)
	if err != nil {
		return nil, err
	}
	u := &unstructured.Unstructured{}
	err = u.UnmarshalJSON(b)
	return u, err
}

func applyMeshObject(ctx context.Context, client dynamic.Interface, obj *unstructured.Unstructured) error {
	var gvr schema.GroupVersionResource
	for _, candidate := range meshResources {
		if strings.EqualFold(strings.TrimSuffix(candidate.Resource, "s"), obj.GetKind()) {
			gvr = candidate
			break
		}
	}
	if obj.GetKind() == "ConfigMap" {
		gvr = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	}
	if gvr.Resource == "" {
		return fmt.Errorf("unsupported mesh resource %s", obj.GetKind())
	}
	r := client.Resource(gvr).Namespace(obj.GetNamespace())
	old, err := r.Get(ctx, obj.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = r.Create(ctx, obj, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if old.GetLabels()[meshLabel] != obj.GetLabels()[meshLabel] || !reflect.DeepEqual(old.GetOwnerReferences(), obj.GetOwnerReferences()) {
		return fmt.Errorf("refusing to adopt unmanaged mesh resource %s/%s", obj.GetKind(), obj.GetName())
	}
	if containsMeshDesired(old.Object["spec"], obj.Object["spec"]) && reflect.DeepEqual(old.Object["data"], obj.Object["data"]) {
		return nil
	}
	if obj.GetKind() == "Service" {
		for _, key := range []string{"clusterIP", "clusterIPs", "ipFamilies", "ipFamilyPolicy"} {
			if v, ok, _ := unstructured.NestedFieldCopy(old.Object, "spec", key); ok {
				_ = unstructured.SetNestedField(obj.Object, v, "spec", key)
			}
		}
	}
	obj.SetResourceVersion(old.GetResourceVersion())
	_, err = r.Update(ctx, obj, metav1.UpdateOptions{})
	return err
}

func containsMeshDesired(actual, desired any) bool {
	if dm, ok := desired.(map[string]any); ok {
		am, ok := actual.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range dm {
			if !containsMeshDesired(am[k], v) {
				return false
			}
		}
		return true
	}
	if ds, ok := desired.([]any); ok {
		as, ok := actual.([]any)
		if !ok || len(as) != len(ds) {
			return false
		}
		for i := range ds {
			if !containsMeshDesired(as[i], ds[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(actual, desired)
}

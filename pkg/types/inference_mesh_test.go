package types

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic/fake"
)

func meshFixture() (*Service, *Config) {
	s := &Service{
		Name:      "stories",
		Namespace: "tenant-a",
		ClusterID: "a",
		CPU:       "1",
		Memory:    "1Gi",
		Clusters: map[string]Cluster{
			"a": {},
			"b": {}},
		Federation: &Federation{
			Topology: "mesh",
			Members: ReplicaList{
				{
					Type:        "oscar",
					ClusterID:   "b",
					ServiceName: "stories-b"}}},
		ModelServing: &ModelServing{
			Spec: &KserveLLMInference{
				Source:   "hf://example/model",
				SetAuth:  true,
				MinScale: 1,
				MaxScale: 2,
				Mesh: &InferenceMesh{
					Model:     "stories",
					Revision:  "sha256:example",
					Slots:     1,
					TLSSecret: "stories-identity",
					Sites: map[string]InferenceMeshSite{
						"a": {
							URL: "https://a.example.org:8443",
							DNS: "a.example.org"},
						"b": {
							URL: "https://b.example.org:8443",
							DNS: "b.example.org"}}}}}}
	cfg := &Config{
		ServerlessBackend:         KnativeBackendName,
		KserveEnable:              true,
		InferenceMeshEnable:       true,
		InferenceMeshImage:        "example.org/oscar:mesh",
		IngressHost:               "oscar.example.org",
		ExposedServicesRouteKind:  HTTPROUTE,
		HTTPRouteGatewayName:      "traefik-gateway",
		HTTPRouteGatewayNamespace: "traefik",
		Name:                      "oscar",
		Namespace:                 "oscar",
		ServicePort:               8080}
	return s, cfg
}

func TestInferenceMeshValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Service, *Config)
	}{
		{"disabled", func(s *Service, c *Config) { c.InferenceMeshEnable = false }},
		{"unauthenticated", func(s *Service, c *Config) { s.ModelServing.LLMInference().SetAuth = false }},
		{"cold local pool", func(s *Service, c *Config) { s.ModelServing.LLMInference().MinScale = 0 }},
		{"unknown peer", func(s *Service, c *Config) { delete(s.Clusters, "b") }},
		{"unapproved endpoint", func(s *Service, c *Config) { delete(s.inferenceMesh().Sites, "b") }},
		{"plaintext endpoint", func(s *Service, c *Config) {
			s.inferenceMesh().Sites["b"] = InferenceMeshSite{URL: "http://b.example.org", DNS: "b.example.org"}
		}},
		{"multiple peers", func(s *Service, c *Config) {
			s.Federation.Members = append(s.Federation.Members, s.Federation.Members[0])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, c := meshFixture()
			if err := s.ValidateInferenceMesh(c); err != nil {
				t.Fatal(err)
			}
			tc.change(s, c)
			if s.ValidateInferenceMesh(c) == nil {
				t.Fatal("accepted invalid mesh")
			}
		})
	}
}

func TestInferenceMeshLifecycleAndRevocation(t *testing.T) {
	s, cfg := meshFixture()
	ctx := context.Background()
	parent := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "serving.kserve.io/v1alpha1",
			"kind":       "LLMInferenceService",
			"metadata": map[string]any{
				"name":      s.Name,
				"namespace": s.Namespace,
				"uid":       "parent-uid"}}}
	owner := buildUnstructuredServiceOwnerRef(parent)
	base := *cfg
	base.InferenceMeshEnable = false
	route, err := normalizeMeshObject(buildHTTPRouteSpec(s, owner, &base))
	if err != nil {
		t.Fatal(err)
	}
	secret := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Secret",
			"metadata": map[string]any{
				"name":            "stories-identity",
				"namespace":       s.Namespace,
				"resourceVersion": "1",
				"labels": map[string]any{
					meshLabel: "true"}},
			"data": map[string]any{
				"tls.crt": "TEST",
				"tls.key": "TEST",
				"ca.crt":  "TEST"}}}
	client := fake.NewSimpleDynamicClient(runtime.NewScheme(), parent, route, secret)
	if err := reconcileInferenceMesh(ctx, client, s, cfg); err != nil {
		t.Fatal(err)
	}
	current, err := client.Resource(kserveHTTPRouteGVR).Namespace(s.Namespace).Get(ctx, route.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rules, _, _ := unstructured.NestedSlice(current.Object, "spec", "rules")
	if len(rules) != 3 {
		t.Fatalf("want exact completions and fallback, got %d rules", len(rules))
	}
	if !reflect.DeepEqual(rules[2], route.Object["spec"].(map[string]any)["rules"].([]any)[0]) {
		t.Fatal("fallback changed")
	}
	// Identical repair passes must not churn resources or restart routers.
	client.ClearActions()
	if err := reconcileInferenceMesh(ctx, client, s, cfg); err != nil {
		t.Fatal(err)
	}
	for _, a := range client.Actions() {
		if a.GetVerb() == "update" || a.GetVerb() == "create" || a.GetVerb() == "delete" {
			t.Fatalf("non-idempotent repair: %s %s", a.GetVerb(), a.GetResource())
		}
	}
	// Federation-only revocation clears both outgoing and incoming peer access.
	s.Federation.Members = nil
	if err := reconcileInferenceMesh(ctx, client, s, cfg); err != nil {
		t.Fatal(err)
	}
	cm, err := client.Resource(meshResources[1]).Namespace(s.Namespace).Get(ctx, "stories-mesh", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _, _ := unstructured.NestedString(cm.Object, "data", "config.json")
	var conf map[string]any
	if err := json.Unmarshal([]byte(raw), &conf); err != nil {
		t.Fatal(err)
	}
	if conf["PeerURL"] != "" || conf["PeerDNS"] != "" {
		t.Fatal("revoked peer is still configured")
	}
	// The operator's feature flag restores the ordinary route and removes resources.
	cfg.InferenceMeshEnable = false
	if err := reconcileInferenceMesh(ctx, client, s, cfg); err != nil {
		t.Fatal(err)
	}
	current, err = client.Resource(kserveHTTPRouteGVR).Namespace(s.Namespace).Get(ctx, route.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(current.Object["spec"], route.Object["spec"]) {
		t.Fatal("ordinary route was not restored")
	}
	if _, err = client.Resource(meshResources[0]).Namespace(s.Namespace).Get(ctx, "stories-mesh", metav1.GetOptions{}); err == nil {
		t.Fatal("disabled router still exists")
	}
}

func TestLLMKEDACreateUpdateAndOptOut(t *testing.T) {
	s, c := meshFixture()
	llm := s.ModelServing.LLMInference()
	llm.KEDA = &LLMKEDAScaling{ServerAddress: "http://prometheus.monitoring.svc:9090", Query: "sum(vllm:num_requests_waiting)", Threshold: "1"}
	if err := llm.validate(); err != nil {
		t.Fatal(err)
	}
	obj, err := newKserveLLMInferenceServiceSpec(s, nil, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := obj.Object["spec"].(map[string]any)["replicas"]; ok {
		t.Fatal("static replicas must not compete with KEDA")
	}
	llm.MaxScale = 4
	obj, err = updateKserveLLMInferenceServiceSpec(s, obj)
	if err != nil {
		t.Fatal(err)
	}
	max, _, _ := unstructured.NestedInt64(obj.Object, "spec", "scaling", "maxReplicas")
	if max != 4 {
		t.Fatalf("max replicas=%d", max)
	}
	llm.KEDA = nil
	obj, err = updateKserveLLMInferenceServiceSpec(s, obj)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := obj.Object["spec"].(map[string]any)["scaling"]; ok {
		t.Fatal("scaling remained after opt-out")
	}
	if obj.Object["spec"].(map[string]any)["replicas"] != int32(1) {
		t.Fatal("fixed replicas not restored")
	}
}

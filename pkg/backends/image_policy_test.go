package backends

import (
	"errors"
	"strings"
	"testing"

	"github.com/grycap/oscar/v4/pkg/types"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestCheckAdditionalConfigImageRepositories(t *testing.T) {
	cfg := &types.Config{Namespace: "oscar", AdditionalConfigPath: "config.yaml"}
	tests := []struct {
		name    string
		policy  string
		image   string
		allowed bool
	}{
		{"owner image without tag", `["ghcr.io/grycap"]`, "ghcr.io/grycap/imagemagick", true},
		{"owner image with tag", `["ghcr.io/grycap"]`, "ghcr.io/grycap/imagemagick:latest", true},
		{"owner image with digest", `["ghcr.io/grycap"]`, "ghcr.io/grycap/imagemagick@sha256:" + strings.Repeat("a", 64), true},
		{"different owner", `["ghcr.io/grycap"]`, "ghcr.io/grycap-malicious/payload:latest", false},
		{"embedded path on foreign registry", `["ghcr.io/grycap"]`, "evil.example/ghcr.io/grycap/payload:latest", false},
		{"different registry", `["ghcr.io/grycap"]`, "evil.example/grycap/payload", false},
		{"docker hub", `["ghcr.io/grycap"]`, "bgeedb/bgee_r", false},
		{"multiple allowed owners", `["ghcr.io/grycap","registry.example.org/team"]`, "registry.example.org/team/app:1", true},
		{"specific repository", `["ghcr.io/grycap/imagemagick"]`, "ghcr.io/grycap/imagemagick:latest", true},
		{"specific repository does not match suffix", `["ghcr.io/grycap/imagemagick"]`, "ghcr.io/grycap/imagemagick-other:latest", false},
		{"specific repository allows descendants", `["ghcr.io/grycap"]`, "ghcr.io/grycap/team/app:latest", true},
		{"empty policy is unrestricted", `[]`, "bgeedb/bgee_r", true},
		{"malformed image cannot pass", `["ghcr.io/grycap"]`, "ghcr.io/grycap/BadImage", false},
		{"unqualified entry defaults to docker hub library image", `["grycap"]`, "ghcr.io/grycap/imagemagick", false},
		{"empty configured repository is skipped", `[""]`, "ghcr.io/grycap/imagemagick", true},
		{"invalid entry after matching entry does not block", `["ghcr.io/grycap",""]`, "ghcr.io/grycap/imagemagick", true},
		{"mixed allowlist allows image matching a valid entry", `["ghcr.io/grycap","test/test","test"]`, "ghcr.io/grycap/imagemagick:latest", true},
		{"mixed allowlist rejects image not in valid entries", `["ghcr.io/grycap","test/test","test"]`, "evil.example/payload:latest", false},
		{"unqualified entries restrict images to docker hub", `["test/test","grycap",""]`, "evil.example/payload:latest", false},
		{"invalid policy JSON", `["ghcr.io/grycap"`, "ghcr.io/grycap/imagemagick", false},
		{"null policy is not an empty allowlist", `null`, "ghcr.io/grycap/imagemagick", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(&v1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: cfg.AdditionalConfigPath, Namespace: cfg.Namespace},
				Data:       map[string]string{types.AIR: tt.policy},
			})
			// Service ConfigMap arguments differ from the additional policy ConfigMap.
			err := checkAdditionalConfig(ConfigMapNameOSCAR, "oscar-svc", types.Service{Image: tt.image}, cfg, client)
			if (err == nil) != tt.allowed {
				t.Fatalf("image %q with policy %s: got error %v, want allowed=%v", tt.image, tt.policy, err, tt.allowed)
			}
		})
	}
}

func TestCheckAdditionalConfigReadErrors(t *testing.T) {
	cfg := &types.Config{Namespace: "oscar", AdditionalConfigPath: "config.yaml"}
	client := fake.NewSimpleClientset()
	// No ConfigMap means that the optional policy has not been configured.
	if err := checkAdditionalConfig(ConfigMapNameOSCAR, "oscar-svc", types.Service{Image: "any/image"}, cfg, client); err != nil {
		t.Fatalf("absent policy should not restrict images: %v", err)
	}

	client.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("API temporarily unavailable")
	})
	if err := checkAdditionalConfig(ConfigMapNameOSCAR, "oscar-svc", types.Service{Image: "any/image"}, cfg, client); err == nil {
		t.Fatal("ConfigMap read failure must not disable image policy")
	}
}

// TestCheckAdditionalConfigAI4EOSCAllowlist covers the allowlist entries
// reported in the ai4eosc cluster: all of them must be accepted and must
// match FDL images that omit the docker.io registry in the image field.
func TestCheckAdditionalConfigAI4EOSCAllowlist(t *testing.T) {
	cfg := &types.Config{Namespace: "oscar", AdditionalConfigPath: "config.yaml"}
	tests := []struct {
		name    string
		policy  string
		image   string
		allowed bool
	}{
		{"ghcr owner entry", `["ghcr.io/grycap"]`, "ghcr.io/grycap/open-webui/app:1.0", true},
		{"quay owner entry", `["quay.io/docling-project"]`, "quay.io/docling-project/parse:latest", true},
		{"docker.io owner entry matches explicit registry image", `["docker.io/ai4oshub"]`, "docker.io/ai4oshub/model:1", true},
		{"docker.io owner entry matches implicit registry image", `["docker.io/ai4oshub"]`, "ai4oshub/model:1", true},
		{"docker.io owner entry does not match same-prefix repository", `["docker.io/ai4oshub"]`, "docker.io/ai4oshubextra/image:1", false},
		{"hub library image entry matches unqualified image", `["docker.io/library/ubuntu"]`, "ubuntu:22.04", true},
		{"hub library image entry matches explicit registry image", `["docker.io/library/ubuntu"]`, "docker.io/library/ubuntu:22.04", true},
		{"tag on allowlist entry is ignored", `["linuxserver/code-server:4.146.0"]`, "linuxserver/code-server:4.146.0", true},
		{"tag on allowlist entry matches other tags of the repository", `["linuxserver/code-server:4.146.0"]`, "linuxserver/code-server:1.0", true},
		{"ghcr owner entry from report", `["ghcr.io/open-webui"]`, "ghcr.io/open-webui/open-webui:0.3.5", true},
		{"docker.io owner entry allows descendant images", `["docker.io/bgeedb"]`, "docker.io/bgeedb/bgee_r:latest", true},
		{"docker.io owner entry allows unqualified image", `["docker.io/bgeedb"]`, "bgeedb/bgee_r:latest", true},
		{"docker.io owner entry does not allow unrelated repository", `["docker.io/bgeedb"]`, "docker.io/bgeedbad/image:1", false},
		{"full ai4eosc allowlist allows ubuntu image without registry", `["ghcr.io/grycap","quay.io/docling-project","docker.io/ai4oshub","ai4oshub/","docker.io/library/ubuntu","linuxserver/code-server:4.146.0","ghcr.io/open-webui","docker.io/bgeedb"]`, "ubuntu:22.04", true},
		{"full ai4eosc allowlist allows hub owner image without registry", `["ghcr.io/grycap","quay.io/docling-project","docker.io/ai4oshub","ai4oshub/","docker.io/library/ubuntu","linuxserver/code-server:4.146.0","ghcr.io/open-webui","docker.io/bgeedb"]`, "ai4oshub/model:1", true},
		{"full ai4eosc allowlist rejects image outside the list", `["ghcr.io/grycap","quay.io/docling-project","docker.io/ai4oshub","ai4oshub/","docker.io/library/ubuntu","linuxserver/code-server:4.146.0","ghcr.io/open-webui","docker.io/bgeedb"]`, "evil.example/payload:1", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(&v1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: cfg.AdditionalConfigPath, Namespace: cfg.Namespace},
				Data:       map[string]string{types.AIR: tt.policy},
			})
			err := checkAdditionalConfig(ConfigMapNameOSCAR, "oscar-svc", types.Service{Image: tt.image}, cfg, client)
			if (err == nil) != tt.allowed {
				t.Fatalf("image %q with policy %s: got error %v, want allowed=%v", tt.image, tt.policy, err, tt.allowed)
			}
		})
	}
}

func TestCheckAdditionalConfigModelServingImages(t *testing.T) {
	cfg := &types.Config{Namespace: "oscar", AdditionalConfigPath: "config.yaml"}
	tests := []struct {
		name    string
		policy  string
		service types.Service
		wantErr bool
	}{
		{
			name:   "inference runtime image",
			policy: `["ghcr.io/grycap"]`,
			service: types.Service{
				Image: "evil.example/service:latest",
				ModelServing: &types.ModelServing{Spec: &types.KserveInference{
					Source:       "oci://evil.example/model:1",
					RuntimeImage: "ghcr.io/grycap/runtime:latest",
				}},
			},
		},
		{
			name:   "inference OCI source",
			policy: `["ghcr.io/grycap"]`,
			service: types.Service{
				ModelServing: &types.ModelServing{Spec: &types.KserveInference{
					Source: "oci://ghcr.io/grycap/model:1",
				}},
			},
		},
		{
			name:   "LLM runtime image",
			policy: `["ghcr.io/grycap"]`,
			service: types.Service{
				ModelServing: &types.ModelServing{Spec: &types.KserveLLMInference{
					Source:       "oci://evil.example/model:1",
					RuntimeImage: "ghcr.io/grycap/llm-runtime:latest",
				}},
			},
		},
		{
			name:   "rejects model serving images outside policy",
			policy: `["ghcr.io/grycap"]`,
			service: types.Service{
				ModelServing: &types.ModelServing{Spec: &types.KserveLLMInference{
					Source:       "oci://evil.example/model:1",
					RuntimeImage: "evil.example/llm-runtime:latest",
				}},
			},
			wantErr: true,
		},
		{
			name:   "invalid model serving image",
			policy: `["ghcr.io/grycap"]`,
			service: types.Service{
				ModelServing: &types.ModelServing{Spec: &types.KserveInference{
					Source:       "oci://evil.example/model:1",
					RuntimeImage: "ghcr.io/grycap/BadImage",
				}},
			},
			wantErr: true,
		},
		{
			name:   "rejects non-OCI model source",
			policy: `["ghcr.io/grycap"]`,
			service: types.Service{
				ModelServing: &types.ModelServing{Spec: &types.KserveLLMInference{
					Source: "hf://org/model",
				}},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(&v1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: cfg.AdditionalConfigPath, Namespace: cfg.Namespace},
				Data:       map[string]string{types.AIR: tt.policy},
			})
			err := checkAdditionalConfig(ConfigMapNameOSCAR, "oscar-svc", tt.service, cfg, client)
			if (err != nil) != tt.wantErr {
				t.Fatalf("got error %v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

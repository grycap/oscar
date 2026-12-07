/*
Copyright (C) GRyCAP - I3M - UPV

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package types

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/barkimedes/go-deepcopy"
	v1 "k8s.io/api/core/v1"
)

func envVarsToMap(envVars []v1.EnvVar) map[string]string {
	values := make(map[string]string, len(envVars))
	for _, envVar := range envVars {
		values[envVar.Name] = envVar.Value
	}
	return values
}

var (
	testService Service = Service{
		Name:      "testname",
		ClusterID: "testcluster",
		Image:     "testimage",
		Memory:    "1Gi",
		CPU:       "1.0",
		Federation: &Federation{
			GroupID:              "testgroup",
			Topology:             "star",
			Delegation:           "",
			ReschedulerThreshold: 0,
			Members: []Replica{
				{
					Type:        "oscar",
					ClusterID:   "test",
					ServiceName: "testreplicaname",
					Headers: map[string]string{
						"Authorization": "Bearer testtoken",
					},
				},
			},
		},
		ImagePullSecrets: []string{"testcred1", "testcred2"},
		Script:           "testscript",
		Environment: struct {
			Vars    map[string]string `json:"variables"`
			Secrets map[string]string `json:"secrets"`
		}{
			Vars: map[string]string{
				"TEST_VAR": "testvalue",
			},
			Secrets: map[string]string{
				"TEST_SECRET": "testsecret",
			},
		},
		Annotations: map[string]string{
			"testannotation": "testannotationvalue",
		},
		Labels: map[string]string{
			"testlabel": "testlabelvalue",
		},
		StorageProviders: &StorageProviders{
			MinIO: map[string]*MinIOProvider{
				DefaultProvider: {
					Endpoint:  "http://test.minio.endpoint",
					Verify:    true,
					AccessKey: "testaccesskey",
					SecretKey: "testsecretkey",
					Region:    "testregion",
				},
			},
		},
		Clusters: map[string]Cluster{
			"test": {
				Endpoint:     "https://test.oscar.endpoint",
				AuthUser:     "testuser",
				AuthPassword: "testpass",
				SSLVerify:    true,
			},
		},
	}

	testConfig Config = Config{}
)

func TestCreateResources(t *testing.T) {
	// Deep copy the testService
	copy, err := deepcopy.Anything(testService)
	if err != nil {
		t.Errorf("unable to deep copy the testService: %v", err)
	}
	svc := copy.(Service)

	scenarios := []struct {
		name        string
		cpu         string
		memory      string
		returnError bool
	}{
		{
			"valid",
			"1Gi",
			"1.0",
			false,
		},
		{
			"invalid memory",
			"1g",
			"1.0",
			true,
		},
		{
			"invalid cpu",
			"1Gi",
			"1cpu",
			true,
		},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			svc.Memory = s.memory
			svc.CPU = s.cpu

			_, err := CreateResources(&svc)

			if s.returnError {
				if err == nil {
					t.Error("expected error, got nil")
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestGetMinIOWebhookARN(t *testing.T) {
	arn := testService.GetMinIOWebhookARN()
	expectedARN := "arn:minio:sqs:testregion:testname:webhook"
	if arn != expectedARN {
		t.Errorf("invalid ARN. Expected: %s, got: %s", expectedARN, arn)
	}
}

func TestGetObjectStorageWebhookARN(t *testing.T) {
	tests := map[string]string{
		"":       "arn:minio:sqs:testregion:testname:webhook",
		"minio":  "arn:minio:sqs:testregion:testname:webhook",
		"rustfs": "arn:rustfs:sqs:testregion:testname:webhook",
		"RUSTFS": "arn:rustfs:sqs:testregion:testname:webhook",
	}
	for storageType, expected := range tests {
		if got := testService.GetObjectStorageWebhookARN(storageType); got != expected {
			t.Errorf("storage type %q: expected %q, got %q", storageType, expected, got)
		}
	}
}

func TestServiceValidateUpdate(t *testing.T) {
	validInference := func() *ModelServing {
		return &ModelServing{Spec: &KserveInference{
			ModelFormat: "onnx",
			Source:      "s3://model",
			APIVersion:  "v1",
		}}
	}
	validService := func() *Service {
		return &Service{
			Name:           "svc",
			CPU:            "0.2",
			Visibility:     PRIVATE,
			IsolationLevel: IsolationLevelService,
			Image:          "example/image",
		}
	}

	tests := []struct {
		name        string
		newService  func() *Service
		oldService  func() *Service
		wantErrText string
	}{
		{
			name: "service name cannot change",
			newService: func() *Service {
				service := validService()
				service.Name = "changed"
				return service
			},
			oldService:  validService,
			wantErrText: "service name cannot be changed",
		},
		{
			name: "invalid new service",
			newService: func() *Service {
				service := validService()
				service.Image = ""
				return service
			},
			oldService:  validService,
			wantErrText: "invalid new service definition: service Image is required",
		},
		{
			name: "cannot convert a regular service to ModelServing",
			newService: func() *Service {
				service := validService()
				service.ModelServing = validInference()
				return service
			},
			oldService:  validService,
			wantErrText: "cannot change service type between ModelServing and non-ModelServing",
		},
		{
			name: "cannot change ModelServing type",
			newService: func() *Service {
				service := validService()
				service.ModelServing = &ModelServing{Spec: &KserveLLMInference{Source: "hf://model"}}
				return service
			},
			oldService: func() *Service {
				service := validService()
				service.ModelServing = validInference()
				return service
			},
			wantErrText: `cannot change ModelServing service type from "inference" to "llm_inference"`,
		},
		{
			name: "valid ModelServing update",
			newService: func() *Service {
				service := validService()
				service.ModelServing = validInference()
				return service
			},
			oldService: func() *Service {
				service := validService()
				service.ModelServing = validInference()
				return service
			},
		},
		{
			name:       "valid regular service update",
			newService: validService,
			oldService: validService,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.newService().ValidateUpdate(tt.oldService())
			if tt.wantErrText == "" {
				if err != nil {
					t.Fatalf("ValidateUpdate() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErrText) {
				t.Fatalf("ValidateUpdate() error = %v, want text %q", err, tt.wantErrText)
			}
		})
	}
}

func TestServiceValidateStorageIO(t *testing.T) {
	validService := func() Service {
		return Service{
			CPU:            DefaultServiceCPU,
			Visibility:     PRIVATE,
			IsolationLevel: IsolationLevelService,
			Image:          "example/image",
		}
	}

	validStorage := StorageIOConfig{
		Provider:        "minio.default",
		Path:            "bucket/path",
		LifecyclePolicy: VolumeLifecycleDelete,
	}

	tests := []struct {
		name        string
		configure   func(*Service)
		wantErrText string
	}{
		{
			name: "valid input and output",
			configure: func(service *Service) {
				service.Input = []StorageIOConfig{validStorage}
				service.Output = []StorageIOConfig{validStorage}
			},
		},
		{
			name: "invalid input",
			configure: func(service *Service) {
				service.Input = []StorageIOConfig{{
					Path:            "bucket/path",
					LifecyclePolicy: VolumeLifecycleDelete,
				}}
			},
			wantErrText: "invalid input configuration: storage provider is required",
		},
		{
			name: "invalid output",
			configure: func(service *Service) {
				service.Output = []StorageIOConfig{{
					Provider:        "minio.default",
					LifecyclePolicy: VolumeLifecycleDelete,
				}}
			},
			wantErrText: "invalid output configuration: storage path is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := validService()
			tt.configure(&service)

			err := service.Validate()
			if tt.wantErrText == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErrText {
				t.Fatalf("Validate() error = %v, want %q", err, tt.wantErrText)
			}
		})
	}
}

func TestGetSupervisorPath(t *testing.T) {
	// Deep copy the testService
	copy, err := deepcopy.Anything(testService)
	if err != nil {
		t.Errorf("unable to deep copy the testService: %v", err)
	}
	svc := copy.(Service)

	expectedDefault := fmt.Sprintf("%s/%s", VolumePath, SupervisorName)

	path := svc.GetSupervisorPath()

	if path != expectedDefault {
		t.Errorf("invalid supervisor path. Expected: %s, got: %s", expectedDefault, path)
	}

}

func TestConvertEnvVars(t *testing.T) {
	vars := map[string]string{
		"TEST": "test",
	}

	expected := []v1.EnvVar{
		{Name: "TEST", Value: "test"},
	}

	res := ConvertEnvVars(vars)

	if res[0].Name != expected[0].Name && res[0].Value != expected[0].Value {
		t.Errorf("invalid conversion of environment variables. Expected: %v, got %v", expected, res)
	}
}

func TestSetImagePullSecrets(t *testing.T) {
	secrets := []string{"testcred1"}

	expected := []v1.LocalObjectReference{
		{Name: "testcred1"},
	}

	result := SetImagePullSecrets(secrets)
	if result[0].Name != expected[0].Name {
		t.Errorf("invalid conversion of local object. Expected: %v, got %v", expected, result)
	}
}

func TestToYAML(t *testing.T) {
	expected := `name: testname
cluster_id: testcluster
memory: 1Gi
cpu: "1.0"
total_memory: ""
total_cpu: ""
ephemeral_storage_request: ""
enable_gpu: false
enable_sgx: false
image_prefetch: false
synchronous:
  min_scale: 0
  max_scale: 0
federation:
  group_id: testgroup
  topology: star
  members:
  - type: oscar
    cluster_id: test
    service_name: testreplicaname
    url: ""
    ssl_verify: false
    priority: 0
    headers:
      Authorization: Bearer testtoken
log_level: ""
image: testimage
token: ""
file_stage_in: false
input: []
output: []
script: testscript
image_pull_secrets:
- testcred1
- testcred2
expose:
  min_scale: 0
  max_scale: 0
  cpu_threshold: 0
  rewrite_target: false
  default_command: false
  set_auth: false
  health_path: ""
environment:
  variables:
    TEST_VAR: testvalue
  secrets:
    TEST_SECRET: testsecret
annotations:
  testannotation: testannotationvalue
vo: ""
labels:
  testlabel: testlabelvalue
storage_providers:
  minio:
    default:
      endpoint: http://test.minio.endpoint
      verify: true
      access_key: testaccesskey
      secret_key: testsecretkey
      region: testregion
clusters:
  test:
    endpoint: https://test.oscar.endpoint
    auth_user: testuser
    auth_password: testpass
    ssl_verify: true
owner: ""
interlink_node_name: ""
visibility: ""
allowed_users: []
isolation_level: ""
bucket_list: []
mount:
  storage_provider: ""
  path: ""
`

	str, _ := testService.ToYAML()

	if str != expected {
		t.Errorf("invalid YAML definition. Expected:\n%s\n-----------------------------\nGot:\n%s", expected, str)
	}
}

func TestToYAMLError(t *testing.T) {
	svc := Service{}
	YAMLMarshal = func(interface{}) ([]byte, error) {
		return nil, errors.New("test error")
	}

	str, err := svc.ToYAML()

	if err == nil {
		t.Errorf("expecting error, got:\n%s\n", str)
	}
}

func TestToPodSpec(t *testing.T) {
	scenarios := []struct {
		name        string
		cpu         string
		memory      string
		returnError bool
	}{
		{
			"valid resources",
			"1Gi",
			"1.0",
			false,
		},
		{
			"invalid resources",
			"1g",
			"1cpu",
			true,
		},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			// Deep copy the testService
			copy, err := deepcopy.Anything(testService)
			if err != nil {
				t.Errorf("unable to deep copy the testService: %v", err)
			}
			svc := copy.(Service)
			// Assign resources from scenario
			svc.Memory = s.memory
			svc.CPU = s.cpu
			svc.Token = "test-token"
			//svc.ImagePullSecrets = []string{"testcred"}

			podSpec, err := svc.ToPodSpec(&testConfig)

			if s.returnError {
				if err == nil {
					t.Error("expected error, got nil")
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}

				if podSpec.EnableServiceLinks == nil {
					t.Fatal("expected EnableServiceLinks to be set")
				}
				if *podSpec.EnableServiceLinks {
					t.Fatal("expected EnableServiceLinks to be false")
				}

				if len(podSpec.Containers[0].Command) != 1 {
					t.Fatalf("expected a single command entry, got %d", len(podSpec.Containers[0].Command))
				}
				if podSpec.Containers[0].Command[0] != fmt.Sprintf("%s/%s", VolumePath, WatchdogName) {
					t.Fatalf("expected command to be supervisor path %s, got %s", fmt.Sprintf("%s/%s", VolumePath, WatchdogName), podSpec.Containers[0].Command[0])
				}
				if podSpec.AutomountServiceAccountToken == nil {
					t.Fatalf("expected automountServiceAccountToken to be set")
				}
				if *podSpec.AutomountServiceAccountToken {
					t.Fatalf("expected automountServiceAccountToken to be false")
				}
				envVars := envVarsToMap(podSpec.Containers[0].Env)
				if envVars[OscarServiceNameEnvVar] != svc.Name {
					t.Fatalf("expected %s to be %q, got %q", OscarServiceNameEnvVar, svc.Name, envVars[OscarServiceNameEnvVar])
				}
				if envVars[OscarServiceTokenEnvVar] != svc.Token {
					t.Fatalf("expected %s to be %q, got %q", OscarServiceTokenEnvVar, svc.Token, envVars[OscarServiceTokenEnvVar])
				}
				if envVars[OscarServiceBasePathEnvVar] != "" {
					t.Fatalf("expected %s to be empty for non-exposed service, got %q", OscarServiceBasePathEnvVar, envVars[OscarServiceBasePathEnvVar])
				}

			}
		})
	}
}

func TestAddWatchdogEnvVarsRejectsDuplicateReservedVar(t *testing.T) {
	podSpec := &v1.PodSpec{
		Containers: []v1.Container{{
			Name: ContainerName,
			Env: []v1.EnvVar{{
				Name:  WatchdogProcess,
				Value: "custom-fprocess",
			}},
		}},
	}

	err := addWatchdogEnvVars(podSpec, &Config{}, &Service{Name: "demo"})
	if err == nil {
		t.Fatal("expected duplicate watchdog env var to be rejected")
	}
	if !strings.Contains(err.Error(), WatchdogProcess) {
		t.Fatalf("expected error to mention %q, got %q", WatchdogProcess, err.Error())
	}
}

func TestAddServiceMetadataEnvVarsRejectsDuplicateReservedVar(t *testing.T) {
	podSpec := &v1.PodSpec{
		Containers: []v1.Container{{
			Name: ContainerName,
			Env: []v1.EnvVar{{
				Name:  OscarServiceNameEnvVar,
				Value: "conflict",
			}},
		}},
	}

	err := addServiceMetadataEnvVars(podSpec, &Service{Name: "demo", Token: "token"}, &Config{})
	if err == nil {
		t.Fatal("expected duplicate service metadata env var to be rejected")
	}
	if !strings.Contains(err.Error(), OscarServiceNameEnvVar) {
		t.Fatalf("expected error to mention %q, got %q", OscarServiceNameEnvVar, err.Error())
	}
}

func TestToPodSpecRejectsDuplicateReservedEnvVars(t *testing.T) {
	copy, err := deepcopy.Anything(testService)
	if err != nil {
		t.Fatalf("unable to deep copy test service: %v", err)
	}
	svc := copy.(Service)
	svc.Token = "test-token"
	svc.Environment.Vars = map[string]string{
		OscarServiceNameEnvVar: "duplicate-name",
	}

	_, err = svc.ToPodSpec(&testConfig)
	if err == nil {
		t.Fatal("expected ToPodSpec to reject duplicated reserved env vars")
	}
	if !strings.Contains(err.Error(), OscarServiceNameEnvVar) {
		t.Fatalf("expected error to mention %q, got %q", OscarServiceNameEnvVar, err.Error())
	}
}

func TestConvertSecretsEnvVars(t *testing.T) {
	secretRefs := ConvertSecretsEnvVars("my-secret")
	if len(secretRefs) != 1 {
		t.Fatalf("expected a single secret ref, got %d", len(secretRefs))
	}
	if secretRefs[0].SecretRef == nil || secretRefs[0].SecretRef.Name != "my-secret" {
		t.Fatalf("unexpected secret ref: %#v", secretRefs[0].SecretRef)
	}
}

func TestSetSecurityContext(t *testing.T) {
	pod := &v1.PodSpec{
		Containers: []v1.Container{
			{Name: ContainerName},
		},
	}

	SetSecurityContext(pod)

	if pod.Containers[0].SecurityContext == nil {
		t.Fatalf("expected security context to be set")
	}
	if pod.Containers[0].SecurityContext.Capabilities == nil {
		t.Fatalf("expected capabilities to be set")
	}
	if len(pod.Containers[0].SecurityContext.Capabilities.Add) == 0 || pod.Containers[0].SecurityContext.Capabilities.Add[0] != "SYS_RAWIO" {
		t.Fatalf("unexpected capabilities: %#v", pod.Containers[0].SecurityContext.Capabilities.Add)
	}
}

func TestHasFederationMembers(t *testing.T) {
	svc := Service{}
	if svc.HasFederationMembers() {
		t.Fatalf("expected HasFederationMembers to be false with no members")
	}

	svc.Federation = &Federation{
		Members: []Replica{{Type: "oscar", ClusterID: "a", ServiceName: "svc"}},
	}
	if !svc.HasFederationMembers() {
		t.Fatalf("expected HasFederationMembers to be true when members are defined")
	}
}

func TestGetExposedBasePath(t *testing.T) {
	tests := []struct {
		name    string
		service *Service
		want    string
	}{
		{
			name:    "nil service",
			service: nil,
			want:    "",
		},
		{
			name:    "non exposed service",
			service: &Service{Name: "demo"},
			want:    "",
		},
		{
			name: "exposed service",
			service: &Service{
				Name: "demo",
				Expose: Expose{
					APIPort: []int{8080},
				},
			},
			want: "/system/services/demo/exposed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.service.GetExposedBasePath(); got != tt.want {
				t.Fatalf("expected exposed base path %q, got %q", tt.want, got)
			}
		})
	}
}

func TestUsesDNSRoute(t *testing.T) {
	httpRouteConfig := &Config{ExposedServicesRouteKind: HTTPROUTE, ExposedServicesUseSubdomainRoute: true}
	httpRouteConfigNoDNS := &Config{ExposedServicesRouteKind: HTTPROUTE, ExposedServicesUseSubdomainRoute: false}
	ingressConfig := &Config{ExposedServicesRouteKind: Ingress}

	tests := []struct {
		name    string
		service *Service
		cfg     *Config
		want    bool
	}{
		{name: "nil service", cfg: httpRouteConfig},
		{name: "nil config", service: &Service{}},
		{name: "ingress", service: &Service{}, cfg: ingressConfig},
		{name: "HTTPRoute without NodePort with DNS subdomain use enabled", service: &Service{}, cfg: httpRouteConfig, want: true},
		{name: "HTTPRoute with DNS subdomain use disabled", service: &Service{}, cfg: httpRouteConfigNoDNS, want: false},
		{name: "HTTPRoute with dynamic NodePort with DNS subdomain", service: &Service{Expose: Expose{NodePort: []int32{0}}}, cfg: httpRouteConfig, want: true},
		{name: "HTTPRoute with static NodePort with DNS subdomain", service: &Service{Expose: Expose{NodePort: []int32{30080}}}, cfg: httpRouteConfig, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.service.UsesDNSRoute(tt.cfg); got != tt.want {
				t.Fatalf("expected UsesDNSRoute to be %t, got %t", tt.want, got)
			}
		})
	}
}

func TestGetVolumePVCName(t *testing.T) {
	svc := Service{Name: "demo"}
	expected := "demo"
	if got := svc.GetVolumePVCName(); got != expected {
		t.Fatalf("expected volume pvc name %s, got %s", expected, got)
	}

	svc.Volume = &ServiceVolumeConfig{
		Name:      "openclaw-data",
		MountPath: "/data",
	}
	expected = "openclaw-data"
	if got := svc.GetVolumePVCName(); got != expected {
		t.Fatalf("expected volume pvc name %s, got %s", expected, got)
	}
}

func TestToPodSpecWithVolume(t *testing.T) {
	copy, err := deepcopy.Anything(testService)
	if err != nil {
		t.Fatalf("unable to deep copy test service: %v", err)
	}
	svc := copy.(Service)
	svc.Volume = &ServiceVolumeConfig{
		Size:      "1Gi",
		MountPath: "/data",
	}
	svc.Token = "test-token"

	podSpec, err := svc.ToPodSpec(&testConfig)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var foundVolume, foundMount bool
	for _, v := range podSpec.Volumes {
		if v.Name == ServiceVolumeName && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == svc.GetVolumePVCName() {
			foundVolume = true
		}
	}
	for _, vm := range podSpec.Containers[0].VolumeMounts {
		if vm.Name == ServiceVolumeName && vm.MountPath == "/data" {
			foundMount = true
		}
	}
	if !foundVolume || !foundMount {
		t.Fatalf("expected volume and mount to be present")
	}
}

func TestToPodSpecWithExposeMetadataEnvVars(t *testing.T) {
	copy, err := deepcopy.Anything(testService)
	if err != nil {
		t.Fatalf("unable to deep copy test service: %v", err)
	}
	svc := copy.(Service)
	svc.Token = "test-token"
	svc.Expose.APIPort = []int{8080}

	podSpec, err := svc.ToPodSpec(&testConfig)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	envVars := envVarsToMap(podSpec.Containers[0].Env)
	if envVars[OscarServiceNameEnvVar] != svc.Name {
		t.Fatalf("expected %s to be %q, got %q", OscarServiceNameEnvVar, svc.Name, envVars[OscarServiceNameEnvVar])
	}
	if envVars[OscarServiceTokenEnvVar] != svc.Token {
		t.Fatalf("expected %s to be %q, got %q", OscarServiceTokenEnvVar, svc.Token, envVars[OscarServiceTokenEnvVar])
	}
	if envVars[OscarServiceBasePathEnvVar] != "/system/services/testname/exposed" {
		t.Fatalf("expected %s to be %q, got %q", OscarServiceBasePathEnvVar, "/system/services/testname/exposed", envVars[OscarServiceBasePathEnvVar])
	}

	httpRouteSubdomainConfig := testConfig
	httpRouteSubdomainConfig.ExposedServicesRouteKind = HTTPROUTE
	httpRouteSubdomainConfig.ExposedServicesUseSubdomainRoute = true
	podSpec, err = svc.ToPodSpec(&httpRouteSubdomainConfig)
	if err != nil {
		t.Fatalf("unexpected error for HTTPRoute config: %v", err)
	}
	envVars = envVarsToMap(podSpec.Containers[0].Env)
	if envVars[OscarServiceBasePathEnvVar] != "/" {
		t.Fatalf("expected HTTPRoute %s to be %q, got %q", OscarServiceBasePathEnvVar, "/", envVars[OscarServiceBasePathEnvVar])
	}

	svc.Expose.NodePort = []int32{30080}
	podSpec, err = svc.ToPodSpec(&httpRouteSubdomainConfig)
	if err != nil {
		t.Fatalf("unexpected error for NodePort config: %v", err)
	}
	envVars = envVarsToMap(podSpec.Containers[0].Env)
	if envVars[OscarServiceBasePathEnvVar] != "/system/services/testname/exposed" {
		t.Fatalf("expected NodePort %s to keep the legacy path, got %q", OscarServiceBasePathEnvVar, envVars[OscarServiceBasePathEnvVar])
	}

	httpRouteNoSubdomainConfig := testConfig
	httpRouteNoSubdomainConfig.ExposedServicesRouteKind = HTTPROUTE
	httpRouteNoSubdomainConfig.ExposedServicesUseSubdomainRoute = false
	podSpec, err = svc.ToPodSpec(&httpRouteNoSubdomainConfig)
	if err != nil {
		t.Fatalf("unexpected error for HTTPRoute config: %v", err)
	}
	envVars = envVarsToMap(podSpec.Containers[0].Env)
	if envVars[OscarServiceBasePathEnvVar] != "/system/services/testname/exposed" {
		t.Fatalf("expected HTTPRoute %s to be %q, got %q", OscarServiceBasePathEnvVar, "/system/services/testname/exposed", envVars[OscarServiceBasePathEnvVar])
	}
}

func TestServiceGetVolumeName(t *testing.T) {
	tests := []struct {
		name    string
		service *Service
		want    string
	}{
		{
			name:    "nil service",
			service: nil,
			want:    "",
		},
		{
			name:    "volume nil",
			service: &Service{Name: "test-svc"},
			want:    "test-svc",
		},
		{
			name: "volume name empty",
			service: &Service{
				Name:   "test-svc",
				Volume: &ServiceVolumeConfig{Name: "", MountPath: "/data"},
			},
			want: "test-svc",
		},
		{
			name: "volume name set",
			service: &Service{
				Name:   "test-svc",
				Volume: &ServiceVolumeConfig{Name: "my-volume", MountPath: "/data"},
			},
			want: "my-volume",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.service.GetVolumeName(); got != tt.want {
				t.Errorf("GetVolumeName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestServiceCreatesManagedVolume(t *testing.T) {
	tests := []struct {
		name    string
		service *Service
		want    bool
	}{
		{
			name:    "nil service",
			service: nil,
			want:    false,
		},
		{
			name:    "volume nil",
			service: &Service{Name: "test-svc"},
			want:    false,
		},
		{
			name: "volume size empty",
			service: &Service{
				Name:   "test-svc",
				Volume: &ServiceVolumeConfig{MountPath: "/data"},
			},
			want: false,
		},
		{
			name: "volume size set",
			service: &Service{
				Name:   "test-svc",
				Volume: &ServiceVolumeConfig{Size: "1Gi", MountPath: "/data"},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.service.CreatesManagedVolume(); got != tt.want {
				t.Errorf("CreatesManagedVolume() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestServiceUsesManagedVolume(t *testing.T) {
	tests := []struct {
		name    string
		service *Service
		want    bool
	}{
		{
			name:    "nil service",
			service: nil,
			want:    false,
		},
		{
			name:    "volume nil",
			service: &Service{Name: "test-svc"},
			want:    false,
		},
		{
			name: "volume non-nil",
			service: &Service{
				Name:   "test-svc",
				Volume: &ServiceVolumeConfig{Size: "1Gi", MountPath: "/data"},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.service.UsesManagedVolume(); got != tt.want {
				t.Errorf("UsesManagedVolume() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestServiceHideSensitiveInfoIfNotOwner(t *testing.T) {
	tests := []struct {
		name                 string
		owner                string
		uid                  string
		expectedToken        string
		expectedVars         map[string]string
		expectedSecrets      map[string]string
		expectedAllowedUsers []string
		expectedLabels       map[string]string
	}{
		{
			name:          "same owner preserves all fields",
			owner:         "user1",
			uid:           "user1",
			expectedToken: "testtoken",
			expectedVars: map[string]string{
				"TEST_VAR": "testvalue",
			},
			expectedSecrets: map[string]string{
				"TEST_SECRET": "testsecret",
			},
			expectedAllowedUsers: []string{"userA", "userB"},
			expectedLabels: map[string]string{
				"testlabel":  "testlabelvalue",
				"owner_name": "owner1",
			},
		},
		{
			name:                 "not owner hides sensitive fields and preserves owner_name label",
			owner:                "user1",
			uid:                  "user2",
			expectedToken:        "hidden",
			expectedVars:         nil,
			expectedSecrets:      nil,
			expectedAllowedUsers: nil,
			expectedLabels: map[string]string{
				"owner_name": "owner1",
			},
		},
		{
			name:                 "not owner with nil labels does not panic",
			owner:                "user1",
			uid:                  "user2",
			expectedToken:        "hidden",
			expectedVars:         nil,
			expectedSecrets:      nil,
			expectedAllowedUsers: nil,
			expectedLabels:       nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := Service{
				Name:  "svc",
				Owner: tt.owner,
				Token: "testtoken",
				Environment: struct {
					Vars    map[string]string `json:"variables"`
					Secrets map[string]string `json:"secrets"`
				}{
					Vars:    map[string]string{"TEST_VAR": "testvalue"},
					Secrets: map[string]string{"TEST_SECRET": "testsecret"},
				},
				AllowedUsers: []string{"userA", "userB"},
				Labels: map[string]string{
					"testlabel":  "testlabelvalue",
					"owner_name": "owner1",
				},
			}
			if tt.name == "not owner with nil labels does not panic" {
				svc.Labels = nil
			}

			svc.HideSensitiveInfoIfNotOwner(tt.uid)

			if svc.Token != tt.expectedToken {
				t.Fatalf("expected token %q, got %q", tt.expectedToken, svc.Token)
			}
			if len(svc.Environment.Vars) != len(tt.expectedVars) {
				t.Fatalf("expected vars %v, got %v", tt.expectedVars, svc.Environment.Vars)
			}
			if len(svc.Environment.Secrets) != len(tt.expectedSecrets) {
				t.Fatalf("expected secrets %v, got %v", tt.expectedSecrets, svc.Environment.Secrets)
			}
			if len(svc.AllowedUsers) != len(tt.expectedAllowedUsers) {
				t.Fatalf("expected allowed users %v, got %v", tt.expectedAllowedUsers, svc.AllowedUsers)
			}
			if len(svc.Labels) != len(tt.expectedLabels) {
				t.Fatalf("expected labels %v, got %v", tt.expectedLabels, svc.Labels)
			}
			for key, want := range tt.expectedLabels {
				if svc.Labels[key] != want {
					t.Fatalf("expected label %q to be %q, got %q", key, want, svc.Labels[key])
				}
			}
		})
	}
}

func TestNativeHTTPPodSpec(t *testing.T) {
	service := testService
	service.Synchronous.Mode = SynchronousHTTP
	revision, err := service.ToKnativePodSpec(&testConfig)
	if err != nil {
		t.Fatal(err)
	}
	app := revision.Containers[0]
	if len(app.Command) != 0 || len(app.Args) != 0 || len(revision.Volumes) != 0 {
		t.Fatal("HTTP revision must use the image command without supervisor volumes")
	}
	if _, ok := envVarsToMap(app.Env)[WatchdogProcess]; ok {
		t.Fatal("HTTP revision should not configure a watchdog process")
	}
	job, err := service.ToPodSpec(&testConfig)
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Containers[0].Command) == 0 || envVarsToMap(job.Containers[0].Env)[WatchdogProcess] == "" {
		t.Fatal("asynchronous jobs must still use the supervisor")
	}
}

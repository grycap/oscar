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
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// ContainerName name of the service container
	ContainerName = "oscar-container"

	// VolumeName name of the volume for mounting the OSCAR PVC
	VolumeName = "oscar-volume"

	// VolumePath path to mount the OSCAR PVC
	VolumePath = "/oscar/bin"

	// ConfigVolumeName name of the volume for mounting the service configMap
	ConfigVolumeName = "oscar-config"

	// ConfigPath path to mount the service configMap
	ConfigPath = "/oscar/config"

	// FDLFileName name of the FDL file to be stored in the service's configMap
	FDLFileName = "function_config.yaml"

	// ScriptFileName name of the user script file to be stored in the service's configMap
	ScriptFileName = "script.sh"

	// PVCName name of the OSCAR PVC
	PVCName = "oscar-pvc"

	// WatchdogName name of the OpenFaaS watchdog binary
	WatchdogName = "fwatchdog"

	// WatchdogProcess name of the environment variable used by the watchdog to handle requests
	WatchdogProcess = "fprocess"

	// RefreshTokenSecretKey secret key used for federation refresh tokens
	RefreshTokenSecretKey = "refresh_token"

	// RefreshTokenSecretSuffix suffix for per-service refresh token secrets
	RefreshTokenSecretSuffix = "refresh-token"

	// SupervisorName name of the FaaS Supervisor binary
	SupervisorName = "supervisor"

	// ServiceLabel label for deploying services in all backs
	ServiceLabel = "oscar_service"

	// OscarUserServiceLabel marker label applied to all pods and jobs deployed
	// in user namespaces, used to distinguish them from cluster-level resources.
	OscarUserServiceLabel = "oscar.grycap/user-service"

	// ManagedVolumeLabel marks PVCs created and managed as OSCAR volumes.
	ManagedVolumeLabel = "oscar.grycap/managed-volume"

	// ManagedVolumeNameLabel stores the logical OSCAR volume name on the backing PVC.
	ManagedVolumeNameLabel = "oscar.grycap/volume-name"

	// ManagedVolumeCreationModeLabel stores whether the volume was created from a service or the API.
	ManagedVolumeCreationModeLabel = "oscar.grycap/volume-creation-mode"

	// ManagedVolumeCreatedByServiceLabel stores the creator service for service-created volumes.
	ManagedVolumeCreatedByServiceLabel = "oscar.grycap/volume-created-by-service"

	// ManagedVolumeLifecyclePolicyLabel stores the lifecycle policy for service-created volumes.
	ManagedVolumeLifecyclePolicyLabel = "oscar.grycap/volume-lifecycle-policy"

	// ServiceVolumeName name for the managed volume mount in pod specs.
	ServiceVolumeName = "service-volume"

	// EventVariable name used by the environment variable where events are stored
	EventVariable = "EVENT"

	// JobUUIDVariable name used by the environment variable of the job UUID
	JobUUIDVariable = "JOB_UUID"

	// OscarServiceNameEnvVar exposes the OSCAR service name inside the container.
	OscarServiceNameEnvVar = "OSCAR_SERVICE_NAME"

	// OscarServiceTokenEnvVar exposes the OSCAR service token inside the container.
	OscarServiceTokenEnvVar = "OSCAR_SERVICE_TOKEN"

	// OscarServiceBasePathEnvVar exposes the OSCAR service base path inside the container.
	OscarServiceBasePathEnvVar = "OSCAR_SERVICE_BASE_PATH"

	// OpenfaasZeroScalingLabel label to enable zero scaling in OpenFaaS functions
	//OpenfaasZeroScalingLabel = "com.openfaas.scale.zero"

	// YunikornApplicationIDLabel label to define the Yunikorn's application ID
	YunikornApplicationIDLabel = "applicationId"

	// YunikornQueueLabel label to define the Yunikorn's queue
	YunikornQueueLabel = "queue"

	// YunikornOscarQueue name of the Yunikorn's queue used for OSCAR services
	YunikornOscarQueue = "oscar-queue"

	// YunikornRootQueue name of the root Yunikorn's queue
	YunikornRootQueue = "root"

	// YunikornDefaultPartition name of the default Yunikorn partition
	YunikornDefaultPartition = "default"

	// KueueOwnerLabel label used to tag Kueue objects owned by OSCAR
	KueueOwnerLabel = "oscar.grycap/owner"

	// KnativeVisibilityLabel name of the knative visibility label
	KnativeVisibilityLabel = "networking.knative.dev/visibility"

	// KnativeClusterLocalValue cluster-local value for the visibility label
	KnativeClusterLocalValue = "cluster-local"

	// KnativeMinScaleAnnotation annotation key to set the minimum number of replicas for a Knative service
	KnativeMinScaleAnnotation = "autoscaling.knative.dev/min-scale"

	// KnativeMaxScaleAnnotation annotation key to set the maximum number of replicas for a Knative service
	KnativeMaxScaleAnnotation = "autoscaling.knative.dev/max-scale"

	// ReSchedulerLabelKey label key to enable/disable the ReScheduler
	ReSchedulerLabelKey = "oscar_rescheduler"

	IsolationLevelUser = "USER"

	IsolationLevelService = "SERVICE"

	DefaultOwner = "cluster_admin"

	OriginClusterAnnotation                       = "oscar.grycap/origin-cluster"
	OriginServiceAnnotation                       = "oscar.grycap/origin-service"
	FederationWorkerAnnotation                    = "oscar.grycap/federation-worker"
	prefixOscar                                   = "oscar.grycap"
	OwnerUserLabelKey                             = prefixOscar + "/owner-user"
	ServiceLabelKey                               = prefixOscar + "/service"
	NamespaceLabelKey                             = prefixOscar + "/namespace"
	SecretTypeLabelKey                            = prefixOscar + "/secret-type"
	JobOwnerExecutionAnnotation                   = prefixOscar + "/job-owner"
	managedVolumeNameLabel                        = prefixOscar + "/managed-volume-name"
	managedVolumeCreatedByServiceLabel            = prefixOscar + "/managed-volume-created-by-service"
	managedVolumeCreationModeLabel                = prefixOscar + "/managed-volume-creation-mode"
	managedVolumeLifecyclePolicyLabel             = prefixOscar + "/managed-volume-lifecycle-policy"
	managedVolumeLifecyclePolicyValue             = "managed"
	managedVolumeLifecyclePolicySnapshot          = "snapshot"
	managedVolumeLifecyclePolicySnapshotAndDelete = "snapshot-and-delete"

	DefaultServiceCPU    = "0.2"
	DefaultServiceMemory = "256Mi"
)

// YAMLMarshal package-level yaml marshal function
var YAMLMarshal = yaml.Marshal

// Service represents an OSCAR service following the SCAR Function Definition Language
type Service struct {
	// Name the name of the service
	Name string `json:"name" binding:"required,max=39,min=1"`

	// ClusterID identifier for the current cluster, used to specify the cluster's StorageProvider in job delegations
	// Optional. (default: ""). OSCAR-CLI sets it using the ClusterID from the FDL
	ClusterID string `json:"cluster_id"`

	// Memory memory limit for the service following the kubernetes format
	// https://kubernetes.io/docs/concepts/configuration/manage-compute-resources-container/#meaning-of-memory
	// Optional. (default: 256Mi)
	Memory string `json:"memory"`

	// CPU cpu limit for the service following the kubernetes format
	// https://kubernetes.io/docs/concepts/configuration/manage-compute-resources-container/#meaning-of-cpu
	// Optional. (default: 0.2)
	CPU string `json:"cpu"`

	// TotalMemory limit for the memory used by all the service's jobs running simultaneously
	// Apache YuniKorn scheduler is required to work
	// Same format as Memory, but internally translated to MB (integer)
	// Optional. (default: "")
	TotalMemory string `json:"total_memory"`

	// TotalCPU limit for the virtual CPUs used by all the service's jobs running simultaneously
	// Apache YuniKorn scheduler is required to work
	// Same format as CPU, but internally translated to millicores (integer)
	// Optional. (default: "")
	TotalCPU string `json:"total_cpu"`

	// EphemeralStorageRequest request size for ephemeral storage following the kubernetes format
	// https://kubernetes.io/docs/concepts/configuration/manage-compute-resources-container/#meaning-of-ephemeral-storage
	// Optional. (default: "")
	EphemeralStorageRequest string `json:"ephemeral_storage_request"`

	// EnableGPU parameter to request gpu usage in service's executions (synchronous and asynchronous)
	// Optional. (default: false)
	EnableGPU bool `json:"enable_gpu"`

	// EnableSGX parameter to use the SCONE k8s plugin
	// Optional. (default: false)
	EnableSGX bool `json:"enable_sgx"`

	// ImagePrefetch parameter to enable the image cache functionality
	// Optional. (default: false)
	ImagePrefetch bool `json:"image_prefetch"`

	// Synchronous struct to configure specific sync parameters
	// Only Knative ServerlessBackend applies this settings
	// Optional.
	Synchronous struct {
		// Mode selects the supervisor script (default) or the image HTTP server.
		Mode string `json:"mode,omitempty"`
		// MinScale minimum number of active replicas (pods) for the service
		// Optional. (default: 0)
		MinScale int `json:"min_scale"`
		// MaxScale maximum number of active replicas (pods) for the service
		// Optional. (default: 0 [Unlimited])
		MaxScale int `json:"max_scale"`
	} `json:"synchronous"`

	// Federation defines a service federation across clusters
	// Optional
	Federation *Federation `json:"federation,omitempty"`

	// LogLevel log level for the FaaS Supervisor
	// Optional. (default: INFO)
	LogLevel string `json:"log_level"`

	// Image Docker image for the service
	Image string `json:"image"`

	// Token token for sync and async invocations
	// Read only. This field is automatically generated by OSCAR
	Token string `json:"token"`

	// A parameter to disable the download of input files by the FaaS Supervisor
	// Optional. (default: false)
	FileStageIn bool `json:"file_stage_in"`

	// Input StorageIOConfig slice with the input service configuration
	// Optional
	Input []StorageIOConfig `json:"input"`

	// Output StorageIOConfig slice with the output service configuration
	// Optional
	Output []StorageIOConfig `json:"output"`

	// Script the user script to execute when the service is invoked
	Script string `json:"script,omitempty" binding:"required_unless=Synchronous.Mode http"`

	// ImagePullSecrets list of Kubernetes secrets to login to a private registry
	// Optional
	ImagePullSecrets []string `json:"image_pull_secrets,omitempty"`

	Expose Expose `json:"expose"`

	// The user-defined environment variables assigned to the service
	// Optional
	Environment struct {
		Vars    map[string]string `json:"variables"`
		Secrets map[string]string `json:"secrets"`
	} `json:"environment"`

	// Annotations user-defined Kubernetes annotations to be set in job's definition
	// https://kubernetes.io/docs/concepts/overview/working-with-objects/annotations/
	// Optional
	Annotations map[string]string `json:"annotations"`

	// Parameter to specify the VO from the user creating the service
	// Optional
	VO string `json:"vo"`

	// Labels user-defined Kubernetes labels to be set in job's definition
	// https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/
	// Optional
	Labels map[string]string `json:"labels"`

	// StorageProviders configuration for the storage providers used by the service
	// Optional. (default: MinIOProvider["default"] with the server's config credentials)
	StorageProviders *StorageProviders `json:"storage_providers,omitempty"`

	// Clusters configuration for the OSCAR clusters that can be used as service's replicas
	// Optional
	Clusters map[string]Cluster `json:"clusters,omitempty"`

	// EGI UID of the user that created the service
	// If the service is created through basic auth the default owner is "cluster_admin"
	Owner string `json:"owner"`

	// Namespace where the service resources are deployed. Internal use only, not part of FDL.
	Namespace string `json:"namespace,omitempty" yaml:"-"`

	InterLinkNodeName string `json:"interlink_node_name"`

	// Visibility sets which users will be able to interact with the service
	// "private" The default state of the service, which means only the owner of the same can interact with it
	// "public"  Every user can see the service and its buckets
	// "restricted" A list of users, set on the "allowed_users" variable are able to interact with the service
	Visibility string `json:"visibility"`

	// AllowedUsers list of EGI UID's identifying the users that will have visibility of the service and its MinIO storage provider
	// Optional - only used if Visibility is set to "restricted"
	AllowedUsers []string `json:"allowed_users"`

	// IsolationLevel level of isolation for the buckets of the service (default:service)
	IsolationLevel string `json:"isolation_level" default:"SERVICE"`

	// BucketList autogenerated list of private buckets based on the allowed_users of the service
	BucketList []string `json:"bucket_list"`

	// Mount configuration to create a storage provider as a volume inside the service container
	// Optional
	Mount StorageIOConfig `json:"mount"`

	// Volume configuration to create or attach a managed persistent volume.
	// Optional
	Volume *ServiceVolumeConfig `json:"volume,omitempty"`

	// VolumeStatus exposes basic volume state information in API responses.
	// Internal/API use only, not part of FDL.
	VolumeStatus ServiceVolumeStatus `json:"volume_status,omitempty" yaml:"-"`

	// Deployment exposes an optional deployment summary in list/read API responses.
	// Internal/API use only, not part of FDL.
	Deployment *ServiceDeploymentSummary `json:"deployment,omitempty" yaml:"-"`

	// ModelServing configuration to deploy the service using KServe CRD
	ModelServing *ModelServing `json:"model_serving,omitempty"`
}

func (s *Service) IsModelServing() bool {
	return s.ModelServing != nil
}

func (s *Service) IsExposed() bool {
	return len(s.Expose.APIPort) > 0 && s.Expose.APIPort[0] != 0
}

func (s *Service) HasManagedVolume() bool {
	return s.Volume != nil
}

func (s *Service) HasFederation() bool {
	return s.Federation != nil
}

// UnmarshalJSON custom unmarshal function to set default values for the service
// Is called when Service is unmarshalled from JSON
func (s *Service) UnmarshalJSON(data []byte) error {
	type Alias Service

	// Default values for the Service struct
	aux := Alias{
		IsolationLevel: IsolationLevelService,
		Visibility:     PRIVATE,
		CPU:            DefaultServiceCPU,
		Memory:         DefaultServiceMemory,
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	if strings.TrimSpace(aux.Visibility) == "" {
		aux.Visibility = PRIVATE
	}

	if strings.TrimSpace(aux.IsolationLevel) == "" {
		aux.IsolationLevel = IsolationLevelService
	}

	*s = Service(aux)
	return nil
}

// HideSensitiveInfoIfNotOwner hides sensitive information in the service if the user is not the owner.
func (s *Service) HideSensitiveInfoIfNotOwner(uid string) {
	if s.Owner == uid {
		return
	}
	s.Token = "hidden"
	s.Environment.Secrets = nil
	s.Environment.Vars = nil
	s.AllowedUsers = nil
	if s.Labels != nil {
		s.Labels = map[string]string{
			"owner_name": s.Labels["owner_name"],
		}
	}
}

const SynchronousHTTP = "http"

// Validate checks that the service definition is valid and returns an error if not.
func (s Service) Validate() error {
	switch s.Synchronous.Mode {
	case "", "script":
	case SynchronousHTTP:
		if s.InterLinkNodeName != "" || s.IsExposed() || s.IsModelServing() {
			return fmt.Errorf("synchronous.mode http is incompatible with interlink_node_name, expose and model_serving")
		}
		if len(s.Input) > 0 && s.Script == "" {
			return fmt.Errorf("asynchronous input requires a script")
		}
	default:
		return fmt.Errorf("synchronous.mode must be script or http")
	}

	visibility := strings.TrimSpace(s.Visibility)
	switch visibility {
	case PRIVATE, PUBLIC, RESTRICTED:
	default:
		return fmt.Errorf(
			"service visibility must be private, public or restricted",
		)
	}

	isolationLvl := strings.TrimSpace(s.IsolationLevel)
	switch isolationLvl {
	case IsolationLevelUser, IsolationLevelService:
	default:
		return fmt.Errorf(
			"service isolation_level must be %s or %s",
			IsolationLevelUser, IsolationLevelService,
		)
	}

	if cpu, err := resource.ParseQuantity(s.CPU); err != nil || cpu.Cmp(resource.MustParse(DefaultServiceCPU)) < 0 {
		return fmt.Errorf("service CPU must be greater than or equal to %s", DefaultServiceCPU)
	}

	if s.IsModelServing() {
		if err := s.ModelServing.Validate(); err != nil {
			return err
		}
	} else if strings.TrimSpace(s.Image) == "" {
		return fmt.Errorf("service Image is required")
	}

	if s.IsExposed() {
		if err := s.Expose.Validate(); err != nil {
			return err
		}
	}

	if s.HasManagedVolume() {
		if err := s.Volume.Validate(); err != nil {
			return err
		}
	}

	if s.HasFederation() {
		if err := s.Federation.Validate(); err != nil {
			return err
		}
	}

	if len(s.Input) > 0 {
		for _, input := range s.Input {
			if err := input.Validate(); err != nil {
				return fmt.Errorf("invalid input configuration: %v", err)
			}
		}
	}

	if len(s.Output) > 0 {
		for _, output := range s.Output {
			if err := output.Validate(); err != nil {
				return fmt.Errorf("invalid output configuration: %v", err)
			}
		}
	}

	return nil
}

func (s Service) ValidateUpdate(old *Service) error {
	if s.Name != old.Name {
		return fmt.Errorf("service name cannot be changed")
	}

	if err := s.Validate(); err != nil {
		return fmt.Errorf("invalid new service definition: %v", err)
	}

	if s.IsModelServing() != old.IsModelServing() {
		return fmt.Errorf("cannot change service type between ModelServing and non-ModelServing")
	} else if s.IsModelServing() {
		if err := s.ModelServing.ValidateUpdate(old.ModelServing); err != nil {
			return err
		}
	}
	return nil
}

// ServiceVolumeConfig stores the requested size and mount path for a managed volume.
type ServiceVolumeConfig struct {
	// Name is the logical volume name. It is optional for service-created volumes.
	Name string `json:"name,omitempty"`
	// Size requested volume size using Kubernetes quantity format (for example 1Gi).
	Size string `json:"size"`
	// MountPath absolute path inside the service container where the volume is mounted.
	MountPath string `json:"mount_path"`
	// LifecyclePolicy controls whether a service-created volume is deleted with the creator service.
	LifecyclePolicy string `json:"lifecycle_policy,omitempty"`
}

func (svcVol *ServiceVolumeConfig) UnmarshalJSON(data []byte) error {
	type Alias ServiceVolumeConfig

	// Default values for the ServiceVolumeConfig struct
	aux := Alias{}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	// Conditionally set the default lifecycle policy to "delete" if a size is specified but no policy is provided.
	if strings.TrimSpace(aux.Size) != "" && strings.TrimSpace(aux.LifecyclePolicy) == "" {
		aux.LifecyclePolicy = VolumeLifecycleDelete
	}

	*svcVol = ServiceVolumeConfig(aux)
	return nil
}

func (svcVol *ServiceVolumeConfig) Validate() error {
	if strings.TrimSpace(svcVol.Size) != "" {
		lifecyclePolicy := strings.TrimSpace(svcVol.LifecyclePolicy)
		switch lifecyclePolicy {
		case VolumeLifecycleDelete, VolumeLifecycleRetain:
		default:
			return fmt.Errorf("service volume lifecycle_policy must be %s or %s", VolumeLifecycleDelete, VolumeLifecycleRetain)
		}
	}
	return nil
}

// ServiceVolumeStatus contains a minimal service-side view of an attached volume.
type ServiceVolumeStatus struct {
	Enabled bool   `json:"enabled"`
	Name    string `json:"name,omitempty"`
	Phase   string `json:"phase,omitempty"`
	Error   string `json:"error,omitempty"`
}

type Expose struct {
	MinScale       int32   `json:"min_scale" default:"1"`
	MaxScale       int32   `json:"max_scale" default:"10"`
	APIPort        []int   `json:"api_port,omitempty" `
	CpuThreshold   int32   `json:"cpu_threshold" default:"80" `
	RewriteTarget  bool    `json:"rewrite_target" default:"false" `
	NodePort       []int32 `json:"nodePort,omitempty" `
	DefaultCommand bool    `json:"default_command" `
	SetAuth        bool    `json:"set_auth" `
	AuthType       string  `json:"auth_type,omitempty" default:"basic" `
	HealthPath     string  `json:"health_path" default:"/" `
	ProbeMode      string  `json:"probe_mode,omitempty" default:"legacy" `
}

func (e *Expose) UnmarshalJSON(data []byte) error {
	type Alias Expose

	// Default values for the Expose struct
	aux := Alias{
		ProbeMode: "legacy",
		AuthType:  "basic",
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	if strings.TrimSpace(aux.ProbeMode) == "" {
		aux.ProbeMode = "legacy"
	}
	if strings.TrimSpace(aux.AuthType) == "" {
		aux.AuthType = "basic"
	}

	*e = Expose(aux)
	return nil
}

func (e Expose) Validate() error {
	probeMode := strings.TrimSpace(e.ProbeMode)
	switch probeMode {
	case "direct", "legacy":
	default:
		return fmt.Errorf("service probe_mode must be legacy or direct")
	}

	authType := strings.TrimSpace(e.AuthType)
	switch authType {
	case "basic", "forward":
	default:
		return fmt.Errorf("service auth_type must be basic or forward")
	}

	return nil
}

// ToPodSpec returns a k8s podSpec from the Service
func (service *Service) ToPodSpec(cfg *Config) (*v1.PodSpec, error) {
	return service.toPodSpec(cfg, false)
}

// ToKnativePodSpec builds the serving revision independently of asynchronous jobs.
func (service *Service) ToKnativePodSpec(cfg *Config) (*v1.PodSpec, error) {
	return service.toPodSpec(cfg, service.Synchronous.Mode == SynchronousHTTP)
}

func (service *Service) toPodSpec(cfg *Config, nativeHTTP bool) (*v1.PodSpec, error) {
	resources, err := CreateResources(service)
	if err != nil {
		return nil, err
	}
	disableServiceAccountTokenAutomount := false

	enableServiceLinks := false
	podSpec := &v1.PodSpec{
		AutomountServiceAccountToken: &disableServiceAccountTokenAutomount,
		ImagePullSecrets:             SetImagePullSecrets(service.ImagePullSecrets),
		EnableServiceLinks:           &enableServiceLinks,
		Containers: []v1.Container{
			{
				Name:            ContainerName,
				Image:           service.Image,
				ImagePullPolicy: v1.PullAlways,
				Env:             ConvertEnvVars(service.Environment.Vars),
				VolumeMounts: []v1.VolumeMount{
					{
						Name:      ConfigVolumeName,
						ReadOnly:  true,
						MountPath: ConfigPath,
					},
				},
				Command:   []string{fmt.Sprintf("%s/%s", VolumePath, WatchdogName)},
				Resources: resources,
			},
		},
		Volumes: []v1.Volume{
			{
				Name: ConfigVolumeName,
				VolumeSource: v1.VolumeSource{
					ConfigMap: &v1.ConfigMapVolumeSource{
						LocalObjectReference: v1.LocalObjectReference{
							Name: service.Name,
						},
					},
				},
			},
		},
	}
	if nativeHTTP {
		// Knative supplies PORT. Run the image entrypoint without the supervisor or its configuration.
		podSpec.Containers[0].Command = nil
		podSpec.Containers[0].VolumeMounts = nil
		podSpec.Volumes = nil
	} else if IsInterLinkService(service, cfg) {
		// Add specs of InterLink
		SetInterlinkService(podSpec)
	} else {
		// Add specs
		volumeMount := v1.VolumeMount{
			Name:      VolumeName,
			ReadOnly:  true,
			MountPath: VolumePath,
		}
		volume := v1.Volume{

			Name: VolumeName,
			VolumeSource: v1.VolumeSource{
				PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{
					ClaimName: PVCName,
				},
			},
		}
		podSpec.Containers[0].VolumeMounts = append(podSpec.Containers[0].VolumeMounts, volumeMount)
		podSpec.Volumes = append(podSpec.Volumes, volume)
	}

	if service.Volume != nil {
		podSpec.Containers[0].VolumeMounts = append(podSpec.Containers[0].VolumeMounts, v1.VolumeMount{
			Name:      ServiceVolumeName,
			MountPath: service.Volume.MountPath,
		})
		podSpec.Volumes = append(podSpec.Volumes, v1.Volume{
			Name: ServiceVolumeName,
			VolumeSource: v1.VolumeSource{
				PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{
					ClaimName: service.GetVolumePVCName(),
				},
			},
		})
	}

	// Add OSCAR-managed environment variables
	err = addServiceMetadataEnvVars(podSpec, service, cfg)
	if err != nil {
		return nil, err
	}

	// Add the required environment variables for the watchdog
	if !nativeHTTP {
		if err := addWatchdogEnvVars(podSpec, cfg, service); err != nil {
			return nil, err
		}
	}

	if service.EnableSGX {
		SetSecurityContext(podSpec)
	}

	return podSpec, nil
}

// ToYAML returns the service as a Function Definition Language YAML
func (service Service) ToYAML() (string, error) {
	bytes, err := YAMLMarshal(service)
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}

// GetMinIOWebhookARN returns the MinIO's notify_webhook ARN for the specified function
func (service *Service) GetMinIOWebhookARN() string {
	return fmt.Sprintf("arn:minio:sqs:%s:%s:webhook", service.StorageProviders.MinIO[DefaultProvider].Region, service.Name)
}

// GetObjectStorageWebhookARN returns the notification target ARN expected by
// the selected S3-compatible object storage.
func (service *Service) GetObjectStorageWebhookARN(objectStorageType string) string {
	partition := "minio"
	if strings.EqualFold(strings.TrimSpace(objectStorageType), "rustfs") {
		partition = "rustfs"
	}
	return fmt.Sprintf("arn:%s:sqs:%s:%s:webhook", partition, service.StorageProviders.MinIO[DefaultProvider].Region, service.Name)
}

func ConvertEnvVars(vars map[string]string) []v1.EnvVar {
	envVars := []v1.EnvVar{}
	for k, v := range vars {
		envVars = append(envVars, v1.EnvVar{
			Name:  k,
			Value: v,
		})
	}
	return envVars
}

func ConvertSecretsEnvVars(secretName string) []v1.EnvFromSource {
	return []v1.EnvFromSource{
		{
			SecretRef: &v1.SecretEnvSource{
				LocalObjectReference: v1.LocalObjectReference{
					Name: secretName,
				},
			},
		},
	}
}

func SetImagePullSecrets(secrets []string) []v1.LocalObjectReference {
	objects := []v1.LocalObjectReference{}
	for _, s := range secrets {
		objects = append(objects, v1.LocalObjectReference{
			Name: s,
		})
	}
	return objects
}

func SetSecurityContext(podSpec *v1.PodSpec) {
	ctx := v1.SecurityContext{
		Capabilities: &v1.Capabilities{
			Add: []v1.Capability{"SYS_RAWIO"},
		},
	}

	podSpec.Containers[0].SecurityContext = &ctx
}

func CreateResources(service *Service) (v1.ResourceRequirements, error) {
	resources := v1.ResourceRequirements{
		Limits:   v1.ResourceList{},
		Requests: v1.ResourceList{},
	}

	if len(service.CPU) > 0 {
		cpu, err := resource.ParseQuantity(service.CPU)
		if err != nil {
			return resources, err
		}
		resources.Limits[v1.ResourceCPU] = cpu
	}

	if len(service.Memory) > 0 {
		memory, err := resource.ParseQuantity(service.Memory)
		if err != nil {
			return resources, err
		}
		resources.Limits[v1.ResourceMemory] = memory
	}

	// Include ephemeral storage request so Kueue can enforce per-user quotas.
	if len(service.EphemeralStorageRequest) > 0 {
		ephemeral, err := resource.ParseQuantity(service.EphemeralStorageRequest)
		if err != nil {
			return resources, err
		}
		resources.Requests[v1.ResourceEphemeralStorage] = ephemeral
	}

	if service.EnableGPU {
		gpu, err := resource.ParseQuantity("1")
		if err != nil {
			return resources, err
		}
		resources.Limits["nvidia.com/gpu"] = gpu
	}

	if service.EnableSGX {
		sgx, err := resource.ParseQuantity("1")
		if err != nil {
			return resources, err
		}
		resources.Limits["sgx.intel.com/enclave"] = sgx
	}

	return resources, nil
}

func addWatchdogEnvVars(p *v1.PodSpec, cfg *Config, service *Service) error {
	requiredEnvVars := []v1.EnvVar{
		// Use FaaS Supervisor to handle requests
		{
			Name:  WatchdogProcess,
			Value: service.GetSupervisorPath(),
		},
		// Other OpenFaaS Watchdog options
		// https://github.com/openfaas/classic-watchdog
		{
			Name:  "max_inflight",
			Value: strconv.Itoa(cfg.WatchdogMaxInflight),
		},
		{
			Name:  "write_debug",
			Value: strconv.FormatBool(cfg.WatchdogWriteDebug),
		},
		{
			Name:  "exec_timeout",
			Value: strconv.Itoa(cfg.WatchdogExecTimeout),
		},
		{
			Name:  "read_timeout",
			Value: strconv.Itoa(cfg.WatchdogReadTimeout),
		},
		{
			Name:  "write_timeout",
			Value: strconv.Itoa(cfg.WatchdogWriteTimeout),
		},
		{
			Name:  "healthcheck_interval",
			Value: strconv.Itoa(cfg.WatchdogHealthCheckInterval),
		},
	}

	for i, cont := range p.Containers {
		if cont.Name == ContainerName {
			if dup := findFirstDuplicateEnvVar(requiredEnvVars, p.Containers[i].Env); dup != "" {
				return fmt.Errorf("trying to set reserved environment variable: %s", dup)
			}
			p.Containers[i].Env = append(p.Containers[i].Env, requiredEnvVars...)
		}
	}
	return nil
}

func addServiceMetadataEnvVars(p *v1.PodSpec, service *Service, cfg *Config) error {
	exposedBasePath := service.GetExposedBasePath()
	if exposedBasePath != "" && service.UsesDNSRoute(cfg) {
		exposedBasePath = "/"
	}
	requiredEnvVars := []v1.EnvVar{
		{
			Name:  OscarServiceNameEnvVar,
			Value: service.Name,
		},
		{
			Name:  OscarServiceTokenEnvVar,
			Value: service.Token,
		},
		{
			Name:  OscarServiceBasePathEnvVar,
			Value: exposedBasePath,
		},
	}

	for i, cont := range p.Containers {
		if cont.Name == ContainerName {
			if dup := findFirstDuplicateEnvVar(requiredEnvVars, p.Containers[i].Env); dup != "" {
				return fmt.Errorf("trying to set reserved environment variable: %s", dup)
			}
			p.Containers[i].Env = append(p.Containers[i].Env, requiredEnvVars...)
		}
	}
	return nil
}

func findFirstDuplicateEnvVar(envVars []v1.EnvVar, envVars2 []v1.EnvVar) string {
	for _, envVar := range envVars {
		for _, existingEnvVar := range envVars2 {
			if existingEnvVar.Name == envVar.Name {
				return envVar.Name
			}
		}
	}
	return ""
}

// GetSupervisorPath returns the appropriate supervisor path
func (service *Service) GetSupervisorPath() string {
	return fmt.Sprintf("%s/%s", VolumePath, SupervisorName)
}

// HasFederationMembers checks if the service defines federation members.
func (service *Service) HasFederationMembers() bool {
	return service.Federation != nil && len(service.Federation.Members) > 0

}

// GetExposedBasePath returns the OSCAR exposed-service base path or an empty string.
func (service *Service) GetExposedBasePath() string {

	if service == nil || len(service.Expose.APIPort) == 0 {
		return ""
	}
	return fmt.Sprintf("/system/services/%s/exposed", service.Name)
}

// UsesDNSRoute reports whether the service is exposed through a Gateway API
// HTTPRoute instead of a static NodePort.
func (service *Service) UsesDNSRoute(cfg *Config) bool {
	return service != nil &&
		cfg != nil &&
		strings.EqualFold(strings.TrimSpace(cfg.ExposedServicesRouteKind), HTTPROUTE) &&
		cfg.ExposedServicesUseSubdomainRoute &&
		(len(service.Expose.NodePort) == 0 || service.Expose.NodePort[0] == 0)
}

// GetVolumeName returns the logical managed volume name used by the service.
func (service *Service) GetVolumeName() string {
	if service == nil {
		return ""
	}
	if service.Volume == nil {
		return service.Name
	}
	if strings.TrimSpace(service.Volume.Name) != "" {
		return strings.TrimSpace(service.Volume.Name)
	}
	return service.Name
}

// GetVolumePVCName returns the backing PVC name for the managed volume.
func (service *Service) GetVolumePVCName() string {
	return service.GetVolumeName()
}

// CreatesManagedVolume reports whether the service requests creation of a new managed volume.
func (service *Service) CreatesManagedVolume() bool {
	return service != nil && service.Volume != nil && strings.TrimSpace(service.Volume.Size) != ""
}

// UsesManagedVolume reports whether the service attaches a managed volume.
func (service *Service) UsesManagedVolume() bool {
	return service != nil && service.Volume != nil
}

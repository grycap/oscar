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

package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/grycap/oscar/v4/pkg/backends/resources"
	"github.com/grycap/oscar/v4/pkg/resourcemanager"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	genericErrors "github.com/pkg/errors"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Variables used to configure jobs
var (
	// No retries
	backoffLimit int32
	// Don't restart jobs in order to keep logs
	restartPolicy = v1.RestartPolicyNever
	// command used for passing the event to faas-supervisor
	command   = []string{"/bin/sh"}
	jobLogger = log.New(os.Stdout, "[JOB-HANDLER] ", log.Flags())
)

const (
	SupervisorPath        = "./supervisor"
	NodeSelectorKey       = "kubernetes.io/hostname"
	MinIODefaultPath      = "/var/run/secrets/providers/minio.default"
	MinIOSecretVolumeName = "minio-user"
	MinIOSecretKeyName    = "accessKey"
	MinIOSecretValueName  = "secretKey"

	// Annotations for InterLink nodes
	InterLinkDNSPolicy          = "ClusterFirst"
	InterLinkRestartPolicy      = "OnFailure"
	InterLinkTolerationKey      = "virtual-node.interlink/no-schedule"
	InterLinkTolerationOperator = "Exists"

	DelegationHeader = "X-Delegated-Job-ID"
)

// MakeJobHandler godoc
// @Summary Invoke service asynchronously
// @Description Invoke a service asynchronously creating a Kubernetes Job.
// @Tags async
// @Accept json
// @Accept octet-stream
// @Param serviceName path string true "Service name"
// @Param payload body string false "Event payload"
// @Success 201 {string} string "Created"
// @Success 204 {string} string "No Content"
// @Failure 401 {string} string "Unauthorized"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Security BearerAuth
// @Router /job/{serviceName} [post]
func MakeJobHandler(cfg *types.Config, backendQuota types.QuotaBackend, back types.ServerlessBackend, rm resourcemanager.ResourceManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var service *types.Service
		var podSpec *v1.PodSpec
		var serviceNamespace string
		serviceList, err := back.ListServicesByName(c.Param("serviceName"), "")
		if err != nil {
			// Check if error is caused because the service is not found
			if errors.IsNotFound(err) || errors.IsGone(err) {
				c.Status(http.StatusNotFound)
			} else {
				c.String(http.StatusInternalServerError, err.Error())
			}
			return
		}

		// Check auth token
		authHeader := c.GetHeader("Authorization")
		splitToken := strings.Split(authHeader, "Bearer ")
		if len(splitToken) != 2 {
			c.Status(http.StatusUnauthorized)
			return
		}

		// Check if reqToken is the service token
		var uidFromToken string
		isStorageWebhook := false
		var minIOSecretKey string
		rawToken := strings.TrimSpace(splitToken[1])
		if len(rawToken) == tokenLength {
			for _, serviceIter := range serviceList {
				if hmac.Equal([]byte(rawToken), []byte(serviceIter.Token)) {
					service = serviceIter
					break
				}
				if cfg.MinIOProvider != nil && cfg.MinIOProvider.SecretKey != "" && hmac.Equal([]byte(rawToken), []byte(webhookToken(serviceIter.Name, serviceIter.Token, cfg.MinIOProvider.SecretKey))) {
					service = serviceIter
					isStorageWebhook = true
					break
				}
			}
			if service == nil {
				c.Status(http.StatusUnauthorized)
				return
			}
			// Get podSpec from the service
			podSpec, serviceNamespace, err = getPodSpecNamespace(service, cfg)
			if err != nil {
				c.String(http.StatusInternalServerError, err.Error())
				return
			}
			// Use
			minIOSecretKey = service.Owner
		} else {
			//  If isn't service token check if it is an oidc token
			issuer, err := auth.GetIssuerFromToken(rawToken)
			if err != nil {
				c.String(http.StatusBadGateway, fmt.Sprintf("%v", err))
			}
			oidcManager := auth.ClusterOidcManagers[issuer]
			if oidcManager == nil {
				c.String(http.StatusBadRequest, fmt.Sprintf("Error getting oidc manager for issuer '%s'", issuer))
				return
			}

			ui, err := oidcManager.GetUserInfo(cfg, rawToken)
			if err != nil {
				c.String(http.StatusBadGateway, "unable to retrieve OIDC user info")
				return
			}
			if ui == nil {
				c.String(http.StatusBadGateway, "OIDC provider returned no user info")
				return
			}
			uidFromToken = ui.Subject
			uid := auth.FormatUID(uidFromToken)
			c.Set("uidOrigin", uid)
			c.Next()

			service, err = selectService(c, serviceList)
			if err != nil {
				if err.Error() == errServiceNotFound {
					c.Status(http.StatusNotFound)
				} else {
					c.String(http.StatusBadRequest, err.Error())
				}
				return
			}
			// Get podSpec from the service
			podSpec, serviceNamespace, err = getPodSpecNamespace(service, cfg)
			if err != nil {
				c.String(http.StatusInternalServerError, err.Error())
				return
			}
			if len(uid) > 62 {
				uid = uid[:62]
			}
			service.Labels[types.JobOwnerExecutionAnnotation] = uid
			if !oidcManager.IsAuthorisedWithUserInfo(rawToken, ui) {
				c.Status(http.StatusUnauthorized)
				return
			}

			if !oidcManager.UserInOneGroup(ui, cfg) {
				c.String(http.StatusUnauthorized, "this user isn't enrrolled on the vo: %v", service.VO)
				return
			}
			mc := auth.NewMultitenancyConfig(back.GetKubeClientset(), cfg.OIDCSubject)
			if !mc.UserExists(uidFromToken) {
				c.String(http.StatusForbidden, fmt.Sprintf("MinIO user not provisioned for %s; submit a direct request first", uidFromToken))
				return
			}
		}
		// Add secrets as environment variables if defined
		if utils.SecretExists(service.Name, serviceNamespace, back.GetKubeClientset()) {
			podSpec.Containers[0].EnvFrom = []v1.EnvFromSource{
				{
					SecretRef: &v1.SecretEnvSource{
						LocalObjectReference: v1.LocalObjectReference{
							Name: service.Name,
						},
					},
				},
			}
		}
		if service.Synchronous.Mode == types.SynchronousHTTP && service.Script == "" {
			c.String(http.StatusBadRequest, "asynchronous invocation requires a script")
			return
		}
		// Get the event from request body
		eventBytes, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.String(http.StatusInternalServerError, err.Error())
			return
		}
		if strings.EqualFold(strings.TrimSpace(cfg.ObjectStorageType), types.ObjectStorageRustFS) {
			eventBytes = rewriteRustFSEventSource(eventBytes)
		}
		if isStorageWebhook {
			matches, filterErr := storageEventMatchesInputFilters(eventBytes, service.Input)
			if filterErr != nil {
				c.String(http.StatusBadRequest, "invalid storage event: "+filterErr.Error())
				return
			}
			if !matches {
				// Acknowledge filtered notifications so the storage provider does not retry them.
				c.Status(http.StatusNoContent)
				return
			}
		}

		c.Set("eventBytes", eventBytes)

		// Check if it has the MinIO event format
		requestUserUID, sourceIPAddress, err := decodeEventBytes(eventBytes)
		if err != nil {
			// Check if the request was made with OIDC token to get user UID
			if uidFromToken != "" {
				minIOSecretKey = uidFromToken
				c.Set("uidOrigin", uidFromToken)
			} else {
				// Set as nil string if unable to get an UID
				jobLogger.Println("WARNING:", err)
				c.Set("uidOrigin", "nil")
			}
		} else {
			// The body cannot choose credentials for a service-token or OIDC
			// invocation. Only the separate webhook credential attests its principal.
			if !isStorageWebhook {
				caller := uidFromToken
				if caller == "" {
					caller = service.Owner
				}
				if requestUserUID != caller {
					c.Status(http.StatusForbidden)
					return
				}
			}
			if service.Labels == nil {
				service.Labels = make(map[string]string)
			}
			uid := auth.FormatUID(requestUserUID)
			if len(uid) > 62 {
				uid = uid[:62]
			}
			service.Labels[types.JobOwnerExecutionAnnotation] = uid
			c.Set("IPAddress", sourceIPAddress)
			c.Set("uidOrigin", requestUserUID)
			minIOSecretKey = requestUserUID
		}

		if fileName, ok := invokedFileName(eventBytes); ok {
			if service.Labels == nil {
				service.Labels = make(map[string]string)
			}
			service.Labels[types.JobFileNameHashLabel] = fileName
		}

		if minIOSecretKey == "" {
			minIOSecretKey = service.Owner
		}
		auth.SetMetricsServiceContext(c, service.Name, serviceNamespace)

		if minIOSecretKey == service.Owner {
			minIOSecretKey = "minio"
		}

		secretName := auth.FormatUID(minIOSecretKey)
		originSecretName, err := ensureOriginMinIODefaultSecretIfNeeded(c, cfg, service, serviceNamespace, back.GetKubeClientset(), authHeader)
		if err != nil {
			c.String(http.StatusInternalServerError, err.Error())
			return
		}
		if originSecretName != "" {
			secretName = originSecretName
		} else {
			if err := ensureMinIOSecret(back.GetKubeClientset(), minIOSecretKey, serviceNamespace); err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring credentials for user %s: %v", minIOSecretKey, err))
				return
			}
		}

		c.Next()

		// Mount user MinIO credentials
		podSpec.Volumes = append(podSpec.Volumes, v1.Volume{
			Name: MinIOSecretVolumeName,
			VolumeSource: v1.VolumeSource{
				Secret: &v1.SecretVolumeSource{
					SecretName: secretName,
				},
			},
		})

		podSpec.Containers[0].VolumeMounts = append(podSpec.Containers[0].VolumeMounts, v1.VolumeMount{
			Name:      MinIOSecretVolumeName,
			ReadOnly:  true,
			MountPath: MinIODefaultPath,
		})

		if err := configureDelegatedMinIOProvider(c, serviceNamespace, service, podSpec, back.GetKubeClientset(), authHeader); err != nil {
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		// Initialize event envVar and args var
		var event v1.EnvVar
		var args []string

		if types.IsInterLinkService(service, cfg) {
			command, event, args = types.SetInterlinkJob(podSpec, service, cfg, eventBytes)
		} else {

			if service.Mount.Provider != "" {
				args = []string{"-c", fmt.Sprintf("echo $%s | %s", types.EventVariable, service.GetSupervisorPath()) + ";echo \"I finish\" > /tmpfolder/finish-file;"}
				resources.SetMount(podSpec, *service, cfg)
			} else {
				args = []string{"-c", fmt.Sprintf("echo $%s | %s", types.EventVariable, service.GetSupervisorPath())}
			}

			event = v1.EnvVar{
				Name:  types.EventVariable,
				Value: string(eventBytes),
			}
		}

		//extract delegation header
		delegateUID := c.GetHeader(DelegationHeader)
		var jobUUID string

		if delegateUID != "" {
			jobUUID = delegateUID
			delegateFrom := c.GetHeader("X-Delegated-From")
			jobLogger.Printf("Creating job \"%s\" delegated from cluster \"%s\" ", jobUUID, delegateFrom)

		} else {

			serviceNameLenght := len(service.Name)
			serviceName := service.Name
			jobUUID = uuid.New().String()

			if serviceNameLenght >= 25 {
				serviceName = serviceName[:16]
			}
			jobUUID = serviceName + "-" + jobUUID
			jobLogger.Printf("Creating job \"%s\". ", jobUUID)

		}

		// Make JOB_UUID envVar
		jobUUIDVar := v1.EnvVar{
			Name:  types.JobUUIDVariable,
			Value: jobUUID,
		}

		// Make RESOURCE_ID envVar
		resourceIDVar := v1.EnvVar{
			Name: "RESOURCE_ID",
			ValueFrom: &v1.EnvVarSource{
				FieldRef: &v1.ObjectFieldSelector{
					FieldPath: "spec.nodeName",
				},
			},
		}

		// Add podSpec variables
		podSpec.RestartPolicy = restartPolicy
		for i, c := range podSpec.Containers {
			if c.Name == types.ContainerName {
				podSpec.Containers[i].Command = command
				podSpec.Containers[i].Args = args
				podSpec.Containers[i].Env = append(podSpec.Containers[i].Env, event)
				podSpec.Containers[i].Env = append(podSpec.Containers[i].Env, jobUUIDVar)
				podSpec.Containers[i].Env = append(podSpec.Containers[i].Env, resourceIDVar)
			}
		}

		// Delegate job if can't be scheduled and has defined replicas
		if rm != nil && service.HasFederationMembers() {
			uid, _ := auth.GetUIDFromContext(c)
			//Get local quota
			quota, e := FetchQuota(c.Request.Context(), cfg, backendQuota, uid)
			localQuota := true
			if e != nil {
				fmt.Println(e)
			} else {
				//Check for quota availability at the local cluster
				localQuota = isQuota(quota, service)

			}
			//Check local resource availability
			localResource := rm.IsSchedulable(podSpec.Containers[0].Resources)

			if !localResource || !localQuota {
				authHeader := c.GetHeader("Authorization")

				err := resourcemanager.DelegateJob(service, event.Value, jobUUID, authHeader, resourcemanager.ResourceManagerLogger, cfg, back.GetKubeClientset())
				if err == nil {
					// TODO: check if another status code suits better
					c.Status(http.StatusCreated)
					return
				}
				jobLogger.Printf("unable to delegate job. Error: %v\n", err)
			}
		}

		// Create job definition
		ttl := int32(cfg.TTLJob) // #nosec
		suspend := service.Owner != types.DefaultOwner && cfg.KueueEnable

		job := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				// UUID used as a name for jobs
				// To filter jobs by service name use the label "oscar_service"
				Name:        jobUUID,
				Namespace:   serviceNamespace,
				Labels:      service.Labels,
				Annotations: service.Annotations,
			},
			Spec: batchv1.JobSpec{
				Suspend:                 &suspend,
				BackoffLimit:            &backoffLimit,
				TTLSecondsAfterFinished: &ttl,
				Template: v1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Labels:      service.Labels,
						Annotations: service.Annotations,
					},
					Spec: *podSpec,
				},
			},
		}

		// Add ReScheduler label if there are replicas defined and the cfg.ReSchedulerEnable is true
		if service.HasFederationMembers() && cfg.ReSchedulerEnable {
			if service.Federation != nil && service.Federation.ReschedulerThreshold != 0 {
				job.Labels[types.ReSchedulerLabelKey] = strconv.Itoa(service.Federation.ReschedulerThreshold)
			} else {
				job.Labels[types.ReSchedulerLabelKey] = strconv.Itoa(cfg.ReSchedulerThreshold)
			}
		}

		// Point the job to the service's LocalQueue so Kueue can admit it.
		if service.Owner != types.DefaultOwner && cfg.KueueEnable {
			if job.Labels == nil {
				job.Labels = make(map[string]string)
			}
			if job.Annotations == nil {
				job.Annotations = make(map[string]string)
			}
			job.Labels["kueue.x-k8s.io/queue-name"] = utils.BuildLocalQueueName(service.Name)
		}

		_, err = back.GetKubeClientset().BatchV1().Jobs(serviceNamespace).Create(context.TODO(), job, metav1.CreateOptions{})
		if err != nil {
			c.String(http.StatusInternalServerError, err.Error())
			return
		}
		c.Status(http.StatusCreated)
	}
}

// storageEventMatchesInputFilters applies service input key filters to S3 events.
// Prefixes are ORed against the object's basename; suffixes are ORed against the full key.
// The two groups are ANDed. Empty groups impose no restriction; input configs are alternatives.
func storageEventMatchesInputFilters(eventBytes []byte, inputs []types.StorageIOConfig) (bool, error) {
	if len(inputs) == 0 {
		return true, nil
	}
	var event struct {
		Records []struct {
			EventSource string `json:"eventSource"`
			S3          struct {
				Object struct {
					Key string `json:"key"`
				} `json:"object"`
			} `json:"s3"`
		} `json:"Records"`
	}
	if err := json.Unmarshal(eventBytes, &event); err != nil {
		return false, err
	}
	for _, record := range event.Records {
		if !strings.EqualFold(strings.TrimSpace(record.EventSource), "minio:s3") {
			continue
		}
		key, err := url.QueryUnescape(record.S3.Object.Key)
		if err != nil {
			return false, fmt.Errorf("decode object key: %w", err)
		}
		baseName := path.Base(key)
		for _, input := range inputs {
			prefixMatch := len(input.Prefix) == 0
			for _, prefix := range input.Prefix {
				if strings.HasPrefix(baseName, prefix) {
					prefixMatch = true
					break
				}
			}
			suffixMatch := len(input.Suffix) == 0
			for _, suffix := range input.Suffix {
				if strings.HasSuffix(key, suffix) {
					suffixMatch = true
					break
				}
			}
			if prefixMatch && suffixMatch {
				return true, nil
			}
		}
	}
	// Non-S3 payloads retain the existing invocation behavior.
	if len(event.Records) == 0 {
		return true, nil
	}
	for _, record := range event.Records {
		if !strings.EqualFold(strings.TrimSpace(record.EventSource), "minio:s3") {
			return true, nil
		}
	}
	return false, nil
}

// Function to rewrite the eventSource field in MinIO events generated by RustFS
// to be compatible with faas-supervisor expectations. RustFS uses "rustfs:s3"
// as the event source, while faas-supervisor expects "minio:s3". This function
// checks for the presence of "rustfs:s3" in the event source and rewrites it
// to "minio:s3" if found. We can remove this function once faas-supervisor is updated
// to support RustFS events.
func rewriteRustFSEventSource(eventBytes []byte) []byte {
	var event map[string]interface{}
	if err := json.Unmarshal(eventBytes, &event); err != nil {
		return eventBytes
	}
	records, ok := event["Records"].([]interface{})
	if !ok {
		return eventBytes
	}
	changed := false
	for _, rawRecord := range records {
		record, ok := rawRecord.(map[string]interface{})
		if !ok {
			continue
		}
		eventSource, _ := record["eventSource"].(string)
		if strings.EqualFold(strings.TrimSpace(eventSource), "rustfs:s3") {
			record["eventSource"] = "minio:s3"
			changed = true
		}
	}
	if !changed {
		return eventBytes
	}
	rewritten, err := json.Marshal(event)
	if err != nil {
		return eventBytes
	}
	return rewritten
}

func invokedFileName(eventBytes []byte) (string, bool) {
	var event struct {
		Records []struct {
			EventSource string `json:"eventSource"`
			S3          struct {
				Object struct {
					Key string `json:"key"`
				} `json:"object"`
			} `json:"s3"`
		} `json:"Records"`
	}
	if err := json.Unmarshal(eventBytes, &event); err != nil {
		return "", false
	}
	for _, record := range event.Records {
		if !strings.EqualFold(strings.TrimSpace(record.EventSource), "minio:s3") {
			continue
		}
		key, err := url.QueryUnescape(record.S3.Object.Key)
		if err != nil {
			return "", false
		}
		fileName := path.Base(strings.TrimSpace(key))
		if fileName == "" || fileName == "." {
			return "", false
		}
		//hash := sha1.Sum([]byte(fileName))
		hash := sha256.Sum224([]byte(fileName))
		return hex.EncodeToString(hash[:]), true
	}
	return "", false
}

type configForUser struct {
	MinIOProvider *types.MinIOProvider `json:"minio_provider"`
}

// webhookToken is scoped to one service and never exposed with the service FDL.
// The object-storage administrator configures it as the notification auth_token.
func webhookToken(name, serviceToken, serverSecret string) string {
	mac := hmac.New(sha256.New, []byte(serverSecret))
	mac.Write([]byte("oscar-storage-webhook-v1\x00" + name + "\x00" + serviceToken))
	return hex.EncodeToString(mac.Sum(nil))
}

func decodeEventBytes(eventBytes []byte) (string, string, error) {

	defer func() {
		// recover from panic, if one occurs
		if r := recover(); r != nil {
			jobLogger.Println("Recovered from panic:", r)
		}
	}()
	// Extract user UID from MinIO event
	var decoded map[string]interface{}
	if err := json.Unmarshal(eventBytes, &decoded); err != nil {
		return "", "", err
	}

	if records, panicErr := decoded["Records"].([]interface{}); panicErr {
		r := records[0].(map[string]interface{})

		eventInfo := r["requestParameters"].(map[string]interface{})
		uid := eventInfo["principalId"]
		sourceIPAddress := eventInfo["sourceIPAddress"]

		return uid.(string), sourceIPAddress.(string), nil
	} else {
		return "", "", genericErrors.New("Failed to decode records")
	}

}

func ensureOriginMinIODefaultSecretIfNeeded(c *gin.Context, cfg *types.Config, service *types.Service, serviceNamespace string, kubeClientset kubernetes.Interface, authHeader string) (string, error) {
	if service == nil || service.StorageProviders == nil || service.StorageProviders.MinIO == nil {
		return "", nil
	}
	defaultProvider, ok := service.StorageProviders.MinIO[types.DefaultProvider]
	if !ok || defaultProvider == nil {
		return "", nil
	}
	if cfg == nil || cfg.MinIOProvider == nil {
		return "", nil
	}
	if strings.TrimSpace(defaultProvider.Endpoint) == "" || defaultProvider.Endpoint == cfg.MinIOProvider.Endpoint {
		return "", nil
	}
	if service.Annotations == nil {
		return "", nil
	}
	originClusterID := strings.TrimSpace(service.Annotations[types.OriginClusterAnnotation])
	if originClusterID == "" {
		return "", nil
	}
	if service.Clusters == nil {
		return "", nil
	}
	cluster, ok := service.Clusters[originClusterID]
	if !ok {
		return "", fmt.Errorf("origin cluster %q not defined in service clusters", originClusterID)
	}
	originEndpoint := strings.TrimSpace(cluster.Endpoint)
	if originEndpoint == "" {
		return "", fmt.Errorf("origin cluster %q endpoint is empty", originClusterID)
	}

	minIOProvider, err := fetchMinIOProvider(originEndpoint, authHeader, cluster.SSLVerify)
	if err != nil {
		return "", fmt.Errorf("error fetching origin MinIO credentials: %v", err)
	}
	if minIOProvider.AccessKey == "" || minIOProvider.SecretKey == "" {
		return "", fmt.Errorf("origin MinIO credentials are empty for cluster %q", originClusterID)
	}

	uidOrigin, _ := c.Get("uidOrigin")
	uid, _ := uidOrigin.(string)
	uid = strings.TrimSpace(uid)
	if uid == "" || uid == "nil" {
		return "", fmt.Errorf("origin user id is missing for delegated job")
	}

	secretName := fmt.Sprintf("%s-origin-minio-%s", auth.FormatUID(uid), sanitizeSecretSuffix(originClusterID))
	if err := upsertMinIOProviderSecret(kubeClientset, serviceNamespace, secretName, minIOProvider); err != nil {
		return "", err
	}

	return secretName, nil
}

func configureDelegatedMinIOProvider(c *gin.Context, serviceNamespace string, service *types.Service, podSpec *v1.PodSpec, kubeClientset kubernetes.Interface, authHeader string) error {
	providerType, providerID, ok := parseDelegatedStorageProvider(c)
	if !ok || providerType != types.MinIOName || providerID == types.DefaultProvider {
		return nil
	}
	if service == nil || service.Clusters == nil {
		return nil
	}
	cluster, ok := service.Clusters[providerID]
	if !ok {
		return nil
	}
	endpoint := strings.TrimSpace(cluster.Endpoint)
	if endpoint == "" {
		return nil
	}

	minIOProvider, err := fetchMinIOProvider(endpoint, authHeader, cluster.SSLVerify)
	if err != nil {
		return err
	}
	if minIOProvider.AccessKey == "" || minIOProvider.SecretKey == "" {
		return fmt.Errorf("origin MinIO credentials are empty for provider %q", providerID)
	}

	if service.StorageProviders == nil {
		service.StorageProviders = &types.StorageProviders{}
	}
	if service.StorageProviders.MinIO == nil {
		service.StorageProviders.MinIO = map[string]*types.MinIOProvider{}
	}
	if _, ok := service.StorageProviders.MinIO[providerID]; !ok {
		providerCopy := *minIOProvider
		providerCopy.AccessKey = ""
		providerCopy.SecretKey = ""
		service.StorageProviders.MinIO[providerID] = &providerCopy
	}

	secretName := buildMinIOProviderSecretName(c, providerID)
	if secretName == "" {
		return fmt.Errorf("unable to build MinIO secret name for provider %q", providerID)
	}

	if err := upsertMinIOProviderSecret(kubeClientset, serviceNamespace, secretName, minIOProvider); err != nil {
		return err
	}

	volumeName := fmt.Sprintf("minio-provider-%s", sanitizeSecretSuffix(providerID))
	podSpec.Volumes = append(podSpec.Volumes, v1.Volume{
		Name: volumeName,
		VolumeSource: v1.VolumeSource{
			Secret: &v1.SecretVolumeSource{
				SecretName: secretName,
			},
		},
	})
	podSpec.Containers[0].VolumeMounts = append(podSpec.Containers[0].VolumeMounts, v1.VolumeMount{
		Name:      volumeName,
		ReadOnly:  true,
		MountPath: fmt.Sprintf("/var/run/secrets/providers/minio.%s", providerID),
	})

	return nil
}

func parseDelegatedStorageProvider(c *gin.Context) (string, string, bool) {
	eventBytes, ok := c.Get("eventBytes")
	if !ok {
		return "", "", false
	}
	raw, ok := eventBytes.([]byte)
	if !ok || len(raw) == 0 {
		return "", "", false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", false
	}
	rawProvider, ok := payload["storage_provider"].(string)
	if !ok {
		return "", "", false
	}
	rawProvider = strings.TrimSpace(rawProvider)
	if rawProvider == "" {
		return "", "", false
	}
	parts := strings.SplitN(rawProvider, types.ProviderSeparator, 2)
	providerType := strings.ToLower(strings.TrimSpace(parts[0]))
	providerID := types.DefaultProvider
	if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
		providerID = strings.TrimSpace(parts[1])
	}
	return providerType, providerID, true
}

func fetchMinIOProvider(originEndpoint string, authHeader string, sslVerify bool) (*types.MinIOProvider, error) {
	targetURL, err := url.Parse(originEndpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid origin endpoint %q: %v", originEndpoint, err)
	}
	targetURL.Path = path.Join(targetURL.Path, "system", "config")
	req, err := http.NewRequest(http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(authHeader) != "" {
		req.Header.Set("Authorization", authHeader)
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: !sslVerify}, // #nosec G402
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   time.Second * 20,
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("origin /system/config returned status %d", res.StatusCode)
	}
	var cfgResp configForUser
	if err := json.NewDecoder(res.Body).Decode(&cfgResp); err != nil {
		return nil, err
	}
	if cfgResp.MinIOProvider == nil {
		return nil, fmt.Errorf("origin /system/config did not include minio_provider")
	}
	return cfgResp.MinIOProvider, nil
}

func buildMinIOProviderSecretName(c *gin.Context, providerID string) string {
	uidOrigin, _ := c.Get("uidOrigin")
	uid, _ := uidOrigin.(string)
	uid = strings.TrimSpace(uid)
	if uid == "" || uid == "nil" {
		return ""
	}
	return fmt.Sprintf("%s-minio-%s", auth.FormatUID(uid), sanitizeSecretSuffix(providerID))
}

func sanitizeSecretSuffix(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= '0' && r <= '9':
			return r
		case r == '-' || r == '.':
			return r
		default:
			return '-'
		}
	}, value)
	value = strings.Trim(value, "-.")
	if value == "" {
		return "provider"
	}
	return value
}

func upsertMinIOProviderSecret(kubeClientset kubernetes.Interface, namespace string, secretName string, minioProvider *types.MinIOProvider) error {
	if namespace == "" {
		return fmt.Errorf("namespace is empty")
	}
	secretData := map[string]string{
		MinIOSecretKeyName:   minioProvider.AccessKey,
		MinIOSecretValueName: minioProvider.SecretKey,
	}
	if utils.SecretExists(secretName, namespace, kubeClientset) {
		return utils.UpdateSecretData(secretName, namespace, secretData, kubeClientset)
	}
	return utils.CreateSecret(secretName, namespace, secretData, kubeClientset)
}

func ensureMinIOSecret(kubeClientset kubernetes.Interface, uid, namespace string) error {
	if namespace == "" || namespace == auth.ServicesNamespace {
		return nil
	}
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil
	}

	secretName := auth.FormatUID(uid)
	if _, err := kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{}); err == nil {
		return nil
	} else if !errors.IsNotFound(err) {
		return err
	}

	baseSecret, err := kubeClientset.CoreV1().Secrets(auth.ServicesNamespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		return err
	}

	newSecret := &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        secretName,
			Namespace:   namespace,
			Labels:      map[string]string{},
			Annotations: map[string]string{},
		},
		Data: map[string][]byte{},
		Type: baseSecret.Type,
	}

	for k, v := range baseSecret.Data {
		if v != nil {
			copied := make([]byte, len(v))
			copy(copied, v)
			newSecret.Data[k] = copied
		} else {
			newSecret.Data[k] = nil
		}
	}
	for k, v := range baseSecret.Labels {
		newSecret.Labels[k] = v
	}
	for k, v := range baseSecret.Annotations {
		newSecret.Annotations[k] = v
	}

	if _, err := kubeClientset.CoreV1().Secrets(namespace).Create(context.TODO(), newSecret, metav1.CreateOptions{}); err != nil && !errors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

func getPodSpecNamespace(service *types.Service, cfg *types.Config) (*v1.PodSpec, string, error) {

	// Get podSpec from the service
	podSpec, err := service.ToPodSpec(cfg)
	if err != nil {
		return nil, "", err
	}
	serviceNamespace := service.Namespace
	if serviceNamespace == "" {
		serviceNamespace = cfg.ServicesNamespace
	}
	return podSpec, serviceNamespace, nil
}

func isQuota(quota *types.QuotaResponse, service *types.Service) bool {
	if quota.Resources["cpu"].Max == 0 || quota.Resources["memory"].Max == 0 {
		//Quota defined at zero
		return true
	}
	serviceCPU, _ := strconv.ParseFloat(service.CPU, 64)
	serviceRAM, _ := resource.ParseQuantity(service.Memory)

	quota_cpu_schedulable := float64(quota.Resources["cpu"].Max - quota.Resources["cpu"].Used)
	dist_cpu_quota := quota_cpu_schedulable - (1000 * serviceCPU)

	quota_mem_schedulable := float64(quota.Resources["memory"].Max - quota.Resources["memory"].Used)
	dist_mem_quota := quota_mem_schedulable - float64(serviceRAM.Value())

	if dist_cpu_quota >= 0 && dist_mem_quota >= 0 {
		//Availability quotas in local cluster
		return true
	} else {
		//No Availability quotas in local cluster
		return false
	}
}

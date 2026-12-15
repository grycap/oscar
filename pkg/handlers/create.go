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
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/grycap/cdmi-client-go"
	objectstorage "github.com/grycap/oscar/v4/pkg/backends/object_storage"
	"github.com/grycap/oscar/v4/pkg/backends/resources"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
)

const (
	defaultMemory   = "256Mi"
	defaultCPU      = "0.2"
	defaultLogLevel = "INFO"
	createPath      = "/system/services"
)

var errInput = errors.New("unrecognized input (valid inputs are MinIO and dCache)")

// Custom logger
var createLogger = log.New(os.Stdout, "[CREATE-HANDLER] ", log.Flags())

// MakeCreateHandler godoc
// @Summary Create service
// @Description Create a new OSCAR service definition.
// @Tags services
// @Accept json
// @Produce json
// @Param service body types.Service true "Service definition"
// @Success 201 {string} string "Created"
// @Failure 400 {string} string "Bad Request"
// @Failure 401 {string} string "Unauthorized"
// @Failure 422 {string} string "Unprocessable Entity (insufficient cluster CPU)"
// @Failure 507 {string} string "Insufficient Storage (insufficient cluster memory)"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/services [post]
func MakeCreateHandler(cfg *types.Config, kubeClientset kubernetes.Interface, back types.ServerlessBackend) gin.HandlerFunc {
	return func(c *gin.Context) {
		var service types.Service
		isAdminUser := false
		authHeader := c.GetHeader("Authorization")
		//Error creating the service: Service.serving.knative.dev "cowsay-s" is invalid: metadata.labels:
		//  Invalid value: "platform-access:vo.ai4eosc.eu": a valid label must be an empty string or
		// consist of alphanumeric characters, '-', '_' or '.', and must start and end with an alphanumeric character
		// (e.g. 'MyValue',  or 'my_value',  or '12345', regex used for validation is '(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])?')
		if err := c.ShouldBindJSON(&service); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}
		if service.Synchronous.Mode == types.SynchronousHTTP && cfg.ServerlessBackend != types.KnativeBackend {
			c.String(http.StatusBadRequest, "synchronous HTTP mode requires the Knative backend")
			return
		}

		// Validate the service specification (including KServe configuration if present)
		if err := validateServiceCreation(&service, cfg); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}
		if len(strings.Split(authHeader, "Bearer")) == 1 {
			isAdminUser = true
			service.Owner = types.DefaultOwner
			createLogger.Printf("Creating service '%s' for user '%s'", service.Name, service.Owner)
		} else if service.Namespace != "" {
			c.String(http.StatusBadRequest, "namespace cannot be specified by non-admin users")
			return
		}
		rawInput := cloneStorageIOConfigs(service.Input)
		rawOutput := cloneStorageIOConfigs(service.Output)
		if err := normalizeStoragePaths(&service); err != nil {
			c.String(http.StatusBadRequest, err.Error())
			return
		}
		service.AllowedUsers = sanitizeUsers(service.AllowedUsers)
		service.Script = utils.NormalizeLineEndings(service.Script)

		// Check service values and set defaults
		checkValues(&service, cfg)

		// Reject the request before creating any resource when the cluster
		// could never provide the CPU or memory requested by the service.
		if status, msg := checkServiceClusterResources(c.Request.Context(), kubeClientset, &service); status != 0 {
			createLogger.Printf("service %s rejected: %s", service.Name, msg)
			c.String(status, msg)
			return
		}
		if err := utils.ValidateVolumeConfig(service.Name, service.Volume); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}
		// Check if users in allowed_users have a MinIO associated user
		objectStorageIAM, objectStorageIAMErr := objectstorage.MakeObjectStorageIAM(cfg)

		// Service is created by an EGI user
		var uid string
		var err error
		var mc *auth.MultitenancyConfig
		var minIOQuota *types.MinIOQuotaUpdate
		namespace := cfg.ServicesNamespace
		if !isAdminUser {
			uid, err = auth.GetUIDFromContext(c)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintln(err))
				return
			}
			if uid == "" {
				c.String(http.StatusInternalServerError, fmt.Sprintln("Couldn't find user identification"))
				return
			}
			// Set UID from owner
			service.Owner = uid
			createLogger.Printf("Creating service '%s' for user '%s'", service.Name, service.Owner)

			mc, err = auth.GetMultitenancyConfigFromContext(c)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintln(err))
				return
			}

			full_uid := auth.FormatUID(uid)
			// Check if the service VO is present on the cluster VO's and if the user creating the service is enrrolled in such
			if service.VO != "" {
				for _, vo := range cfg.OIDCGroups {
					if vo == service.VO {
						err := checkIdentity(cfg, &service, authHeader)
						if err != nil {
							c.String(http.StatusBadRequest, fmt.Sprintln(err))
							return
						}
						break
					}
				}
			} else {
				if len(cfg.OIDCGroups) != 0 {
					var notFound = true
					for _, vo := range cfg.OIDCGroups {
						service.VO = vo
						err := checkIdentity(cfg, &service, authHeader)
						if err == nil {
							notFound = false
							break
						}
					}
					if notFound {
						c.String(http.StatusBadRequest, fmt.Sprintln("service must be part of one of the following VO: ", cfg.OIDCGroups))
						return
					}

				}
			}

			ownerOnList := false
			namespace, err = utils.EnsureUserNamespace(c.Request.Context(), back.GetKubeClientset(), cfg, uid)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring namespace for user %s: %v", uid, err))
				return
			}
			if err := mc.EnsureSecretInNamespace(uid, namespace); err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring credentials for user %s: %v", uid, err))
				return
			}

			if len(service.AllowedUsers) > 0 && strings.ToUpper(service.IsolationLevel) == types.IsolationLevelUser {
				for _, in := range service.Input {
					_, provName := getProviderInfo(in.Provider)

					// Only allow input from MinIO and dCache
					if provName == types.MinIOName {
						path := strings.Trim(in.Path, "/")
						splitPath := strings.SplitN(path, "/", 2)
						// If AllowedUsers is empty don't add uid
						service.Labels["uid"] = full_uid[:10]
						var userBucket string
						for _, u := range service.AllowedUsers {
							// Check if the uid's from allowed_users have and asociated MinIO user
							// and create it if not
							if !mc.UserExists(u) {
								sk, _ := auth.GenerateRandomKey(8)
								if objectStorageIAMErr != nil {
									log.Printf("error creating object-storage IAM client: %v", objectStorageIAMErr)
									continue
								}
								cmuErr := objectStorageIAM.CreateUser(c.Request.Context(), u, sk)
								if cmuErr != nil {
									log.Printf("error creating object-storage user for user %s: %v", u, cmuErr)
								}
								csErr := mc.CreateSecretForOIDC(u, sk)
								if csErr != nil {
									log.Printf("error creating secret for user %s: %v", u, csErr)
								}
							}
							// Fill the list of private buckets to be used on users buckets isolation
							// Check the uid of the owner is on the allowed_users list
							if u == service.Owner {
								ownerOnList = true
							}
							// Fill the list of private buckets to create
							userBucket = splitPath[0] + "-" + u[:10]
							service.BucketList = append(service.BucketList, userBucket)
							if err := mc.EnsureSecretInNamespace(u, namespace); err != nil {
								c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring credentials for user %s: %v", u, err))
								return
							}
						}

						if !ownerOnList {
							service.AllowedUsers = append(service.AllowedUsers, uid)
							service.BucketList = append(service.BucketList, splitPath[0]+"-"+uid[:10])
						}
					}
				}
			}
		}
		if !isAdminUser || service.Namespace == "" {
			service.Namespace = namespace
		}
		if !isAdminUser {
			if err := mc.EnsureSecretInNamespace(service.Owner, service.Namespace); err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring credentials for user %s: %v", service.Owner, err))
				return
			}
		}

		refreshToken := extractRefreshTokenSecret(&service)
		//log.Printf("extractRefreshTokenSecret: %s", refreshToken)
		if service.HasFederationMembers() && refreshToken == "" {
			c.String(http.StatusBadRequest, "refresh_token secret is required for federated services")
			return
		}
		if service.HasFederationMembers() {
			authErrors := utils.VerifyFederationAuth(&service, authHeader)
			if len(authErrors) > 0 {
				c.String(http.StatusUnauthorized, fmt.Sprintf("federation auth failed: %v", authErrors))
				return
			}
		}
		/*if refreshToken != "" {
			if err := upsertRefreshTokenSecret(&service, service.Namespace, refreshToken, back.GetKubeClientset()); err != nil {
				c.String(http.StatusInternalServerError, "Error creating refresh-token secret: %v", err)
				return
			}
		}*/

		utils.ApplyFederation(&service)

		if len(service.Environment.Secrets) > 0 {
			if utils.SecretExists(service.Name, service.Namespace, back.GetKubeClientset(), nil) {
				c.String(http.StatusConflict, "A secret with the given name already exists")
				return
			}
			utils.SecretDetectedPattern(service.Environment.Secrets, cfg, uid, back.GetKubeClientset(),
				map[string]string{
					"service":                      service.Name,
					"owner":                        service.Owner,
					"namespace":                    service.Namespace,
					"oscar.grycap.com/secret-type": "user",
				})
			secretsErr := utils.CreateSecret(service.Name, service.Namespace, service.Environment.Secrets, back.GetKubeClientset(),
				map[string]string{
					"service":                      service.Name,
					"owner":                        service.Owner,
					"namespace":                    service.Namespace,
					"oscar.grycap.com/secret-type": "user",
				})
			if secretsErr != nil {
				c.String(http.StatusConflict, "Error creating secrets for service: %v", secretsErr)
				return
			}

			// Empty the secrets content from the Configmap
			for secretKey := range service.Environment.Secrets {
				service.Environment.Secrets[secretKey] = ""
			}
		}

		if !isAdminUser && cfg.KueueEnable {
			if err := utils.EnsureKueueUserQueues(c.Request.Context(), cfg, service.Namespace, service.Owner, service.Name); err != nil {
				createLogger.Printf("error ensuring Kueue queues for service %s: %v\n", service.Name, err)
			}
			service.Labels["kueue.x-k8s.io/queue-name"] = utils.BuildLocalQueueName(service.Name)
			// At the moment check only for KServe service
			if service.IsModelServing() && !utils.VerifyWorkloadByResources(service, cfg) {
				if err := utils.DeleteKueueLocalQueue(context.TODO(), cfg, service.Namespace, service.Name); err != nil {
					createLogger.Printf("Error deleting Kueue local queue: %v", err)
				}
				c.String(http.StatusBadRequest, fmt.Sprintf("Error creating service %s: workload is NOT admitted", service.Name))
				return
			}
		}

		ownerName := "oscar"
		if !isAdminUser {
			ownerName = auth.GetUserNameFromContext(c)
			ownerName = utils.RemoveAccents(ownerName)
		}
		service.Labels["owner_name"] = strings.ReplaceAll(ownerName, " ", "_")
		if !isAdminUser && cfg.MinIOQuotaEnabled {
			minIOQuota, _, err = GetMinIOQuotaConfig(c.Request.Context(), cfg, back.GetKubeClientset(), uid)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("Error reading MinIO quota: %v", err))
				return
			}
			if minIOQuota != nil {
				if objectStorageIAMErr != nil {
					c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating MinIO admin client: %v", objectStorageIAMErr))
					return
				}
				// Hold the per-user bucket quota lock from the validation until
				// the service (and its buckets) have been created so concurrent
				// creations cannot all pass the count check and overtake the limit.
				// The lock is distributed (Kubernetes Lease) so it also serializes
				// across manager replicas.
				var lock *MinIOBucketQuotaLock
				defer func() {
					if releaseErr := ReleaseMinIOBucketQuota(c.Request.Context(), back.GetKubeClientset(), lock); releaseErr != nil {
						createLogger.Printf("Error releasing MinIO bucket quota lock for user %s: %v", uid, releaseErr)
					}
				}()
				lock, ok := AcquireMinIOBucketQuotaLockForRequest(c, back.GetKubeClientset(), cfg, uid, objectStorageIAM.GetClient(c.Request.Context()), minIOQuota, collectMinIOBucketCandidates(&service))
				if !ok {
					return
				}
			}
		}

		// Check if a service with the same name already exists in the cluster
		if exists, err := serviceWithSameNameExists(service.Name, back); err != nil {
			c.String(http.StatusInternalServerError, fmt.Sprintf("Error checking for existing service: %v", err))
			return
		} else if exists {
			c.String(http.StatusBadRequest, "A service with the provided name already exists")
			return
		}

		// Create service
		if err := back.CreateService(service); err != nil {
			// Check if error is caused because the service name provided already exists
			if k8sErrors.IsAlreadyExists(err) {
				if service.CreatesManagedVolume() {
					c.String(http.StatusConflict, "A managed volume with the provided name already exists")
				} else {
					c.String(http.StatusConflict, "A service with the provided name already exists")
				}
			} else if k8sErrors.IsNotFound(err) && service.Volume != nil {
				errDelete := back.DeleteService(service)
				if errDelete != nil {
					log.Printf("Error deleting service: %v\n", errDelete)
				}
				if service.CreatesManagedVolume() {
					c.String(http.StatusBadRequest, "Referenced volume size is not defined: Please add the volume size in service definition")
				} else {
					c.String(http.StatusBadRequest, "Referenced volume does not exist in the caller namespace")
				}
			} else {
				errDelete := back.DeleteService(service)
				if errDelete != nil {
					log.Printf("Error deleting service: %v\n", errDelete)
				}
				c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating the service: %v", err))
			}
			return
		}

		// Register minio webhook and restart the server
		if err := registerMinIOWebhook(service.Name, service.Token, cfg); err != nil {
			createLogger.Printf("Error registering MinIO webhook for service '%s': %v", service.Name, err)
			derr := back.DeleteService(service)
			if derr != nil {
				log.Printf("Error deleting service: %v\n", derr)
			}
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		buckets := []types.MinIOBucket{}
		if service.Annotations == nil || !strings.EqualFold(strings.TrimSpace(service.Annotations[types.FederationWorkerAnnotation]), "true") ||
			service.Federation == nil || !strings.EqualFold(strings.TrimSpace(service.Federation.Topology), "mesh") {
			if buckets, err = createBuckets(&service, cfg, objectStorageIAM.GetClient(c.Request.Context()), false, isAdminUser); err != nil {
				createLogger.Printf("Error creating buckets for service '%s': %v", service.Name, err)
				c.String(bucketCreationErrorStatus(err), err.Error())
				derr := back.DeleteService(service)
				if derr != nil {
					log.Printf("Error deleting service: %v\n", derr)
				}

				if !strings.Contains(err.Error(), " already exists") {
					bderr := deleteBuckets(&service, cfg, objectStorageIAM.GetClient(c.Request.Context()))
					if bderr != nil {
						log.Printf("Error deleting buckets: %v\n", bderr)
					}
				}
				return
			}
		}
		if len(buckets) > 0 {
			if service.Annotations != nil &&
				strings.EqualFold(strings.TrimSpace(service.Annotations[types.FederationWorkerAnnotation]), "true") &&
				service.Federation != nil &&
				strings.EqualFold(strings.TrimSpace(service.Federation.Topology), "mesh") {
				// Worker services should not manage origin buckets.
				goto skipBucketTags
			}
			for _, b := range buckets {
				// If not specified default visibility is PRIVATE
				if strings.ToLower(service.Visibility) == "" {
					b.Visibility = types.PRIVATE
				}
				if service.Owner != types.DefaultOwner {
					err := objectStorageIAM.GetClient(c.Request.Context()).SetPolicies(b)
					if err != nil {
						c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating the service: %v", err))
						return
					}
				}

				oldTags, _ := objectStorageIAM.GetClient(c.Request.Context()).GetTaggedMetadata(b.BucketName)
				// Bucket metadata for filtering
				// If bucket dont have already the tags, set them.
				if len(oldTags) == 0 {
					/*storageQuota := ""
					if minIOQuota != nil {
						storageQuota = minIOQuota.StoragePerBucket
					}*/
					tags := utils.BucketTags(b, ownerName)
					addServiceBucketTag(tags, service.Name)
					if err := objectStorageIAM.GetClient(c.Request.Context()).SetTags(b.BucketName, tags); err != nil {
						c.String(http.StatusBadRequest, fmt.Sprintf("Error tagging bucket: %v", err))
						return
					}
				}
				if minIOQuota != nil && minIOQuota.StoragePerBucket != "" {
					if err := objectStorageIAM.GetClient(c.Request.Context()).SetBucketStorageQuota(b.BucketName, minIOQuota.StoragePerBucket); err != nil {
						derr := back.DeleteService(service)
						if derr != nil {
							log.Printf("Error deleting service: %v\n", derr)
						}
						c.String(http.StatusInternalServerError, fmt.Sprintf("Error setting bucket quota: %v", err))
						return
					}
				}
			}
		}
	skipBucketTags:

		// Add Yunikorn queue if enabled
		if cfg.YunikornEnable {
			if err := utils.AddYunikornQueue(cfg, back.GetKubeClientset(), &service); err != nil {
				log.Println(err.Error())
			}
		}

		var federationErrors []error
		federated := service
		if service.HasFederationMembers() {
			if service.Annotations != nil &&
				strings.EqualFold(strings.TrimSpace(service.Annotations[types.FederationWorkerAnnotation]), "true") &&
				service.Federation != nil &&
				strings.EqualFold(strings.TrimSpace(service.Federation.Topology), "mesh") {
				goto skipFederationExpansion
			}
			federated.Input = rawInput
			federated.Output = rawOutput
			federationErrors = utils.ExpandFederation(&federated, authHeader, http.MethodPost, refreshToken)
		}
	skipFederationExpansion:

		if len(federationErrors) > 0 {
			rollbackErrors := utils.RollbackFederationCreate(&federated, authHeader)
			if err := back.DeleteService(service); err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("local rollback failed: %v", err))
			}
			if len(rollbackErrors) > 0 {
				c.String(http.StatusInternalServerError, fmt.Sprintf("Federation failed: %v; rollback errors: %v", federationErrors, rollbackErrors))
				return
			}
			c.String(http.StatusInternalServerError, fmt.Sprintf("Federation failed; rollback completed: %v", federationErrors))
			return
		}

		createLogger.Printf("%s | %v | %s | %s | %s", "POST", 200, createPath, service.Name, uid)
		c.Status(http.StatusCreated)
	}
}

func checkValues(service *types.Service, cfg *types.Config) {
	// Add default values for Memory and CPU if they are not set
	// Do not validate, Kubernetes client throws an error if they are not correct
	if service.Memory == "" {
		service.Memory = defaultMemory
	}
	if service.CPU == "" {
		service.CPU = defaultCPU
	}

	// Check if visibility has been set. If not set default private.
	if service.Visibility == "" {
		service.Visibility = types.PRIVATE
	}

	// Validate logLevel (Python logging levels for faas-supervisor)
	service.LogLevel = strings.ToUpper(service.LogLevel)
	switch service.LogLevel {
	case "NOTSET", "DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL":
	default:
		service.LogLevel = defaultLogLevel
	}

	// Add default Labels
	if service.Labels == nil {
		service.Labels = make(map[string]string)
	}
	service.Labels[types.OscarUserServiceLabel] = "true"
	service.Labels[types.ServiceLabel] = service.Name
	service.Labels[types.YunikornApplicationIDLabel] = service.Name
	service.Labels[types.YunikornQueueLabel] = fmt.Sprintf("%s.%s.%s", types.YunikornRootQueue, types.YunikornOscarQueue, service.Name)

	// Create default annotations map
	if service.Annotations == nil {
		service.Annotations = make(map[string]string)
	}

	// Add the default MinIO provider without credentials
	defaultMinIOInstanceInfo := &types.MinIOProvider{
		Endpoint:  cfg.MinIOProvider.Endpoint,
		Verify:    cfg.MinIOProvider.Verify,
		AccessKey: "hidden",
		SecretKey: "hidden",
		Region:    cfg.MinIOProvider.Region,
	}

	originMinIOOverride := false
	if service.Annotations != nil {
		if _, ok := service.Annotations[types.OriginClusterAnnotation]; ok {
			originMinIOOverride = true
		}
	}
	allowFederatedDefaultOverride := service.HasFederationMembers()
	if service.StorageProviders != nil {
		if service.StorageProviders.MinIO != nil {
			if originMinIOOverride || allowFederatedDefaultOverride {
				if existing := service.StorageProviders.MinIO[types.DefaultProvider]; existing != nil && strings.TrimSpace(existing.Endpoint) != "" {
					// Keep origin MinIO endpoint for delegated services.
				} else {
					service.StorageProviders.MinIO[types.DefaultProvider] = defaultMinIOInstanceInfo
				}
			} else {
				service.StorageProviders.MinIO[types.DefaultProvider] = defaultMinIOInstanceInfo
			}
		} else {
			service.StorageProviders.MinIO = map[string]*types.MinIOProvider{
				types.DefaultProvider: defaultMinIOInstanceInfo,
			}
		}
	} else {
		service.StorageProviders = &types.StorageProviders{
			MinIO: map[string]*types.MinIOProvider{
				types.DefaultProvider: defaultMinIOInstanceInfo,
			},
		}
	}

	if service.Federation != nil {
		if service.Federation.Topology == "" {
			service.Federation.Topology = "none"
		}
	}

	// Generate a new access token
	if val, exist := service.Annotations[types.FederationWorkerAnnotation]; exist && val == "true" {
		//fmt.Println(service.Token)
	} else {
		service.Token = utils.GenerateToken()
	}
}

func normalizeStoragePaths(service *types.Service) error {
	if service == nil {
		return nil
	}
	originServiceName := ""
	originClusterID := ""
	if service.Annotations != nil {
		originServiceName = strings.TrimSpace(service.Annotations[types.OriginServiceAnnotation])
		originClusterID = strings.TrimSpace(service.Annotations[types.OriginClusterAnnotation])
	}

	for i := range service.Input {
		path := strings.Trim(service.Input[i].Path, " /")
		if path == "" {
			return fmt.Errorf("input path cannot be empty")
		}
		_, provName := getProviderInfo(service.Input[i].Provider)
		if provName == types.MinIOName || provName == types.S3Name {
			if !strings.Contains(path, "/") {
				path = fmt.Sprintf("%s/%s", service.Name, path)
			}
		}
		service.Input[i].Path = path
	}

	for i := range service.Output {
		path := strings.Trim(service.Output[i].Path, " /")
		if path == "" {
			return fmt.Errorf("output path cannot be empty")
		}
		provID, provName := getProviderInfo(service.Output[i].Provider)
		if provName == types.MinIOName || provName == types.S3Name {
			if !strings.Contains(path, "/") {
				bucketName := service.Name
				if provName == types.MinIOName &&
					originServiceName != "" &&
					originClusterID != "" &&
					strings.TrimSpace(provID) == types.DefaultProvider {
					bucketName = originServiceName
				}
				path = fmt.Sprintf("%s/%s", bucketName, path)
			}
		}
		service.Output[i].Path = path
	}

	return nil
}

func cloneStorageIOConfigs(items []types.StorageIOConfig) []types.StorageIOConfig {
	if len(items) == 0 {
		return nil
	}
	return append([]types.StorageIOConfig(nil), items...)
}

func bucketCreationErrorStatus(err error) int {
	switch {
	case errors.Is(err, types.ErrBucketAlreadyExists):
		return http.StatusConflict
	case errors.Is(err, types.ErrBucketCreation), err == errInput:
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func createBuckets(service *types.Service, cfg *types.Config, minIOAdminClient *types.MinIOAdminClient, isUpdate, isAdminUser bool) ([]types.MinIOBucket, error) {
	var s3Client *s3.S3
	var cdmiClient *cdmi.Client
	var provName, provID string
	var minIOBuckets []types.MinIOBucket

	// ========== CREATE INPUT BUCKETS ==========
	for _, in := range service.Input {
		provID, provName = getProviderInfo(in.Provider)

		// Only allow input from MinIO and dCache
		if provName != types.MinIOName && provName != types.WebDavName && provName != types.RucioName {
			return nil, errInput
		}

		// If the provider is WebDav (dCache) skip bucket creation
		if provName == types.WebDavName || provName == types.RucioName {
			continue
		}

		// Check if the provider identifier is defined in StorageProviders
		if !isStorageProviderDefined(provName, provID, service.StorageProviders) {
			return nil, fmt.Errorf("the StorageProvider \"%s.%s\" is not defined", provName, provID)
		}

		// Check if the input provider is the defined in the server config
		if provID != types.DefaultProvider {
			if !reflect.DeepEqual(*cfg.MinIOProvider, *service.StorageProviders.MinIO[provID]) {
				return nil, fmt.Errorf("the provided MinIO server \"%s\" is not the configured in OSCAR", service.StorageProviders.MinIO[provID].Endpoint)
			}
		}

		// Use admin MinIO client for the bucket creation
		s3Client = cfg.MinIOProvider.GetS3Client()

		path := strings.Trim(in.Path, " /")
		// Split buckets and folders from path
		splitPath := strings.SplitN(path, "/", 2)
		folderKey := ""
		if len(splitPath) > 1 && strings.TrimSpace(splitPath[1]) != "" {
			folderKey = splitPath[1]
		}

		err := minIOAdminClient.CreateS3PathWithWebhook(s3Client, splitPath, service.GetObjectStorageWebhookARN(cfg.ObjectStorageType), false)

		if err != nil && !isUpdate {
			return nil, err
		}

		minIOBuckets = append(minIOBuckets, types.MinIOBucket{
			BucketName:   splitPath[0],
			AllowedUsers: service.AllowedUsers,
			Visibility:   service.Visibility,
			Owner:        service.Owner,
		})
		// Create buckets for services with isolation level
		if strings.ToUpper(service.IsolationLevel) == types.IsolationLevelUser && len(service.BucketList) > 0 {
			for i, b := range service.BucketList {
				// Create a bucket for each allowed user if allowed_users is not empty
				if folderKey == "" {
					err = minIOAdminClient.CreateS3PathWithWebhook(s3Client, []string{b}, service.GetObjectStorageWebhookARN(cfg.ObjectStorageType), false)
				} else {
					err = minIOAdminClient.CreateS3PathWithWebhook(s3Client, []string{b, folderKey}, service.GetObjectStorageWebhookARN(cfg.ObjectStorageType), false)
				}
				if err != nil && isUpdate {
					continue
				} else {
					if err != nil {
						return nil, err
					}
				}
				if utils.IsRustFSConfig(cfg) {
					minIOBuckets = append(minIOBuckets, types.MinIOBucket{
						BucketName: b,
						Visibility: types.PRIVATE,
						Owner:      service.AllowedUsers[i],
					})
				}
				// Create bucket policy
				if !isAdminUser {
					err = minIOAdminClient.CreateAddPolicy(b, service.AllowedUsers[i], types.ALL_ACTIONS, false)
					if err != nil {
						return nil, err
					}
				}
			}
		}
	}

	// ========== CREATE OUTPUT BUCKETS ==========
	// Create output buckets
	for _, out := range service.Output {
		provID, provName = getProviderInfo(out.Provider)
		// Check if the provider identifier is defined in StorageProviders
		if !isStorageProviderDefined(provName, provID, service.StorageProviders) {
			return nil, fmt.Errorf("the StorageProvider \"%s.%s\" is not defined", provName, provID)
		}

		path := strings.Trim(out.Path, " /")
		// Split buckets and folders from path
		splitPath := strings.SplitN(path, "/", 2)
		folderKey := ""
		if len(splitPath) > 1 && strings.TrimSpace(splitPath[1]) != "" {
			folderKey = fmt.Sprintf("%s/", splitPath[1])
		}

		switch provName {
		case types.MinIOName, types.S3Name:
			// Use the appropriate client
			if provName == types.MinIOName {
				if provID == types.DefaultProvider {
					s3Client = cfg.MinIOProvider.GetS3Client()
				} else {
					s3Client = service.StorageProviders.MinIO[provID].GetS3Client()

				}
			} else {
				s3Client = service.StorageProviders.S3[provID].GetS3Client()
			}
			var found bool
			for _, b := range minIOBuckets {
				if b.BucketName == splitPath[0] {
					found = true
					break
				}
			}
			if !found {
				// If the bucket hasn't been created on de input loop create it
				minIOBuckets = append(minIOBuckets, types.MinIOBucket{
					BucketName:   splitPath[0],
					AllowedUsers: service.AllowedUsers,
					Visibility:   service.Visibility,
					Owner:        service.Owner})
				err := minIOAdminClient.CreateS3Path(s3Client, splitPath, false)
				if err != nil && !isUpdate {
					return nil, err
				}
			} else {
				// If the bucket is created on the previous loop, add output folders
				err := minIOAdminClient.CreateS3Path(s3Client, splitPath, true)
				if err != nil && !isUpdate {
					return nil, err
				}
			}

			if strings.ToUpper(service.IsolationLevel) == types.IsolationLevelUser && len(service.BucketList) > 0 {
				for _, b := range service.BucketList {
					err := minIOAdminClient.CreateS3Path(s3Client, []string{b, folderKey}, true)
					if err != nil && !isUpdate {
						return nil, err
					}
				}
			}

		case types.OnedataName:
			cdmiClient = service.StorageProviders.Onedata[provID].GetCDMIClient()
			err := cdmiClient.CreateContainer(fmt.Sprintf("%s/%s", service.StorageProviders.Onedata[provID].Space, path), true)
			if err != nil {
				if err == cdmi.ErrBadRequest {
					log.Printf("Error creating \"%s\" folder in Onedata. Error: %v\n", path, err)
				} else {
					return nil, fmt.Errorf("error connecting to Onedata's Oneprovider \"%s\". Error: %v", service.StorageProviders.Onedata[provID].OneproviderHost, err)
				}
			}
		}
	}

	if service.Mount.Provider != "" {
		if _, err := resources.ParseMountOptions(service.Mount.Options); err != nil {
			return nil, err
		}
		provID, provName = getProviderInfo(service.Mount.Provider)
		if provName == types.MinIOName {
			// Check if the provider identifier is defined in StorageProviders
			if !isStorageProviderDefined(provName, provID, service.StorageProviders) {
				return nil, fmt.Errorf("the StorageProvider \"%s.%s\" is not defined", provName, provID)
			}

			path := strings.Trim(service.Mount.Path, " /")
			// Split buckets and folders from path
			splitPath := strings.SplitN(path, "/", 2)

			// Currently only MinIO/S3 are supported
			// Use the appropriate client
			if provName == types.MinIOName && provID == types.DefaultProvider {
				s3Client = cfg.MinIOProvider.GetS3Client()
			} else if provName == types.MinIOName {
				return minIOBuckets, nil
			} else {
				s3Client = service.StorageProviders.S3[provID].GetS3Client()
			}

			// Check if the bucket exists in the service
			var foundInService bool
			for _, b := range minIOBuckets {
				if b.BucketName == splitPath[0] {
					foundInService = true
					break
				}
			}

			// If the bucket exists in the input/output loop don't create it again
			// just create the folder if needed

			if foundInService {
				err := minIOAdminClient.CreateS3Path(s3Client, splitPath, true)
				if err != nil && !isUpdate {
					return nil, err
				}
				return minIOBuckets, nil
			}

			// List buckets to check if the bucket exists in MinIO
			bucketInfo, err := s3Client.ListBuckets(&s3.ListBucketsInput{})
			if err != nil {
				return nil, err
			}

			var foundInMinIO bool
			for _, b := range bucketInfo.Buckets {
				if *b.Name == splitPath[0] {
					foundInMinIO = true
					break
				}
			}
			if foundInMinIO {
				minio := types.MinIOBucket{
					BucketName: splitPath[0],
					Owner:      service.Owner,
				}
				visibility := minIOAdminClient.GetCurrentResourceVisibility(minio)
				bucketTags, _ := minIOAdminClient.GetTaggedMetadata(splitPath[0])
				if utils.IsRustFSConfig(cfg) {
					visibility = utils.VisibilityFromObjectStorageTags(bucketTags)
					bucketOwner := bucketTags["owner"]
					if bucketOwner != "" && !isAdminUser && bucketOwner != service.Owner {
						return nil, fmt.Errorf("the bucket \"%s\" must belong to the service owner to be used as mount", minio.BucketName)
					}
				}

				// Add admin exception for mount buckets
				// Only allowed private buckets
				// Admin buckets have no MinIO policy so visibility returns "".
				// Guard against mounting another user's bucket by verifying the owner tag is empty or matches the admin user
				// (cfg.Username in our case, as admin users don't have a UID and are identified by the "owner" tag in MinIO buckets).
				// (user buckets always carry their UID in the "owner" tag).
				if isAdminUser && visibility == "" {
					bucketTags, _ := minIOAdminClient.GetTaggedMetadata(splitPath[0])
					if bucketTags["owner"] == cfg.Username || bucketTags["owner"] == "" {
						visibility = types.PRIVATE
					}
				}

				if visibility != types.PRIVATE {
					return nil, fmt.Errorf("the bucket \"%s\" must be private to be used as mount", minio.BucketName)
				}

				// The bucket already exists and is only being mounted. Creating the
				// folder is part of the mount operation, but the bucket itself is
				// owned by another resource and must not inherit this service's
				// visibility or policies.
				if err := minIOAdminClient.CreateS3Path(s3Client, splitPath, true); err != nil && !isUpdate {
					return nil, err
				}
				return minIOBuckets, nil
			}

			// Create mount bucket
			err = minIOAdminClient.CreateS3Path(s3Client, splitPath, false)
			minIOBuckets = append(minIOBuckets, types.MinIOBucket{
				BucketName:   splitPath[0],
				AllowedUsers: service.AllowedUsers,
				Visibility:   service.Visibility,
				Owner:        service.Owner})
			if err != nil {
				return nil, err
			}

		}
	}

	return minIOBuckets, nil
}

func collectMinIOBucketCandidates(service *types.Service) []string {
	buckets := map[string]struct{}{}
	addPathBucket := func(path string) {
		path = strings.Trim(path, " /")
		if path == "" {
			return
		}
		splitPath := strings.SplitN(path, "/", 2)
		if splitPath[0] != "" {
			buckets[splitPath[0]] = struct{}{}
		}
	}
	for _, in := range service.Input {
		_, provName := getProviderInfo(in.Provider)
		if provName == types.MinIOName {
			addPathBucket(in.Path)
		}
	}
	for _, out := range service.Output {
		_, provName := getProviderInfo(out.Provider)
		if provName == types.MinIOName {
			addPathBucket(out.Path)
		}
	}
	provID, provName := getProviderInfo(service.Mount.Provider)
	if provName == types.MinIOName && provID == types.DefaultProvider {
		addPathBucket(service.Mount.Path)
	}
	result := make([]string, 0, len(buckets))
	for bucket := range buckets {
		result = append(result, bucket)
	}
	return result
}

func isStorageProviderDefined(storageName string, storageID string, providers *types.StorageProviders) bool {
	var ok = false
	switch storageName {
	case types.MinIOName:
		_, ok = providers.MinIO[storageID]
	case types.S3Name:
		_, ok = providers.S3[storageID]
	case types.OnedataName:
		_, ok = providers.Onedata[storageID]
	case types.WebDavName:
		_, ok = providers.WebDav[storageID]
	case types.RucioName:
		_, ok = providers.Rucio[storageID]
	}
	return ok
}

func getProviderInfo(rawInfo string) (string, string) {
	var provID, provName string
	// Split input provider
	provSlice := strings.SplitN(strings.TrimSpace(rawInfo), types.ProviderSeparator, 2)
	if len(provSlice) == 1 {
		provName = strings.ToLower(provSlice[0])
		// Set "default" provider ID
		provID = types.DefaultProvider
	} else {
		provName = strings.ToLower(provSlice[0])
		provID = provSlice[1]
	}
	return provID, provName
}

func checkIdentity(cfg *types.Config, service *types.Service, authHeader string) error {
	rawToken := strings.TrimPrefix(authHeader, "Bearer ")
	issuer, err := auth.GetIssuerFromToken(rawToken)
	if err != nil {
		return err
	}
	oidcManager := auth.ClusterOidcManagers[issuer]
	if oidcManager == nil {
		return err
	}
	ui, err := oidcManager.GetUserInfo(cfg, rawToken)
	if err != nil {
		return err
	}
	hasVO := oidcManager.UserHasVO(ui, service.VO)

	if !hasVO {
		return fmt.Errorf("this user isn't enrrolled on the vo: %v", service.VO)
	}
	voFirstReplace := strings.Replace(service.VO, "/", "", 1)
	voParse := strings.ReplaceAll(voFirstReplace, "/", "--")
	voParse = strings.ReplaceAll(voParse, " ", "__")
	voParse = strings.ReplaceAll(voParse, ":", "___")
	service.Labels["vo"] = voParse

	return nil
}

func registerMinIOWebhook(name string, token string, cfg *types.Config) error {
	if cfg.MinIOProvider == nil || cfg.MinIOProvider.SecretKey == "" {
		return fmt.Errorf("object-storage secret key is required for webhook authentication")
	}
	if err := utils.RegisterObjectStorageWebhook(context.TODO(), cfg, name, webhookToken(name, token, cfg.MinIOProvider.SecretKey)); err != nil {
		return fmt.Errorf("error registering the service's webhook: %v", err)
	}
	return nil
}

func serviceWithSameNameExists(name string, back types.ServerlessBackend) (bool, error) {
	services, err := back.ListServicesByName(name)
	if err != nil {
		// Check if error is caused because the service is not found
		if k8sErrors.IsNotFound(err) || k8sErrors.IsGone(err) {
			return false, nil
		} else {
			return false, err
		}
	}
	return len(services) > 0, nil
}

func addServiceBucketTag(tags map[string]string, serviceName string) {
	if tags == nil {
		tags = make(map[string]string)
	}
	tags["from_service"] = serviceName
}

func validateServiceCreation(service *types.Service, cfg *types.Config) error {
	// Validate the service specification (including KServe configuration if present)
	if err := service.Validate(); err != nil {
		return err
	}

	if err := validateServiceMountOptions(service); err != nil {
		return err
	}

	// Check if any Model Serving backends is supported in this OSCAR deployment
	// If not supported, return an error
	// If supported, add a label to the service indicating that it is a KServe service
	if service.IsModelServing() {
		if !service.ModelServing.IsTypeSupportedByOSCAR(cfg) {
			return fmt.Errorf("model serving is not supported in this OSCAR deployment")
		}
		if service.Labels == nil {
			service.Labels = make(map[string]string)
		}
		service.Labels["kserve"] = "true"
	}

	return nil
}

func validateServiceMountOptions(service *types.Service) error {
	if service.Mount.Provider == "" && service.Mount.Options != "" {
		return fmt.Errorf("mount options require a mount storage provider")
	}
	_, err := resources.ParseMountOptions(service.Mount.Options)
	return err
}

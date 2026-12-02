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
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	objectstorage "github.com/grycap/oscar/v4/pkg/backends/object_storage"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	"k8s.io/apimachinery/pkg/api/errors"
)

// MakeUpdateHandler godoc
// @Summary Update service
// @Description Update an existing service definition.
// @Tags services
// @Accept json
// @Produce json
// @Param service body types.Service true "Service definition"
// @Success 204 {string} string "No Content"
// @Failure 400 {string} string "Bad Request"
// @Failure 401 {string} string "Unauthorized"
// @Failure 403 {string} string "Forbidden"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/services [put]
func MakeUpdateHandler(cfg *types.Config, back types.ServerlessBackend, allowlist *utils.FederationAllowlist) gin.HandlerFunc {
	return func(c *gin.Context) {
		var provName string
		var newService types.Service
		var uid string
		var mc *auth.MultitenancyConfig
		if err := c.ShouldBindJSON(&newService); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}
		if newService.Synchronous.Mode == types.SynchronousHTTP && cfg.ServerlessBackend != types.KnativeBackend {
			c.String(http.StatusBadRequest, "synchronous HTTP mode requires the Knative backend")
			return
		}

		if err := newService.Validate(); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}
		rawInput := cloneStorageIOConfigs(newService.Input)
		rawOutput := cloneStorageIOConfigs(newService.Output)
		if err := normalizeStoragePaths(&newService); err != nil {
			c.String(http.StatusBadRequest, err.Error())
			return
		}
		newService.AllowedUsers = sanitizeUsers(newService.AllowedUsers)
		newService.Script = utils.NormalizeLineEndings(newService.Script)

		// Check service values and set defaults
		checkValues(&newService, cfg)
		utils.ApplyFederation(&newService)
		if err := utils.ValidateVolumeConfig(newService.Name, newService.Volume); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}
		authHeader := c.GetHeader("Authorization")
		isAdminUser := false
		if len(strings.Split(authHeader, "Bearer")) == 1 {
			isAdminUser = true
			createLogger.Printf("[*] Updating service as admin user")
		}
		// Read the current service
		oldService, err := back.ReadService("", newService.Name)
		if err != nil {
			// Check if error is caused because the service is not found
			if errors.IsNotFound(err) || errors.IsGone(err) {
				c.Status(http.StatusNotFound)
			} else {
				c.String(http.StatusInternalServerError, fmt.Sprintf("Error updating the service: %v", err))
			}
			return
		}

		// Only the federation endpoints newly introduced by this request are
		// validated and can be rejected with a 400; the diff runs against the
		// previous service definition so updates that do not change endpoints
		// keep working, and an external verifier is not invited before any
		// traffic is sent.
		for clusterID, cluster := range newService.Clusters {
			oldCluster, known := oldService.Clusters[clusterID]
			if known && oldCluster.Endpoint == cluster.Endpoint {
				continue
			}
			if verr := utils.ValidateFederationEndpoint(cluster.Endpoint, allowlist); verr != nil {
				c.String(http.StatusBadRequest, fmt.Sprintf("federation endpoint %q (cluster %q) is not allowed: %v", cluster.Endpoint, clusterID, verr))
				return
			}
		}

		if err := validateServiceUpdate(oldService, &newService, cfg); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The service specification is not valid: %v", err))
			return
		}

		if !utils.SameVolumeConfig(oldService.Volume, newService.Volume) {
			c.String(http.StatusBadRequest, "volume updates are not supported after service creation")
			return
		}

		if oldService.Token != "" {
			newService.Token = oldService.Token
		}

		serviceNamespace := oldService.Namespace
		if serviceNamespace == "" {
			serviceNamespace = cfg.ServicesNamespace
		}
		newService.Namespace = serviceNamespace

		if !isAdminUser {
			uid, err = auth.GetUIDFromContext(c)

			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintln("Couldn't get UID from context"))
				return
			}

			if oldService.Owner != uid {
				c.String(http.StatusForbidden, "User %s doesn't have permision to modify this service", uid)
				return
			}
			if newService.Owner != "" && newService.Owner != uid {
				c.String(http.StatusForbidden, "service owner cannot be changed")
				return
			}
			// The request body cannot select which user's credentials are copied.
			newService.Owner = oldService.Owner

			mc, err = auth.GetMultitenancyConfigFromContext(c)

			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintln("Couldn't get UID from context"))
				return
			}

			// If the service has changed VO, verify it before copying credentials
			// or changing any service resources.
			if newService.VO != "" && newService.VO != oldService.VO {
				if !slices.Contains(cfg.OIDCGroups, newService.VO) {
					c.String(http.StatusBadRequest, "service VO is not configured")
					return
				}
				if err := checkIdentity(&newService, authHeader); err != nil {
					c.String(http.StatusBadRequest, fmt.Sprintln(err))
					return
				}
			}

			if err := mc.EnsureSecretInNamespace(uid, serviceNamespace); err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring credentials for user %s: %v", uid, err))
				return
			}
		}

		objectStorageIAM, objectStorageIAMErr := objectstorage.MakeObjectStorageIAM(cfg)
		s3Client := cfg.MinIOProvider.GetS3Client()
		if newService.IsolationLevel == types.IsolationLevelUser && len(newService.AllowedUsers) > 0 {
			// new bucket list
			ownerOnList := false
			full_uid := auth.FormatUID(uid)
			for _, in := range newService.Input {
				_, provName := getProviderInfo(in.Provider)

				// Only allow input from MinIO
				if provName == types.MinIOName {
					path := strings.Trim(in.Path, "/")
					splitPath := strings.SplitN(path, "/", 2)
					// If AllowedUsers is empty don't add uid
					newService.Labels["uid"] = full_uid[:10]
					var userBucket string
					for _, u := range newService.AllowedUsers {
						// Check if the uid's from allowed_users have and asociated MinIO user
						// and create it if not
						if mc != nil && !mc.UserExists(u) {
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
						if u == newService.Owner {
							ownerOnList = true
						}
						// Fill the list of private buckets to create
						userBucket = splitPath[0] + "-" + u[:10]
						newService.BucketList = append(newService.BucketList, userBucket)
						if mc != nil {
							if err := mc.EnsureSecretInNamespace(u, serviceNamespace); err != nil {
								c.String(http.StatusInternalServerError, fmt.Sprintf("error ensuring credentials for user %s: %v", u, err))
								return
							}
						}
					}

					if !ownerOnList {
						newService.AllowedUsers = append(newService.AllowedUsers, uid)
						newService.BucketList = append(newService.BucketList, splitPath[0]+"-"+uid[:10])
					}
					/// Create
				}
			}
		}

		if oldService.IsolationLevel == types.IsolationLevelUser && len(oldService.BucketList) != 0 {
			for _, bucket := range oldService.BucketList {
				if !slices.Contains(newService.BucketList, bucket) {
					// Disable input notifications for service bucket
					if err := disableInputNotifications(s3Client, oldService.GetObjectStorageWebhookARN(cfg.ObjectStorageType), bucket); err != nil {
						log.Printf("Error disabling MinIO input notifications for service \"%s\": %v\n", oldService.Name, err)
					}

					err := deleteObjectStorageBuckets(s3Client, objectStorageIAM.GetClient(c.Request.Context()), types.MinIOBucket{
						BucketName:   bucket,
						Visibility:   types.PRIVATE,
						AllowedUsers: []string{},
						Owner:        oldService.Owner,
					}, false)
					if err != nil {
						log.Printf("error while removing MinIO bucket %v", err)
					}
				}
			}
		}

		// If isolation level was USER delete all private buckets
		// TODO add/remove users buckets

		// Use create buckets function to create new inputs/outputs if needed
		var newServiceBuckets []types.MinIOBucket
		if newServiceBuckets, err = createBuckets(&newService, cfg, objectStorageIAM.GetClient(c.Request.Context()), true, isAdminUser); err != nil {
			if err == errInput {
				c.String(http.StatusBadRequest, err.Error())
			} else {
				c.String(http.StatusInternalServerError, err.Error())
			}
			// If createBuckets fails restore the oldService
			uerr := back.UpdateService(*oldService)
			if uerr != nil {
				log.Println(uerr.Error())
			}
			return
		}

		// Get old service buckets and compare to the new ones
		var oldServiceBuckets = make(map[string]bool)
		// Set true all MinIO buckets of the previous definition
		for _, in := range oldService.Input {

			_, provName = getProviderInfo(in.Provider)

			if provName == types.MinIOName {
				path := strings.Trim(in.Path, " /")
				// Split buckets and folders from path
				splitPath := strings.SplitN(path, "/", 2)
				oldServiceBuckets[splitPath[0]] = true
			}
		}
		for _, in := range oldService.Output {

			_, provName = getProviderInfo(in.Provider)

			if provName == types.MinIOName {
				path := strings.Trim(in.Path, " /")
				// Split buckets and folders from path
				splitPath := strings.SplitN(path, "/", 2)
				oldServiceBuckets[splitPath[0]] = true
			}
		}
		if len(newServiceBuckets) > 0 {
			ownerName := "oscar"
			if !isAdminUser {
				ownerName = auth.GetUserNameFromContext(c)
				ownerName = utils.RemoveAccents(ownerName)
			}
			for _, b := range newServiceBuckets {
				if strings.ToLower(newService.Visibility) == "" {
					b.Visibility = types.PRIVATE
				}
				if utils.IsRustFSConfig(cfg) {
					oldTags, _ := objectStorageIAM.GetClient(c.Request.Context()).GetTaggedMetadata(b.BucketName)
					/*storageQuota := ""
					if oldTags != nil {
						storageQuota = oldTags["storage_quota"]
					}*/
					tags := utils.BucketTags(b, ownerName)
					for key, value := range oldTags {
						if _, reserved := tags[key]; !reserved {
							tags[key] = value
						}
					}
					if err := objectStorageIAM.GetClient(c.Request.Context()).SetTags(b.BucketName, tags); err != nil {
						c.String(http.StatusBadRequest, fmt.Sprintf("Error tagging bucket: %v", err))
						return
					}
				}
				if oldServiceBuckets[b.BucketName] {
					// If the visibility of the bucket has changed remove old policies and config new ones
					if oldService.Visibility != newService.Visibility {
						err := objectStorageIAM.GetClient(c.Request.Context()).UnsetPolicies(types.MinIOBucket{
							BucketName:   b.BucketName,
							AllowedUsers: oldService.AllowedUsers,
							Visibility:   oldService.Visibility,
							Owner:        oldService.Owner,
						})
						if err != nil {
							c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating the service: %v", err))
						}
						// If not specified default visibility is PRIVATE
						if strings.ToLower(newService.Visibility) == "" {
							b.Visibility = types.PRIVATE
						}
						err = objectStorageIAM.GetClient(c.Request.Context()).SetPolicies(b)
						if err != nil {
							c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating the service: %v", err))
						}
					} else {
						if newService.Visibility == types.RESTRICTED {
							err := objectStorageIAM.GetClient(c.Request.Context()).UpdateServiceGroup(b.BucketName, newService.AllowedUsers)
							if err != nil {
								c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating the service: %v", err))
							}
						}
					}
					// Set false to know which buckets need to be private
					oldServiceBuckets[b.BucketName] = false
				} else {
					// If the bucket didn't exist on the old service assume its created an set policies & webhooks
					err := objectStorageIAM.GetClient(c.Request.Context()).SetPolicies(b)
					if err != nil {
						c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating the service: %v", err))
						return
					}
				}
			}
		}

		for key, value := range oldServiceBuckets {
			// If the bucket was not used in the new service definition set it to private
			if value {
				err := objectStorageIAM.GetClient(c.Request.Context()).SetPolicies(types.MinIOBucket{BucketName: key, Visibility: types.PRIVATE})
				if err != nil {
					c.String(http.StatusInternalServerError, "error setting new policies: %v", err)
				}
			}
		}

		refreshToken := extractRefreshTokenSecret(&newService)
		if newService.HasFederationMembers() {
			refreshTokenSecretName := utils.RefreshTokenSecretName(newService.Name)
			if refreshToken == "" && !utils.SecretExists(refreshTokenSecretName, serviceNamespace, back.GetKubeClientset()) {
				c.String(http.StatusBadRequest, "refresh_token secret is required for federated services")
				return
			}
		}
		if refreshToken != "" {
			if err := upsertRefreshTokenSecret(&newService, serviceNamespace, refreshToken, back.GetKubeClientset()); err != nil {
				c.String(http.StatusInternalServerError, "error updating refresh-token secret: %v", err)
				return
			}
		}

		federationRefreshToken := refreshToken
		if federationRefreshToken == "" && newService.HasFederationMembers() {
			var err error
			federationRefreshToken, err = readRefreshTokenSecretValue(newService.Name, serviceNamespace, back.GetKubeClientset())
			if err != nil {
				c.String(http.StatusInternalServerError, "error reading refresh-token secret: %v", err)
				return
			}
		}

		// Update service secret data or create it
		if len(newService.Environment.Secrets) > 0 {
			if utils.SecretExists(newService.Name, serviceNamespace, back.GetKubeClientset()) {
				secretsErr := utils.UpdateSecretData(newService.Name, serviceNamespace, newService.Environment.Secrets, back.GetKubeClientset())
				if secretsErr != nil {
					c.String(http.StatusInternalServerError, "error updating asociated secret: %v", secretsErr)
					return
				}
			} else {
				secretsErr := utils.CreateSecret(newService.Name, serviceNamespace, newService.Environment.Secrets, back.GetKubeClientset())
				if secretsErr != nil {
					c.String(http.StatusInternalServerError, "error adding asociated secret: %v", secretsErr)
					return
				}
			}
			// Empty the secrets content from the Configmap
			for secretKey := range newService.Environment.Secrets {
				newService.Environment.Secrets[secretKey] = ""
			}
		}

		// Refresh existing webhook targets as well: pre-upgrade targets still
		// use the public service token and must be migrated to the private one.
		if err := registerMinIOWebhook(newService.Name, newService.Token, cfg); err != nil {
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		if err := back.UpdateService(newService); err != nil {
			uerr := back.UpdateService(*oldService)
			if uerr != nil {
				log.Println(uerr.Error())
			}
			c.String(http.StatusInternalServerError, fmt.Sprintf("Error updating the service: %v", err))
			return
		}

		if newService.Annotations != nil &&
			strings.EqualFold(strings.TrimSpace(newService.Annotations[types.FederationWorkerAnnotation]), "true") &&
			newService.Federation != nil &&
			strings.EqualFold(strings.TrimSpace(newService.Federation.Topology), "mesh") {
			// Worker services should not trigger federation expansion or manage origin buckets.
			c.Status(http.StatusNoContent)
			return
		}

		if newService.HasFederationMembers() {
			authHeader := c.GetHeader("Authorization")
			federated := newService
			federated.Input = rawInput
			federated.Output = rawOutput
			if errs := utils.ExpandFederation(&federated, authHeader, http.MethodPut, federationRefreshToken, allowlist); len(errs) > 0 {
				c.String(http.StatusOK, fmt.Sprintf("Updated with federation warnings: %v", errs))
				return
			}
		}

		c.Status(http.StatusNoContent)
	}
}

func validateServiceUpdate(oldService, newService *types.Service, cfg *types.Config) error {
	// Validate the service specification (including KServe configuration if present)
	if err := newService.ValidateUpdate(oldService); err != nil {
		return err
	}

	if err := validateServiceMountOptions(newService); err != nil {
		return err
	}

	// Check if any Model Serving backends is supported in this OSCAR deployment
	// If not supported, return an error
	// If supported, add a label to the service indicating that it is a KServe service
	if newService.IsModelServing() {
		if !newService.ModelServing.IsTypeSupportedByOSCAR(cfg) {
			return fmt.Errorf("model serving is not supported in this OSCAR deployment")
		}
		if newService.Labels == nil {
			newService.Labels = make(map[string]string)
		}
		newService.Labels["kserve"] = "true"
	}

	return nil
}
